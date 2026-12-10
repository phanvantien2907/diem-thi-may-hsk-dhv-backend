package tests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/hskvinh/backend/internal/notification"
)

// TestPublish_DurableEnqueue checks that Publish writes to notification_outbox when a DB is
// configured (instead of only pushing to the in-memory channel).
func TestPublish_DurableEnqueue(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectExec(`INSERT INTO notification_outbox`).
		WithArgs(string(notification.TypeProfileApproved), sqlmock.AnyArg(), 5).
		WillReturnResult(sqlmock.NewResult(1, 1))

	svc := notification.NewService(db)
	svc.Publish(notification.NewProfileApprovedEvent(99))

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("outbox insert not executed: %v", err)
	}
}

// TestPublishTx_EnqueuesInsideTransaction verifies the transactional outbox path.
func TestPublishTx_EnqueuesInsideTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO notification_outbox`).
		WithArgs(string(notification.TypePaymentSuccess), sqlmock.AnyArg(), 5).
		WillReturnResult(sqlmock.NewResult(7, 1))
	mock.ExpectCommit()

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	svc := notification.NewService(db)
	if err := svc.PublishTx(context.Background(), tx, notification.NewPaymentSuccessEvent(5, 10, 500000)); err != nil {
		t.Fatalf("PublishTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("transactional outbox insert not executed: %v", err)
	}
}

// TestPublishNotify_FallsBackToLegacyPublisher ensures fakes that only implement Publish
// keep working (no TxEventPublisher type assertion panic).
func TestPublishNotify_FallsBackToLegacyPublisher(t *testing.T) {
	fake := &fakePublisher{}
	evt := notification.NewProfileRejectedEvent(11, "Mờ")
	notification.PublishNotify(context.Background(), fake, nil, evt)

	if len(fake.events) != 1 || fake.events[0].UserID != 11 {
		t.Fatalf("expected legacy publisher to receive the event, got %+v", fake.events)
	}
}

// TestDrainOutbox_ProcessesAndMarksProcessed covers the happy path of the relay.
func TestDrainOutbox_ProcessesAndMarksProcessed(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	svc := notification.NewService(db)

	payload, _ := json.Marshal(notification.NewProfileApprovedEvent(42))
	mock.ExpectQuery(`UPDATE notification_outbox`).
		WithArgs(50, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"outbox_id", "outbox_event_type", "outbox_payload", "outbox_retry_count", "outbox_max_retries",
		}).AddRow(1, string(notification.TypeProfileApproved), string(payload), 0, 5))

	// ProcessEvent → insertRealtimeNotification
	mock.ExpectQuery(`INSERT INTO notifications`).
		WillReturnRows(notificationRows())

	mock.ExpectExec(`UPDATE notification_outbox`).
		WithArgs(int64(1)).
		WillReturnResult(sqlmock.NewResult(1, 1))

	if err := svc.DrainOutbox(context.Background(), 50); err != nil {
		t.Fatalf("DrainOutbox: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("relay did not process+mark the event: %v", err)
	}
}

// TestDrainOutbox_RetriesWithBackoff verifies that a failing event is rescheduled with a
// backoff delay and an error message instead of being dropped.
func TestDrainOutbox_RetriesWithBackoff(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	svc := notification.NewService(db)
	payload, _ := json.Marshal(notification.NewProfileApprovedEvent(42))

	mock.ExpectQuery(`UPDATE notification_outbox`).
		WithArgs(50, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"outbox_id", "outbox_event_type", "outbox_payload", "outbox_retry_count", "outbox_max_retries",
		}).AddRow(2, string(notification.TypeProfileApproved), string(payload), 0, 5))

	mock.ExpectQuery(`INSERT INTO notifications`).WillReturnError(errors.New("db unavailable"))

	// retry_count=1 → backoff 30s (outboxBackoff(1))
	mock.ExpectExec(`UPDATE notification_outbox`).
		WithArgs(int64(2), 1, 30, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	if err := svc.DrainOutbox(context.Background(), 50); err != nil {
		t.Fatalf("DrainOutbox: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("retry was not scheduled with backoff: %v", err)
	}
}

// TestDrainOutbox_DeadLetterAfterMaxRetries verifies the terminal failed state.
func TestDrainOutbox_DeadLetterAfterMaxRetries(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()

	svc := notification.NewService(db)
	payload, _ := json.Marshal(notification.NewProfileApprovedEvent(43))

	// Already at retry 4 of max 5 → the next failure is the last attempt.
	mock.ExpectQuery(`UPDATE notification_outbox`).
		WithArgs(10, 120).
		WillReturnRows(sqlmock.NewRows([]string{
			"outbox_id", "outbox_event_type", "outbox_payload", "outbox_retry_count", "outbox_max_retries",
		}).AddRow(3, string(notification.TypeProfileApproved), string(payload), 4, 5))

	mock.ExpectQuery(`INSERT INTO notifications`).WillReturnError(errors.New("still down"))
	// retry 5 → outboxBackoff(5)=10m=600s
	mock.ExpectExec(`UPDATE notification_outbox`).
		WithArgs(int64(3), 5, 600, sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(1, 1))

	if err := svc.DrainOutbox(context.Background(), 10); err != nil {
		t.Fatalf("DrainOutbox: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("dead-letter transition not persisted: %v", err)
	}
}

// TestDrainOutbox_PayloadRoundTrip ensures the JSON payload preserves targeting fields.
func TestDrainOutbox_PayloadRoundTrip(t *testing.T) {
	evt := notification.NewExamCancelledEvent([]int64{1, 2, 3}, "Ca thi HSK 3", "Mưa bão")
	raw, err := json.Marshal(evt)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back notification.DomainEvent
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(back.UserIDs) != 3 || back.Type != notification.TypeExamCancelled {
		t.Fatalf("payload round-trip lost fields: %+v", back)
	}
	if !strings.Contains(back.Content, "Mưa bão") {
		t.Fatalf("payload lost content: %q", back.Content)
	}
}

// ─── helpers ────────────────────────────────────────────────────────────────

type fakePublisher struct {
	events []notification.DomainEvent
}

func (f *fakePublisher) Publish(evt notification.DomainEvent) { f.events = append(f.events, evt) }

func notificationRows() *sqlmock.Rows {
	now := time.Now().UTC()
	return sqlmock.NewRows([]string{
		"notification_id",
		"notification_account_id",
		"notification_role",
		"notification_type",
		"notification_title",
		"notification_channel",
		"notification_content",
		"notification_is_read",
		"notification_status",
		"notification_is_deleted",
		"notification_deleted_at",
		"notification_created_at",
		"notification_updated_at",
	}).AddRow(1, 42, "candidate", "PROFILE_APPROVED", "Hồ sơ đã duyệt", "push", "ok", false, "pending", false, nil, now, now)
}

var _ = sql.ErrNoRows
