package tests

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/hskvinh/backend/internal/candidate"
	"github.com/hskvinh/backend/internal/candidate/dto/request"
	"github.com/hskvinh/backend/internal/middleware"
)

type alwaysValidVisionStub struct{}

func (alwaysValidVisionStub) ValidatePortraitImage(_ context.Context, _ string) (*candidate.PortraitValidationResult, error) {
	return &candidate.PortraitValidationResult{
		HasFace:           true,
		IsWhiteBackground: true,
		IsSafe:            true,
		Valid:             true,
	}, nil
}

func (alwaysValidVisionStub) Close() error { return nil }

func signTestJWT(t *testing.T, secret string, accountID int64, role string) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, middleware.Claims{
		UserID:   accountID,
		UserRole: role,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
		},
	})
	signed, err := tok.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("signTestJWT failed: %v", err)
	}
	return signed
}

func TestCandidateResubmit_UploadDocument_OnRejected_TransitionsToPendingEvenWhenVisionValid(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer db.Close()

	auditRec := &recordingAuditService{}
	svc := candidate.NewService(db, auditRec, &fakeMediaService{}, alwaysValidVisionStub{})

	mock.ExpectQuery(`SELECT candidate_id FROM candidates WHERE candidate_account_id = \$1 AND candidate_is_deleted = FALSE`).
		WithArgs(int64(50)).
		WillReturnRows(sqlmock.NewRows([]string{"candidate_id"}).AddRow(int64(10)))

	mock.ExpectQuery(`SELECT candidate_document_candidate_id FROM candidate_documents`).
		WithArgs("040200001234", int64(10)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT a\.account_id FROM accounts a`).
		WithArgs("040200001234", int64(10)).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectBegin()
	// Existing latest document is 'rejected' with a rejection reason
	mock.ExpectQuery(`SELECT candidate_document_verification_status, candidate_document_rejection_reason FROM candidate_documents`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"candidate_document_verification_status", "candidate_document_rejection_reason"}).
			AddRow("rejected", "Ảnh mặt trước CCCD bị mờ"))

	// Prior rejected rows must be cleared & transitioned to pending
	mock.ExpectExec(`UPDATE candidate_documents\s+SET candidate_document_verification_status = 'pending',\s+candidate_document_rejection_reason\s+= NULL`).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	// New document MUST be inserted as 'pending' (NOT 'verified', even though Vision stub returned Valid=true!)
	mock.ExpectQuery(`INSERT INTO candidate_documents`).
		WithArgs(
			int64(10),
			sqlmock.AnyArg(),
			"040200001234",
			sqlmock.AnyArg(),
			"Cục Cảnh sát QLHC về TTXH",
			"https://cdn.example.com/front.jpg",
			"https://cdn.example.com/back.jpg",
			"https://cdn.example.com/portrait.jpg",
			(*int64)(nil),
			"",
			"pending",
		).
		WillReturnRows(sqlmock.NewRows([]string{
			"candidate_document_id", "candidate_document_candidate_id",
			"candidate_document_type", "candidate_document_number",
			"candidate_document_issue_date", "candidate_document_issue_place",
			"candidate_document_front_image_url", "candidate_document_back_image_url",
			"candidate_document_portrait_image_url",
			"candidate_document_verification_status", "candidate_document_rejection_reason",
			"candidate_document_ward_id", "candidate_document_province_id", "candidate_document_address_detail", "version",
		}).AddRow(
			int64(99), int64(10), "cccd", "040200001234",
			time.Now(), "Cục Cảnh sát QLHC về TTXH",
			"https://cdn.example.com/front.jpg", "https://cdn.example.com/back.jpg",
			"https://cdn.example.com/portrait.jpg",
			"pending", nil, nil, nil, "", 1,
		))

	// Atomic version guard on candidates (version=2 -> 3)
	mock.ExpectExec(`UPDATE candidates SET version = version \+ 1 WHERE candidate_id = \$1 AND candidate_is_deleted = FALSE AND version = \$2`).
		WithArgs(int64(10), 2).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectCommit()

	ver := 2
	doc, err := svc.UploadDocument(context.Background(), 50, request.UploadDocumentRequestDTO{
		DocType:          "cccd",
		DocNumber:        "040200001234",
		IssueDate:        "2021-06-01",
		IssuePlace:       "Cục Cảnh sát QLHC về TTXH",
		FrontImageURL:    "https://cdn.example.com/front.jpg",
		BackImageURL:     "https://cdn.example.com/back.jpg",
		PortraitImageURL: "https://cdn.example.com/portrait.jpg",
		Version:          &ver,
	})
	if err != nil {
		t.Fatalf("UploadDocument() unexpected error: %v", err)
	}
	if doc.VerificationStatus != "pending" {
		t.Fatalf("expected VerificationStatus='pending' on resubmit of rejected profile, got %q", doc.VerificationStatus)
	}
	if len(auditRec.logs) != 1 || len(auditRec.logs[0].OldValue) == 0 {
		t.Fatalf("expected audit log preserving prior rejected status & reason, got %+v", auditRec.logs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet SQL expectations: %v", err)
	}
}

func TestCandidateResubmit_PatchMyProfile_OnRejected_TransitionsToPendingWithVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer db.Close()

	auditRec := &recordingAuditService{}
	svc := candidate.NewService(db, auditRec, &fakeMediaService{}, nil)

	mock.ExpectQuery(`SELECT candidate_id FROM candidates`).
		WithArgs(int64(50)).
		WillReturnRows(sqlmock.NewRows([]string{"candidate_id"}).AddRow(int64(10)))
	mock.ExpectQuery(`SELECT EXISTS`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))

	dob := time.Date(2000, 5, 15, 0, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectQuery(`UPDATE candidates[\s\S]*WHERE candidate_id = \$7 AND candidate_is_deleted = FALSE AND version = \$8[\s\S]*RETURNING`).
		WithArgs("NGUYỄN VĂN A", "", "", "", "", (*int16)(nil), int64(10), 2).
		WillReturnRows(sqlmock.NewRows([]string{
			"candidate_id", "candidate_account_id", "candidate_full_name", "candidate_full_name_cn",
			"candidate_dob", "candidate_gender", "candidate_ethnicity", "candidate_religion",
			"candidate_birthplace", "candidate_nationality", "candidate_mother_tongue",
			"candidate_chinese_study_years", "version",
		}).AddRow(10, 50, "NGUYỄN VĂN A", nil, dob, "male", nil, nil, nil, "Việt Nam", nil, nil, 3))

	mock.ExpectExec(`UPDATE candidate_documents`).
		WithArgs(int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	ver := 2
	cand, err := svc.PatchMyProfile(context.Background(), 50, request.PatchProfileRequestDTO{
		FullName: "NGUYỄN VĂN A",
		Version:  &ver,
	})
	if err != nil {
		t.Fatalf("PatchMyProfile() error = %v", err)
	}
	if cand.Version != 3 {
		t.Fatalf("expected incremented version=3, got %d", cand.Version)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet SQL expectations: %v", err)
	}
}

func TestStaleVersion_OnResubmitAndReopen_Returns409OptimisticLockConflict(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-jwt-secret"

	t.Run("PATCH /me/candidate-profile stale version -> 409 OPTIMISTIC_LOCK_CONFLICT", func(t *testing.T) {
		db, mock, _ := sqlmock.New()
		defer db.Close()

		svc := candidate.NewService(db, &recordingAuditService{}, &fakeMediaService{}, nil)
		h := candidate.NewHandler(svc)

		mock.ExpectQuery(`SELECT candidate_id FROM candidates`).
			WithArgs(int64(50)).
			WillReturnRows(sqlmock.NewRows([]string{"candidate_id"}).AddRow(int64(10)))
		mock.ExpectQuery(`SELECT EXISTS`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
		mock.ExpectBegin()
		mock.ExpectQuery(`UPDATE candidates[\s\S]*version = \$8`).
			WithArgs("NGUYỄN VĂN A", "", "", "", "", (*int16)(nil), int64(10), 1).
			WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM candidates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectRollback()

		r := gin.New()
		r.Use(middleware.JWTAuth(secret))
		r.PATCH("/me/candidate-profile", h.PatchMyProfile)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPatch, "/me/candidate-profile", bytes.NewBufferString(`{"full_name":"NGUYỄN VĂN A","version":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTestJWT(t, secret, 50, "candidate"))
		r.ServeHTTP(w, req)

		if w.Code != http.StatusConflict {
			t.Fatalf("expected status 409, got %d body=%s", w.Code, w.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body["code"] != "OPTIMISTIC_LOCK_CONFLICT" {
			t.Fatalf("expected code='OPTIMISTIC_LOCK_CONFLICT', got %v", body)
		}
	})

	t.Run("POST /admin/candidates/:id/reopen-review stale version -> 409 OPTIMISTIC_LOCK_CONFLICT", func(t *testing.T) {
		db, mock, _ := sqlmock.New()
		defer db.Close()

		svc := candidate.NewService(db, &recordingAuditService{}, &fakeMediaService{}, nil)
		h := candidate.NewHandler(svc)

		mock.ExpectBegin()
		mock.ExpectExec(`UPDATE candidates SET version = version \+ 1 WHERE candidate_id = \$1 AND candidate_is_deleted = FALSE AND version = \$2`).
			WithArgs(int64(10), 1).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM candidates`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
		mock.ExpectRollback()

		r := gin.New()
		r.Use(middleware.JWTAuth(secret), middleware.RequireRole("admin"))
		r.POST("/admin/candidates/:id/reopen-review", h.AdminReopenReview)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/candidates/10/reopen-review", bytes.NewBufferString(`{"reason":"Mở lại hồ sơ theo yêu cầu","version":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTestJWT(t, secret, 99, "admin"))
		r.ServeHTTP(w, req)

		if w.Code != http.StatusConflict {
			t.Fatalf("expected status 409, got %d body=%s", w.Code, w.Body.String())
		}
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body["code"] != "OPTIMISTIC_LOCK_CONFLICT" {
			t.Fatalf("expected code='OPTIMISTIC_LOCK_CONFLICT', got %v", body)
		}
	})
}

func TestAdminReopenReview_PreconditionAndRBAC(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const secret = "test-jwt-secret"

	t.Run("RBAC: candidate role gets 403 Forbidden and unauthenticated gets 401", func(t *testing.T) {
		db, _, _ := sqlmock.New()
		defer db.Close()
		svc := candidate.NewService(db, nil, nil, nil)
		h := candidate.NewHandler(svc)

		r := gin.New()
		r.Use(middleware.JWTAuth(secret), middleware.RequireRole("admin"))
		r.POST("/admin/candidates/:id/reopen-review", h.AdminReopenReview)

		// Unauthenticated -> 401
		w401 := httptest.NewRecorder()
		req401 := httptest.NewRequest(http.MethodPost, "/admin/candidates/10/reopen-review", bytes.NewBufferString(`{"reason":"Thử mở lại","version":1}`))
		req401.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w401, req401)
		if w401.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for unauthenticated request, got %d", w401.Code)
		}

		// Candidate role -> 403
		w403 := httptest.NewRecorder()
		req403 := httptest.NewRequest(http.MethodPost, "/admin/candidates/10/reopen-review", bytes.NewBufferString(`{"reason":"Thử mở lại","version":1}`))
		req403.Header.Set("Content-Type", "application/json")
		req403.Header.Set("Authorization", "Bearer "+signTestJWT(t, secret, 50, "candidate"))
		r.ServeHTTP(w403, req403)
		if w403.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for candidate role, got %d", w403.Code)
		}
	})

	t.Run("non-rejected record (verified or pending) -> 409 Conflict", func(t *testing.T) {
		db, mock, _ := sqlmock.New()
		defer db.Close()

		svc := candidate.NewService(db, &recordingAuditService{}, &fakeMediaService{}, nil)
		h := candidate.NewHandler(svc)

		mock.ExpectBegin()
		mock.ExpectExec(`UPDATE candidates SET version = version \+ 1`).
			WithArgs(int64(10), 2).
			WillReturnResult(sqlmock.NewResult(0, 1))
		// Latest document is 'verified', so WHERE verification_status = 'rejected' affects 0 rows
		mock.ExpectExec(`UPDATE candidate_documents[\s\S]*candidate_document_verification_status = 'rejected'`).
			WithArgs(int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		r := gin.New()
		r.Use(middleware.JWTAuth(secret), middleware.RequireRole("admin"))
		r.POST("/admin/candidates/:id/reopen-review", h.AdminReopenReview)

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/candidates/10/reopen-review", bytes.NewBufferString(`{"reason":"Mở lại hồ sơ đã duyệt","version":2}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+signTestJWT(t, secret, 99, "admin"))
		r.ServeHTTP(w, req)

		if w.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict when reopening non-rejected record, got %d body=%s", w.Code, w.Body.String())
		}
	})
}
