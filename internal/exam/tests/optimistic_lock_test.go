package tests

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/hskvinh/backend/internal/exam"
	examreq "github.com/hskvinh/backend/internal/exam/dto/request"
	"github.com/hskvinh/backend/internal/exam/enum"
	"github.com/hskvinh/backend/internal/exception"
	_ "github.com/lib/pq"
)

// Security/module-wide contract: optimistic locking (`version`) on Admin mutations.
//
// Covers the four mandatory scenarios from optimistic_locking_plan.md:
//  1. missing / zero `version`            -> 400 Bad Request
//  2. stale `version`                     -> 409 OPTIMISTIC_LOCK_CONFLICT
//  3. unknown id                          -> 404 Not Found
//  4. two concurrent writers              -> exactly one wins (real PostgreSQL, opt-in)
//
// Scenarios 1-3 run deterministically against sqlmock. Scenario 4 needs a real database
// because the guarantee is enforced by `UPDATE ... WHERE version = $n`; set
// TEST_DATABASE_URL to run it, otherwise it is skipped.

// rejectMissingVersionPayloads drives the HTTP layer to prove the request contract.
func TestOptimisticLock_MissingOrZeroVersionReturns400(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"empty object", `{}`},
		{"zero version", `{"version":0}`},
		{"negative version", `{"version":-3}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newMockService(t)
			h := exam.NewHandler(svc)

			c, rec := newExamContext(http.MethodPut, "/admin/exam-periods/11", "11", tc.body)
			h.AdminUpdateExamPeriod(c)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			body := decodeException(t, rec)
			if msg, _ := body["msg"].(string); msg != exception.MsgInvalidVersion {
				t.Fatalf("msg = %q, want %q", msg, exception.MsgInvalidVersion)
			}
		})
	}
}

// TestOptimisticLock_HandlerMapsStaleVersionTo409 pins the machine-readable envelope the
// frontend switches on (`code: "OPTIMISTIC_LOCK_CONFLICT"`).
func TestOptimisticLock_HandlerMapsStaleVersionTo409(t *testing.T) {
	svc, mock := newMockService(t)
	now := time.Now()
	start := now.Add(96 * time.Hour)
	end := now.Add(120 * time.Hour)
	regStart := now.Add(-24 * time.Hour)
	deadline := now.Add(72 * time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(lockPeriodSQL).
		WithArgs(int64(11)).
		WillReturnRows(stalePeriodRow(11, 5, &start, &end, &regStart, &deadline))
	mock.ExpectRollback()

	h := exam.NewHandler(svc)
	c, rec := newExamContext(http.MethodPut, "/admin/exam-periods/11", "11", `{"name":"Đợt thi mới","version":4}`)
	h.AdminUpdateExamPeriod(c)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	body := decodeException(t, rec)
	if code, _ := body["code"].(string); code != exception.CodeOptimisticLockConflict {
		t.Fatalf("code = %v, want %s", body["code"], exception.CodeOptimisticLockConflict)
	}
	if msg, _ := body["msg"].(string); msg != exception.MsgOptimisticLockConflict {
		t.Fatalf("msg = %q, want the canonical conflict message", msg)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// TestOptimisticLock_ServiceRejectsStaleVersion verifies the service error before the HTTP layer.
func TestOptimisticLock_ServiceRejectsStaleVersion(t *testing.T) {
	svc, mock := newMockService(t)
	now := time.Now()
	start := now.Add(96 * time.Hour)
	end := now.Add(120 * time.Hour)
	regStart := now.Add(-24 * time.Hour)
	deadline := now.Add(72 * time.Hour)

	mock.ExpectBegin()
	mock.ExpectQuery(lockPeriodSQL).
		WithArgs(int64(21)).
		WillReturnRows(stalePeriodRow(21, 3, &start, &end, &regStart, &deadline))
	mock.ExpectRollback()

	_, err := svc.AdminUpdateExamPeriod(context.Background(), 21, 1, updatePeriodReq("mới", 2))
	if !exception.IsOptimisticLockConflict(err) {
		t.Fatalf("err = %v, want ErrOptimisticLockConflict", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// TestOptimisticLock_UnknownPeriodReturns404 ensures a deleted/unknown id is not misreported as a conflict.
func TestOptimisticLock_UnknownPeriodReturns404(t *testing.T) {
	svc, mock := newMockService(t)

	mock.ExpectBegin()
	mock.ExpectQuery(lockPeriodSQL).
		WithArgs(int64(999)).
		WillReturnRows(sqlmock.NewRows(periodRowColumns))
	mock.ExpectRollback()

	h := exam.NewHandler(svc)
	c, rec := newExamContext(http.MethodPut, "/admin/exam-periods/999", "999", `{"name":"x","version":1}`)
	h.AdminUpdateExamPeriod(c)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// TestOptimisticLock_RealConcurrency_OnlyOneWins runs the true two-writer race against a
// real PostgreSQL server. Opt-in: export TEST_DATABASE_URL to execute.
func TestOptimisticLock_RealConcurrency_OnlyOneWins(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run the true concurrent race test")
	}

	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS optimistic_lock_probe (
			probe_id  BIGINT PRIMARY KEY,
			probe_value TEXT NOT NULL,
			version   INTEGER NOT NULL DEFAULT 1
		)`); err != nil {
		t.Fatalf("create probe table: %v", err)
	}
	defer func() { _, _ = db.ExecContext(ctx, `DROP TABLE IF EXISTS optimistic_lock_probe`) }()

	const probeID = int64(1)
	if _, err := db.ExecContext(ctx, `DELETE FROM optimistic_lock_probe WHERE probe_id = $1`, probeID); err != nil {
		t.Fatalf("reset probe: %v", err)
	}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO optimistic_lock_probe (probe_id, probe_value, version) VALUES ($1, 'initial', 1)`, probeID); err != nil {
		t.Fatalf("seed probe: %v", err)
	}

	// Two Admins both read version = 1, then race the guarded UPDATE.
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]int64, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := db.ExecContext(ctx,
				`UPDATE optimistic_lock_probe SET probe_value = $1, version = version + 1 WHERE probe_id = $2 AND version = 1`,
				"writer-"+string(rune('A'+i)), probeID)
			if err != nil {
				errs[i] = err
				return
			}
			results[i], _ = res.RowsAffected()
		}()
	}
	close(start)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d error: %v", i, err)
		}
	}
	var winners, losers int64
	for _, n := range results {
		if n == 1 {
			winners++
		} else if n == 0 {
			losers++
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("expected exactly 1 winner and 1 conflict, got rows affected %v", results)
	}

	var finalVersion int64
	if err := db.QueryRowContext(ctx,
		`SELECT version FROM optimistic_lock_probe WHERE probe_id = $1`, probeID).Scan(&finalVersion); err != nil {
		t.Fatalf("read final version: %v", err)
	}
	if finalVersion != 2 {
		t.Fatalf("final version = %d, want 2 (exactly one increment)", finalVersion)
	}
}

// ─── helpers ───────────────────────────────────────────────────────────────

// stalePeriodRow builds a locked period row whose stored version differs from the request.
func stalePeriodRow(id, version int64, start, end, regStart, regDeadline *time.Time) *sqlmock.Rows {
	now := time.Now()
	return sqlmock.NewRows(periodRowColumns).AddRow(
		id, "Đợt thi tháng 6", "HSK-2026-06", nil, nil,
		start, end, regStart, regDeadline,
		enum.PeriodStatusDraft, nil, 0, now, now, version,
		int64(1), int64(1), int64(0),
	)
}

func updatePeriodReq(name string, version int) examreq.UpdateExamPeriodRequestDTO {
	return examreq.UpdateExamPeriodRequestDTO{Name: &name, Version: version}
}
