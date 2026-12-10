package payment

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/hskvinh/backend/internal/payment/dto/request"
)

// PayOS webhook retry & recovery queue (security hardening plan §3).
//
// PayOS stops retrying a webhook once it receives 200 OK. The synchronous callback path
// therefore never lets a transient DB failure lose money: the verified payload is parked in
// payment_webhook_retries and replayed by ProcessPendingWebhookRetries with exponential
// backoff until it succeeds or is parked as a dead letter for manual reconciliation.

const (
	webhookRetryMaxAttempts = 5
	webhookRetryLease       = 2 * time.Minute
	webhookRetryBatchSize   = 20
)

// errWebhookAmountMismatch marks the non-retryable amount mismatch case (HTTP 400 to PayOS).
var errWebhookAmountMismatch = errors.New("amount mismatch")

// webhookRetryBackoff returns the delay before the next replay attempt.
func webhookRetryBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 30 * time.Second
	case attempt == 2:
		return time.Minute
	case attempt == 3:
		return 2 * time.Minute
	case attempt == 4:
		return 5 * time.Minute
	default:
		return 10 * time.Minute
	}
}

// enqueueWebhookRetry upserts one open retry row per (gateway, order_code). A duplicate
// delivery of the same order resets the next attempt to now() instead of creating a second row.
func (s *Service) enqueueWebhookRetry(ctx context.Context, payload request.PayOSWebhookPayload, rawJSON []byte, cause error) error {
	if len(rawJSON) == 0 {
		rawJSON, _ = json.Marshal(payload)
	}
	errText := ""
	if cause != nil {
		errText = cause.Error()
		if len(errText) > 500 {
			errText = errText[:500]
		}
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO payment_webhook_retries (
			retry_gateway, retry_order_code, retry_payload, retry_status,
			retry_attempt_count, retry_max_attempts, retry_next_attempt_at, retry_last_error
		) VALUES ('payos', $1, $2::jsonb, 'pending', 0, $3, now(), NULLIF($4, ''))
		ON CONFLICT (retry_gateway, retry_order_code)
			WHERE retry_status IN ('pending', 'processing')
		DO UPDATE SET
			retry_payload         = EXCLUDED.retry_payload,
			retry_next_attempt_at = now(),
			retry_last_error      = EXCLUDED.retry_last_error`,
		payload.Data.OrderCode, string(rawJSON), webhookRetryMaxAttempts, errText,
	)
	if err != nil {
		return fmt.Errorf("payment: enqueue webhook retry: %w", err)
	}
	return nil
}

// webhookRetryRecord is one claimed retry awaiting replay.
type webhookRetryRecord struct {
	ID       int64
	Payload  []byte
	Attempts int
	Max      int
}

// ProcessPendingWebhookRetries replays due webhook retries. Returns (completed, requeued,
// deadLettered). Exported so the worker cron (and tests) can drive it deterministically.
func (s *Service) ProcessPendingWebhookRetries(ctx context.Context, limit int) (int, int, int, error) {
	if s == nil || s.db == nil {
		return 0, 0, 0, nil
	}
	if limit <= 0 {
		limit = webhookRetryBatchSize
	}
	records, err := s.claimWebhookRetries(ctx, limit)
	if err != nil {
		return 0, 0, 0, err
	}

	var completed, requeued, deadLettered int
	for _, rec := range records {
		var payload request.PayOSWebhookPayload
		if err := json.Unmarshal(rec.Payload, &payload); err != nil {
			s.failWebhookRetry(ctx, rec, fmt.Errorf("invalid payload: %w", err))
			deadLettered++
			continue
		}

		// Signature was verified at enqueue time; replay only the DB side-effect.
		if _, err := s.applyPayOSWebhook(ctx, payload, rec.Payload); err != nil {
			if errors.Is(err, errWebhookAmountMismatch) {
				// Amount mismatches are a business decision already persisted for reconciliation.
				s.completeWebhookRetry(ctx, rec.ID)
				completed++
				continue
			}
			if dead := s.failWebhookRetry(ctx, rec, err); dead {
				deadLettered++
			} else {
				requeued++
			}
			continue
		}
		s.completeWebhookRetry(ctx, rec.ID)
		completed++
	}
	return completed, requeued, deadLettered, nil
}

// claimWebhookRetries leases due rows with FOR UPDATE SKIP LOCKED so several API instances
// can run the worker concurrently without double-processing.
func (s *Service) claimWebhookRetries(ctx context.Context, limit int) ([]webhookRetryRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		UPDATE payment_webhook_retries r
		SET retry_status          = 'processing',
		    retry_next_attempt_at = now() + make_interval(secs => $2)
		WHERE r.retry_id IN (
			SELECT retry_id
			FROM payment_webhook_retries
			WHERE retry_status IN ('pending', 'processing')
			  AND retry_next_attempt_at <= now()
			  AND retry_attempt_count < retry_max_attempts
			ORDER BY retry_next_attempt_at, retry_id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING r.retry_id, r.retry_payload::text, r.retry_attempt_count, r.retry_max_attempts`,
		limit, int(webhookRetryLease.Seconds()),
	)
	if err != nil {
		return nil, fmt.Errorf("payment: claim webhook retries: %w", err)
	}
	defer rows.Close()

	var records []webhookRetryRecord
	for rows.Next() {
		var rec webhookRetryRecord
		var payload string
		if err := rows.Scan(&rec.ID, &payload, &rec.Attempts, &rec.Max); err != nil {
			return nil, fmt.Errorf("payment: scan webhook retry: %w", err)
		}
		rec.Payload = []byte(payload)
		records = append(records, rec)
	}
	return records, rows.Err()
}

// completeWebhookRetry closes a successfully replayed webhook.
func (s *Service) completeWebhookRetry(ctx context.Context, id int64) {
	if _, err := s.db.ExecContext(ctx, `
		UPDATE payment_webhook_retries
		SET retry_status    = 'completed',
		    retry_last_error = NULL
		WHERE retry_id = $1`, id); err != nil {
		log.Printf("[payment] complete webhook retry %d error: %v", id, err)
	}
}

// failWebhookRetry schedules the next attempt or parks the row as a dead letter.
// Returns true when the row was dead-lettered.
func (s *Service) failWebhookRetry(ctx context.Context, rec webhookRetryRecord, cause error) bool {
	next := rec.Attempts + 1
	deadLetter := next >= rec.Max
	errText := cause.Error()
	if len(errText) > 500 {
		errText = errText[:500]
	}

	status := "pending"
	delay := webhookRetryBackoff(next)
	if deadLetter {
		status = "dead_letter"
		delay = 24 * time.Hour
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE payment_webhook_retries
		SET retry_status          = $2,
		    retry_attempt_count   = $3,
		    retry_next_attempt_at = now() + make_interval(secs => $4),
		    retry_last_error      = $5
		WHERE retry_id = $1`,
		rec.ID, status, next, int(delay.Seconds()), errText,
	)
	if err != nil {
		log.Printf("[payment] fail webhook retry %d error: %v", rec.ID, err)
		return false
	}
	if deadLetter {
		log.Printf("[payment] webhook retry %d dead-lettered after %d attempts: %s", rec.ID, next, errText)
	}
	return deadLetter
}

// CountOpenWebhookRetries returns the number of replayable rows (monitoring/tests).
func (s *Service) CountOpenWebhookRetries(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM payment_webhook_retries
		WHERE retry_status IN ('pending', 'processing')`).Scan(&n)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	return n, nil
}
