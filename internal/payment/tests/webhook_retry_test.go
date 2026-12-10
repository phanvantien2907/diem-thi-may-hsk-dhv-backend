package tests

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/hskvinh/backend/internal/payment"
	"github.com/hskvinh/backend/internal/payment/dto/request"
)

// Security hardening plan §3 — PayOS webhook retry & recovery queue.

func newWebhookPayload(orderCode int64) request.PayOSWebhookPayload {
	return request.PayOSWebhookPayload{
		Code:    "00",
		Desc:    "success",
		Success: true,
		Data: request.PayOSWebhookData{
			OrderCode: orderCode,
			Amount:    500000,
			Reference: "TF-REF-1",
			Currency:  "VND",
			Code:      "00",
		},
	}
}

func newPaymentService(t *testing.T, db interface {
	Close() error
}) (*payment.Service, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	// Signature verification is skipped when ChecksumKey is empty (documented behaviour).
	return payment.NewService(sqlDB, nil, payment.PayOSConfig{}, nil), mock
}

// TestProcessWebhook_TransientDBError_EnqueuesRetry ensures a verified webhook whose DB
// side-effect failed is parked for replay instead of being lost (PayOS stops retrying 200).
func TestProcessWebhook_TransientDBError_EnqueuesRetry(t *testing.T) {
	svc, mock := newPaymentService(t, nil)

	mock.ExpectQuery(`SELECT fn_process_payos_webhook`).
		WithArgs(int64(9001), "TF-REF-1", true, sqlmock.AnyArg()).
		WillReturnError(errors.New("connection reset by peer"))

	mock.ExpectExec(`INSERT INTO payment_webhook_retries`).
		WithArgs(int64(9001), sqlmock.AnyArg(), 5, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	err := svc.ProcessWebhook(context.Background(), newWebhookPayload(9001))
	if err == nil {
		t.Fatal("expected the transient error to be returned to the caller")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("webhook retry was not enqueued: %v", err)
	}
}

// TestProcessWebhook_AmountMismatch_DoesNotRetry verifies the non-retryable business case.
func TestProcessWebhook_AmountMismatch_DoesNotRetry(t *testing.T) {
	svc, mock := newPaymentService(t, nil)

	mock.ExpectQuery(`SELECT fn_process_payos_webhook`).
		WithArgs(int64(9002), "TF-REF-1", true, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"result"}).AddRow(int64(-2)))

	err := svc.ProcessWebhook(context.Background(), newWebhookPayload(9002))
	if err == nil || err.Error() != "amount mismatch" {
		t.Fatalf("expected 'amount mismatch', got %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("amount mismatch must not be enqueued for retry: %v", err)
	}
}

// TestProcessPendingWebhookRetries_ReplaysAndCompletes covers the happy replay path.
func TestProcessPendingWebhookRetries_ReplaysAndCompletes(t *testing.T) {
	svc, mock := newPaymentService(t, nil)

	payload, _ := json.Marshal(newWebhookPayload(9003))
	mock.ExpectQuery(`UPDATE payment_webhook_retries`).
		WithArgs(20, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"retry_id", "retry_payload", "retry_attempt_count", "retry_max_attempts",
		}).AddRow(11, string(payload), 0, 5))

	// applyPayOSWebhook → stored procedure returns a payment id
	mock.ExpectQuery(`SELECT fn_process_payos_webhook`).
		WithArgs(int64(9003), "TF-REF-1", true, sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"result"}).AddRow(int64(77)))
	// audit log (non-fatal, may be skipped when auditSvc is nil) → not expected
	mock.ExpectExec(`UPDATE payment_webhook_retries`).
		WithArgs(int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	completed, requeued, dead, err := svc.ProcessPendingWebhookRetries(context.Background(), 20)
	if err != nil {
		t.Fatalf("ProcessPendingWebhookRetries: %v", err)
	}
	if completed != 1 || requeued != 0 || dead != 0 {
		t.Fatalf("expected completed=1, got %d/%d/%d", completed, requeued, dead)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("replay did not complete the retry row: %v", err)
	}
}

// TestProcessPendingWebhookRetries_RequeuesWithBackoff checks the retry_attempt_count/backoff
// update when the replay fails again.
func TestProcessPendingWebhookRetries_RequeuesWithBackoff(t *testing.T) {
	svc, mock := newPaymentService(t, nil)

	payload, _ := json.Marshal(newWebhookPayload(9004))
	mock.ExpectQuery(`UPDATE payment_webhook_retries`).
		WithArgs(20, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"retry_id", "retry_payload", "retry_attempt_count", "retry_max_attempts",
		}).AddRow(12, string(payload), 0, 5))

	mock.ExpectQuery(`SELECT fn_process_payos_webhook`).WillReturnError(errors.New("db down"))
	// attempt 1 → backoff 30s, status pending
	mock.ExpectExec(`UPDATE payment_webhook_retries`).
		WithArgs(int64(12), "pending", 1, 30, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	completed, requeued, dead, err := svc.ProcessPendingWebhookRetries(context.Background(), 20)
	if err != nil {
		t.Fatalf("ProcessPendingWebhookRetries: %v", err)
	}
	if completed != 0 || requeued != 1 || dead != 0 {
		t.Fatalf("expected requeued=1, got %d/%d/%d", completed, requeued, dead)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("requeue with backoff not persisted: %v", err)
	}
}

// TestProcessPendingWebhookRetries_DeadLetterAfterMaxAttempts verifies the terminal state.
func TestProcessPendingWebhookRetries_DeadLetterAfterMaxAttempts(t *testing.T) {
	svc, mock := newPaymentService(t, nil)

	payload, _ := json.Marshal(newWebhookPayload(9005))
	mock.ExpectQuery(`UPDATE payment_webhook_retries`).
		WithArgs(20, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"retry_id", "retry_payload", "retry_attempt_count", "retry_max_attempts",
		}).AddRow(13, string(payload), 4, 5))

	mock.ExpectQuery(`SELECT fn_process_payos_webhook`).WillReturnError(errors.New("still down"))
	// attempt 5 → dead_letter, delay 24h
	mock.ExpectExec(`UPDATE payment_webhook_retries`).
		WithArgs(int64(13), "dead_letter", 5, 86400, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 1))

	completed, requeued, dead, err := svc.ProcessPendingWebhookRetries(context.Background(), 20)
	if err != nil {
		t.Fatalf("ProcessPendingWebhookRetries: %v", err)
	}
	if completed != 0 || requeued != 0 || dead != 1 {
		t.Fatalf("expected dead=1, got %d/%d/%d", completed, requeued, dead)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("dead-letter transition not persisted: %v", err)
	}
}

// TestPayloadRoundTrip ensures the stored JSON can be replayed byte-for-byte.
func TestWebhookRetryPayloadRoundTrip(t *testing.T) {
	in := newWebhookPayload(9006)
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out request.PayOSWebhookPayload
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Data.OrderCode != in.Data.OrderCode || out.Signature != in.Signature || !out.Success {
		t.Fatalf("payload round-trip lost fields: %+v", out)
	}
}
