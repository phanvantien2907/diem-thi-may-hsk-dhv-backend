package notification

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"time"
)

// Transactional outbox for notification events (security hardening plan §2).
//
// Why: domain services used to publish events onto an in-memory Go channel. If the
// process crashed (or the buffer was full) between a successful business COMMIT and the
// channel hand-off, the notification was lost forever. The outbox makes the hand-off
// durable: the event row is written in the SAME database transaction as the business
// change, and a background relay converts due rows into notifications + WebSocket pushes
// with retry/backoff. A restart replays everything that was not processed yet.

const (
	outboxPollInterval = 2 * time.Second
	outboxBatchSize    = 50
	outboxLease        = 2 * time.Minute
	outboxMaxRetries   = 5
)

// outboxBackoff returns the delay before the next attempt for a given retry count.
func outboxBackoff(retryCount int) time.Duration {
	switch {
	case retryCount <= 1:
		return 30 * time.Second
	case retryCount == 2:
		return time.Minute
	case retryCount == 3:
		return 2 * time.Minute
	case retryCount == 4:
		return 5 * time.Minute
	default:
		return 10 * time.Minute
	}
}

// TxEventPublisher is the transactional publishing capability. Domain services type-assert
// their injected EventPublisher to this interface and enqueue inside their own tx.
type TxEventPublisher interface {
	PublishTx(ctx context.Context, tx *sql.Tx, evt DomainEvent) error
}

// PublishNotify enqueues evt inside tx when the publisher supports the outbox, and always
// falls back to the legacy non-blocking Publish so existing fakes keep working.
func PublishNotify(ctx context.Context, pub EventPublisher, tx *sql.Tx, evt DomainEvent) {
	if pub == nil {
		return
	}
	if txPub, ok := pub.(TxEventPublisher); ok && tx != nil {
		if err := txPub.PublishTx(ctx, tx, evt); err == nil {
			return
		} else {
			log.Printf("[notification] outbox enqueue failed (type=%s): %v; falling back to in-memory publish", evt.Type, err)
		}
	}
	pub.Publish(evt)
}

// SignalOutbox wakes the relay without blocking (best effort, coalesced by a size-1 channel).
func (s *Service) SignalOutbox() {
	if s == nil || s.notifyCh == nil {
		return
	}
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// PublishTx writes evt into notification_outbox using the caller's transaction, so the
// event is committed atomically with the business change.
func (s *Service) PublishTx(ctx context.Context, tx *sql.Tx, evt DomainEvent) error {
	if s == nil || tx == nil {
		return fmt.Errorf("notification: PublishTx requires a transaction")
	}
	if err := enqueueOutbox(ctx, tx, evt); err != nil {
		return err
	}
	s.SignalOutbox()
	return nil
}

// enqueueOutbox inserts one event row. It works with both *sql.Tx and *sql.DB because both
// satisfy execQuerier.
func enqueueOutbox(ctx context.Context, q execQuerier, evt DomainEvent) error {
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("notification: marshal outbox payload: %w", err)
	}
	eventType := evt.Type.String()
	if eventType == "" {
		eventType = string(TypeSystemAlert)
	}
	_, err = q.ExecContext(ctx, `
		INSERT INTO notification_outbox (
			outbox_event_type,
			outbox_payload,
			outbox_status,
			outbox_retry_count,
			outbox_max_retries,
			outbox_next_retry_at
		) VALUES ($1, $2::jsonb, 'pending', 0, $3, now())`,
		eventType, string(payload), outboxMaxRetries,
	)
	if err != nil {
		return fmt.Errorf("notification: insert outbox: %w", err)
	}
	return nil
}

// execQuerier is satisfied by *sql.DB and *sql.Tx.
type execQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// outboxRecord is one claimed event awaiting delivery.
type outboxRecord struct {
	ID         int64
	EventType  string
	Payload    []byte
	RetryCount int
	MaxRetries int
}

// StartOutboxRelay runs the relay loop: it wakes immediately on SignalOutbox and otherwise
// polls every outboxPollInterval, so a crash/restart still drains the backlog.
func (s *Service) StartOutboxRelay(ctx context.Context) {
	if s == nil || s.db == nil {
		return
	}
	ticker := time.NewTicker(outboxPollInterval)
	defer ticker.Stop()
	log.Println("[notification] outbox relay started")
	for {
		select {
		case <-ctx.Done():
			log.Println("[notification] outbox relay stopped")
			return
		case <-ticker.C:
		case <-s.notifyCh:
		}
		if err := s.DrainOutbox(ctx, outboxBatchSize); err != nil {
			log.Printf("[notification] outbox drain error: %v", err)
		}
	}
}

