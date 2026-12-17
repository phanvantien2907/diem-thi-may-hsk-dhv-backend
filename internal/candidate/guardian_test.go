package candidate

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/hskvinh/backend/internal/candidate/dto/request"
	"github.com/hskvinh/backend/internal/candidate/entities"
	"github.com/hskvinh/backend/internal/candidate/enum"
	"github.com/hskvinh/backend/internal/exception"
)

func TestCalculateAgeAndIsUnder14OnDate(t *testing.T) {
	loc := vietnamLocation
	cases := []struct {
		name        string
		dob         time.Time
		ref         time.Time
		wantAge     int
		wantUnder14 bool
	}{
		{
			name:        "day before 14th birthday -> 13 (under 14)",
			dob:         time.Date(2012, 6, 15, 0, 0, 0, 0, loc),
			ref:         time.Date(2026, 6, 14, 0, 0, 0, 0, loc),
			wantAge:     13,
			wantUnder14: true,
		},
		{
			name:        "exact 14th birthday -> 14 (not under 14)",
			dob:         time.Date(2012, 6, 15, 0, 0, 0, 0, loc),
			ref:         time.Date(2026, 6, 15, 0, 0, 0, 0, loc),
			wantAge:     14,
			wantUnder14: false,
		},
		{
			name:        "leap day birthday Feb 29 on Feb 28 of non-leap year -> still 13",
			dob:         time.Date(2012, 2, 29, 0, 0, 0, 0, loc),
			ref:         time.Date(2026, 2, 28, 0, 0, 0, 0, loc),
			wantAge:     13,
			wantUnder14: true,
		},
		{
			name:        "leap day birthday Feb 29 on Mar 1 of non-leap year -> 14",
			dob:         time.Date(2012, 2, 29, 0, 0, 0, 0, loc),
			ref:         time.Date(2026, 3, 1, 0, 0, 0, 0, loc),
			wantAge:     14,
			wantUnder14: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CalculateAgeOnDate(tc.dob, tc.ref); got != tc.wantAge {
				t.Fatalf("CalculateAgeOnDate() = %d, want %d", got, tc.wantAge)
			}
			if got := IsUnder14OnDate(tc.dob, tc.ref); got != tc.wantUnder14 {
				t.Fatalf("IsUnder14OnDate() = %v, want %v", got, tc.wantUnder14)
			}
		})
	}
}

func TestValidateBirthCertificateEligibility(t *testing.T) {
	ref := time.Date(2026, 12, 15, 0, 0, 0, 0, vietnamLocation)
	dobUnder14 := time.Date(2014, 5, 10, 0, 0, 0, 0, vietnamLocation)
	dob14Plus := time.Date(2012, 5, 10, 0, 0, 0, 0, vietnamLocation)

	validFather := &request.GuardianInfoRequestDTO{
		FullName:      "NGUYỄN VĂN CHA",
		Relationship:  "father",
		IDNumber:      "040085001234",
		Phone:         "0912345678",
		FrontImageURL: "https://cdn.example.com/g_front.jpg",
		BackImageURL:  "https://cdn.example.com/g_back.jpg",
	}

	// 1. >= 14 years old MUST be rejected
	if err := ValidateBirthCertificateEligibility(dob14Plus, ref, validFather); err == nil {
		t.Fatal("expected error for >= 14 candidate using birth_certificate")
	} else {
		var policyErr *GuardianPolicyError
		if !errors.As(err, &policyErr) {
			t.Fatalf("expected *GuardianPolicyError, got %T", err)
		}
	}

	// 2. < 14 years old missing guardian MUST be rejected
	if err := ValidateBirthCertificateEligibility(dobUnder14, ref, nil); err == nil {
		t.Fatal("expected error when guardian is nil")
	}

	// 3. < 14 years old legal_guardian missing authorization doc MUST be rejected
	legalNoAuth := *validFather
	legalNoAuth.Relationship = "legal_guardian"
	legalNoAuth.AuthorizationDocURL = ""
	if err := ValidateBirthCertificateEligibility(dobUnder14, ref, &legalNoAuth); err == nil {
		t.Fatal("expected error when legal_guardian lacks authorization_doc_url")
	}

	// 4. < 14 years old legal_guardian WITH authorization doc MUST pass
	legalWithAuth := legalNoAuth
	legalWithAuth.AuthorizationDocURL = "https://cdn.example.com/g_auth.jpg"
	if err := ValidateBirthCertificateEligibility(dobUnder14, ref, &legalWithAuth); err != nil {
		t.Fatalf("unexpected error for valid legal_guardian: %v", err)
	}

	// 5. < 14 years old with valid father MUST pass
	if err := ValidateBirthCertificateEligibility(dobUnder14, ref, validFather); err != nil {
		t.Fatalf("unexpected error for valid father: %v", err)
	}
}

