package tests

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"

	"github.com/hskvinh/backend/internal/auth"
	"github.com/hskvinh/backend/internal/auth/dto/request"
)

func loginColumns() []string {
	return []string{
		"account_id", "account_password_hash", "account_status",
		"account_failed_login_count", "account_locked_until", "account_must_change_password",
		"account_lock_strike_count", "account_requires_admin_unlock",
	}
}

func TestLogin_ProgressiveLockout_AllThreeTiers(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("tier 1: 5th failure locks for 5 minutes", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		defer db.Close()

		mock.ExpectQuery(`SELECT account_id`).WithArgs("001099000001").
			WillReturnRows(sqlmock.NewRows(loginColumns()).AddRow(10, "$2a$10$invalidhash", "active", 4, nil, false, 0, false))

		mock.ExpectExec(`UPDATE accounts`).
			WithArgs(5, sqlmock.AnyArg(), 1, int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		svc := auth.NewService(db, &fakeAudit{}, "secret", 15*time.Minute, 24*time.Hour)
		_, err = svc.Login(context.Background(), request.LoginRequestDTO{
			Identifier: "001099000001",
			Password:   "WrongPass!",
		}, "127.0.0.1", "ua")
		if err == nil || !strings.Contains(err.Error(), "5 phút") {
			t.Fatalf("expected 5-minute lock error, got: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("tier 2: after tier 1 lock expires, 5 more failures lock for 15 minutes", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		defer db.Close()

		expiredAt := time.Now().UTC().Add(-1 * time.Minute)
		svc := auth.NewService(db, &fakeAudit{}, "secret", 15*time.Minute, 24*time.Hour)

		// First attempt after expiry: failedBaseline resets to 0 -> newCount = 1 (not immediate re-lock)
		mock.ExpectQuery(`SELECT account_id`).WithArgs("001099000001").
			WillReturnRows(sqlmock.NewRows(loginColumns()).AddRow(10, "$2a$10$invalidhash", "locked", 5, expiredAt, false, 1, false))
		mock.ExpectExec(`UPDATE accounts SET account_failed_login_count = \$1 WHERE account_id = \$2`).
			WithArgs(1, int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		_, err = svc.Login(context.Background(), request.LoginRequestDTO{
			Identifier: "001099000001",
			Password:   "WrongPass!",
		}, "127.0.0.1", "ua")
		if err == nil || !strings.Contains(err.Error(), "không chính xác") {
			t.Fatalf("expected generic invalid credentials on 1st attempt post-expiry, got: %v", err)
		}

		// 5th attempt in tier 2 round -> locks for 15 minutes with strike = 2
		mock.ExpectQuery(`SELECT account_id`).WithArgs("001099000001").
			WillReturnRows(sqlmock.NewRows(loginColumns()).AddRow(10, "$2a$10$invalidhash", "locked", 4, nil, false, 1, false))
		mock.ExpectExec(`UPDATE accounts`).
			WithArgs(5, sqlmock.AnyArg(), 2, int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		_, err = svc.Login(context.Background(), request.LoginRequestDTO{
			Identifier: "001099000001",
			Password:   "WrongPass!",
		}, "127.0.0.1", "ua")
		if err == nil || !strings.Contains(err.Error(), "15 phút") {
			t.Fatalf("expected 15-minute lock error, got: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("tier 3: 5th failure on strike 2 requires admin unlock (403 ACCOUNT_LOCKED_CONTACT_ADMIN)", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		defer db.Close()

		mock.ExpectQuery(`SELECT account_id`).WithArgs("001099000001").
			WillReturnRows(sqlmock.NewRows(loginColumns()).AddRow(10, "$2a$10$invalidhash", "locked", 4, nil, false, 2, false))

		mock.ExpectExec(`UPDATE accounts`).
			WithArgs(5, 3, int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		svc := auth.NewService(db, &fakeAudit{}, "secret", 15*time.Minute, 24*time.Hour)
		h := auth.NewHandler(svc)

		r := gin.New()
		r.POST("/api/v1/auth/login", h.Login)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"identifier":"001099000001","password":"WrongPassword!"}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)

		if w.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden, got %d; body=%s", w.Code, w.Body.String())
		}
		var resp struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("json.Unmarshal: %v", err)
		}
		if resp.Code != "ACCOUNT_LOCKED_CONTACT_ADMIN" {
			t.Fatalf("expected code ACCOUNT_LOCKED_CONTACT_ADMIN, got %q", resp.Code)
		}
		if !strings.Contains(resp.Message, "quản trị viên") {
			t.Fatalf("expected admin contact message, got %q", resp.Message)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})

	t.Run("admin locked account rejects login immediately without password check", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		defer db.Close()

		mock.ExpectQuery(`SELECT account_id`).WithArgs("001099000001").
			WillReturnRows(sqlmock.NewRows(loginColumns()).AddRow(10, "$2a$10$invalidhash", "locked", 5, nil, false, 3, true))

		svc := auth.NewService(db, &fakeAudit{}, "secret", 15*time.Minute, 24*time.Hour)
		_, err = svc.Login(context.Background(), request.LoginRequestDTO{
			Identifier: "001099000001",
			Password:   "AnyPassword!",
		}, "127.0.0.1", "ua")
		if !errors.Is(err, auth.ErrAccountAdminLocked) {
			t.Fatalf("expected ErrAccountAdminLocked, got %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("unmet expectations: %v", err)
		}
	})
}