// DrainOutbox claims up to limit due events and delivers them. Exported for tests and for
// an optional manual drain endpoint/worker.
func (s *Service) DrainOutbox(ctx context.Context, limit int) error {
	if s == nil || s.db == nil {
		return nil
	}
	if limit <= 0 {
		limit = outboxBatchSize
	}
	records, err := s.claimOutboxBatch(ctx, limit)
	if err != nil {
		return err
	}
	for _, rec := range records {
		var evt DomainEvent
		if err := json.Unmarshal(rec.Payload, &evt); err != nil {
			s.markOutboxFailed(ctx, rec, fmt.Errorf("invalid payload: %w", err))
			continue
		}
		if err := s.processEvent(ctx, evt); err != nil {
			s.markOutboxFailed(ctx, rec, err)
			continue
		}
		s.markOutboxProcessed(ctx, rec.ID)
	}
	return nil
}

// claimOutboxBatch atomically leases due events. FOR UPDATE SKIP LOCKED lets several API
// instances run the relay concurrently without double-processing.
func (s *Service) claimOutboxBatch(ctx context.Context, limit int) ([]outboxRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		UPDATE notification_outbox o
		SET outbox_status        = 'processing',
		    outbox_next_retry_at = now() + make_interval(secs => $2)
		WHERE o.outbox_id IN (
			SELECT outbox_id
			FROM notification_outbox
			WHERE outbox_status IN ('pending', 'processing', 'failed')
			  AND outbox_next_retry_at <= now()
			  AND outbox_retry_count < outbox_max_retries
			ORDER BY outbox_id
			LIMIT $1
			FOR UPDATE SKIP LOCKED
		)
		RETURNING o.outbox_id, o.outbox_event_type, o.outbox_payload::text,
		          o.outbox_retry_count, o.outbox_max_retries`,
		limit, int(outboxLease.Seconds()),
	)
	if err != nil {
		return nil, fmt.Errorf("notification: claim outbox: %w", err)
	}
	defer rows.Close()

	var records []outboxRecord
	for rows.Next() {
		var rec outboxRecord
		var payload string
		if err := rows.Scan(&rec.ID, &rec.EventType, &payload, &rec.RetryCount, &rec.MaxRetries); err != nil {
			return nil, fmt.Errorf("notification: scan outbox: %w", err)
		}
		rec.Payload = []byte(payload)
		records = append(records, rec)
	}
	return records, rows.Err()
}

// markOutboxProcessed closes a delivered event.
func (s *Service) markOutboxProcessed(ctx context.Context, id int64) {
	_, err := s.db.ExecContext(ctx, `
		UPDATE notification_outbox
		SET outbox_status       = 'processed',
		    outbox_processed_at = now(),
		    outbox_last_error   = NULL
		WHERE outbox_id = $1`, id)
	if err != nil {
		log.Printf("[notification] mark outbox %d processed error: %v", id, err)
	}
}

// markOutboxFailed schedules a retry with exponential backoff, or parks the event as a
// dead letter once outbox_max_retries is exhausted.
func (s *Service) markOutboxFailed(ctx context.Context, rec outboxRecord, cause error) {
	nextRetry := rec.RetryCount + 1
	deadLetter := nextRetry >= rec.MaxRetries
	delay := outboxBackoff(nextRetry)
	errText := cause.Error()
	if len(errText) > 500 {
		errText = errText[:500]
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE notification_outbox
		SET outbox_status       = 'failed',
		    outbox_retry_count  = $2,
		    outbox_next_retry_at = now() + make_interval(secs => $3),
		    outbox_last_error   = $4
		WHERE outbox_id = $1`,
		rec.ID, nextRetry, int(delay.Seconds()), errText,
	)
	if err != nil {
		log.Printf("[notification] mark outbox %d failed error: %v", rec.ID, err)
		return
	}
	if deadLetter {
		log.Printf("[notification] outbox %d moved to dead letter after %d attempts: %s", rec.ID, nextRetry, errText)
	}
}