func TestUploadDocument_BirthCertificate_Under14_UpsertsGuardian(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	svc := NewService(db, nil, nil, nil)
	dobUnder14 := NowVietnam().AddDate(-12, 0, 0)
	issueDate := time.Date(2014, 6, 1, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT candidate_id FROM candidates WHERE candidate_account_id = \$1 AND candidate_is_deleted = FALSE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"candidate_id"}).AddRow(int64(55)))

	mock.ExpectQuery(`SELECT candidate_dob FROM candidates WHERE candidate_id = \$1 AND candidate_is_deleted = FALSE`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"candidate_dob"}).AddRow(dobUnder14))

	mock.ExpectQuery(`SELECT candidate_document_candidate_id`).
		WithArgs("040214009999", int64(55)).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectQuery(`SELECT a\.account_id`).
		WithArgs("040214009999", int64(55)).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT candidate_document_verification_status, candidate_document_rejection_reason FROM candidate_documents`).
		WithArgs(int64(55)).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(`UPDATE candidate_documents\s+SET candidate_document_verification_status = 'pending'`).
		WithArgs(int64(55)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO candidate_documents`).
		WillReturnRows(sqlmock.NewRows([]string{
			"candidate_document_id", "candidate_document_candidate_id",
			"candidate_document_type", "candidate_document_number",
			"candidate_document_issue_date", "candidate_document_issue_place",
			"candidate_document_front_image_url", "candidate_document_back_image_url",
			"candidate_document_portrait_image_url",
			"candidate_document_verification_status", "candidate_document_rejection_reason",
			"candidate_document_ward_id", "province_id", "candidate_document_address_detail", "version",
		}).AddRow(
			int64(101), int64(55), "birth_certificate", "040214009999",
			issueDate, "UBND Phường Trường Thi",
			"https://cdn.example.com/birth.jpg", nil, "https://cdn.example.com/portrait.jpg",
			"pending", nil, nil, nil, nil, 1,
		))

	mock.ExpectQuery(`SELECT guardian_id, version\s+FROM candidate_guardians`).
		WithArgs(int64(55)).
		WillReturnError(sql.ErrNoRows)

	mock.ExpectQuery(`INSERT INTO candidate_guardians`).
		WillReturnRows(sqlmock.NewRows([]string{
			"guardian_id", "guardian_candidate_id", "guardian_full_name", "guardian_relationship",
			"guardian_id_number", "guardian_phone", "guardian_email",
			"guardian_front_image_url", "guardian_back_image_url", "guardian_authorization_doc_url",
			"version",
		}).AddRow(
			int64(77), int64(55), "NGUYỄN VĂN CHA", "father",
			"040085001234", "0912345678", nil,
			"https://cdn.example.com/g_front.jpg", "https://cdn.example.com/g_back.jpg", nil,
			1,
		))

	mock.ExpectExec(`UPDATE candidates SET version = version \+ 1`).
		WithArgs(int64(55)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	mock.ExpectCommit()

	req := request.UploadDocumentRequestDTO{
		DocType:          "birth_certificate",
		DocNumber:        "040214009999",
		IssueDate:        "2014-06-01",
		IssuePlace:       "UBND Phường Trường Thi",
		FrontImageURL:    "https://cdn.example.com/birth.jpg",
		PortraitImageURL: "https://cdn.example.com/portrait.jpg",
		Guardian: &request.GuardianInfoRequestDTO{
			FullName:      "NGUYỄN VĂN CHA",
			Relationship:  "father",
			IDNumber:      "040085001234",
			Phone:         "0912345678",
			FrontImageURL: "https://cdn.example.com/g_front.jpg",
			BackImageURL:  "https://cdn.example.com/g_back.jpg",
		},
	}

	resp, err := svc.UploadDocument(context.Background(), 10, req)
	if err != nil {
		t.Fatalf("UploadDocument() unexpected error: %v", err)
	}
	if resp.DocType != "birth_certificate" || resp.Guardian == nil || resp.Guardian.ID != 77 || resp.Guardian.Version != 1 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestUpsertCandidateGuardianTx_OptimisticLockConflict(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	svc := NewService(db, nil, nil, nil)
	staleVersion := 1

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT guardian_id, version\s+FROM candidate_guardians`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"guardian_id", "version"}).AddRow(int64(77), 2))

	mock.ExpectQuery(`UPDATE candidate_guardians`).
		WillReturnError(sql.ErrNoRows)
	mock.ExpectRollback()

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	_, err = svc.upsertCandidateGuardianTx(context.Background(), tx, 55, &request.GuardianInfoRequestDTO{
		FullName:      "NGUYỄN VĂN CHA",
		Relationship:  "father",
		IDNumber:      "040085001234",
		Phone:         "0912345678",
		FrontImageURL: "https://cdn.example.com/g_front.jpg",
		BackImageURL:  "https://cdn.example.com/g_back.jpg",
		Version:       &staleVersion,
	})
	_ = tx.Rollback()

	if !errors.Is(err, exception.ErrOptimisticLockConflict) {
		t.Fatalf("expected ErrOptimisticLockConflict, got %v", err)
	}
}

func TestToAdminMaskedGuardianResponseDTO_MasksPII(t *testing.T) {
	authURL := "https://cdn.example.com/auth.jpg"
	masked := ToAdminMaskedGuardianResponseDTO(entities.CandidateGuardianEntity{
		GuardianID:                  77,
		GuardianCandidateID:         55,
		GuardianFullName:            "NGUYỄN VĂN CHA",
		GuardianRelationship:        enum.GuardianRelationshipLegalGuardian,
		GuardianIDNumber:            "040085001234",
		GuardianPhone:               "0912345678",
		GuardianFrontImageURL:       "https://cdn.example.com/front.jpg",
		GuardianBackImageURL:        "https://cdn.example.com/back.jpg",
		GuardianAuthorizationDocURL: &authURL,
		Version:                     1,
	})

	if !masked.PiiLocked {
		t.Fatal("expected PiiLocked=true")
	}
	if masked.FrontImageURL != "" || masked.BackImageURL != "" || masked.AuthorizationDocURL != nil {
		t.Fatalf("expected all image URLs withheld, got %+v", masked)
	}
	if !masked.HasFrontImage || !masked.HasBackImage || !masked.HasAuthorizationDoc {
		t.Fatalf("expected Has* flags true, got %+v", masked)
	}
	if masked.IDNumber == "040085001234" || masked.Phone == "0912345678" {
		t.Fatalf("expected IDNumber and Phone masked, got id=%q phone=%q", masked.IDNumber, masked.Phone)
	}
}

func TestCheckGuardianAgeFromID_Strict9Or12AndMin18(t *testing.T) {
	ref := time.Date(2026, 12, 15, 0, 0, 0, 0, vietnamLocation)

	// 10-digit and 11-digit IDs MUST be rejected (strictly 9 or 12 digits only)
	for _, bad := range []string{"1234567890", "12345678901", "12345678"} {
		if _, err := CheckGuardianAgeFromID(bad, ref); err == nil {
			t.Fatalf("expected error for invalid length ID %q", bad)
		}
	}

	// 12-digit CCCD born 2010 (century digit 2, yy=10 -> 16 years old in 2026) -> MUST be rejected
	if _, err := CheckGuardianAgeFromID("040210001234", ref); err == nil {
		t.Fatal("expected error for under-18 guardian CCCD (born 2010)")
	}

	// 12-digit CCCD born 2008 (century digit 3, yy=08 -> 18 in 2026, borderline) -> allowed with manualCheckRequired=true
	manual, err := CheckGuardianAgeFromID("040308001234", ref)
	if err != nil || !manual {
		t.Fatalf("expected borderline 18yo CCCD allowed with manualCheckRequired=true, got manual=%v err=%v", manual, err)
	}

	// 12-digit CCCD born 1985 (century digit 0, yy=85 -> 41 in 2026) -> allowed with manualCheckRequired=false
	manual, err = CheckGuardianAgeFromID("040085001234", ref)
	if err != nil || manual {
		t.Fatalf("expected adult CCCD allowed with manualCheckRequired=false, got manual=%v err=%v", manual, err)
	}

	// 9-digit CMND -> MUST be rejected with expired document message (deprecated effective 01/01/2025)
	if _, err := CheckGuardianAgeFromID("187654321", ref); err == nil {
		t.Fatal("expected error for deprecated 9-digit CMND guardian ID")
	} else if err.Error() != "Giấy tờ này không còn hiệu lực." {
		t.Fatalf("expected expired document message, got: %v", err)
	}
}
