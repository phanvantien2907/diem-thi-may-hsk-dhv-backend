//go:build ignore

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
)

const defaultPaymentUsers = 1000 // Có thể đổi qua biến môi trường K6_PAY_USERS (tối đa 32,767 do exam_seat_number là SMALLINT)

// PaymentUserData represents one entry in payment_users.json for k6 payment/webhook load tests.
type PaymentUserData struct {
	Token          string `json:"token"`
	ExamSessionID  int64  `json:"exam_session_id"`
	AccountID      int64  `json:"account_id"`
	CandidateID    int64  `json:"candidate_id"`
	RegistrationID int64  `json:"registration_id,omitempty"`
	Role           string `json:"role"`
}

func main() {
	_ = godotenv.Load("../.env")
	dbURL := os.Getenv("DATABASE_URL")
	jwtSecret := os.Getenv("JWT_SECRET")
	if dbURL == "" || jwtSecret == "" {
		log.Fatal("Thiếu DATABASE_URL hoặc JWT_SECRET trong .env")
	}

	if os.Getenv("MOCK_PAYOS") != "true" {
		log.Println("⚠️  Lưu ý: MOCK_PAYOS hiện chưa bật ('true'). Khi chạy make ltp trên local/staging, hãy chạy API server với MOCK_PAYOS=true để tránh gọi API PayOS thật.")
	}
	const defaultK6ChecksumKey = "16daddd823fb554d17fc26bb8a769d20ef30620eaa546c1a0398a724cd5be90b"
	if envKey := os.Getenv("PAY_OS_CHECKSUM_KEY"); envKey != "" && envKey != defaultK6ChecksumKey {
		log.Println("⚠️  PAY_OS_CHECKSUM_KEY trong .env khác với checksumKey mặc định của script k6; khi chạy make ltp hãy truyền PAY_OS_CHECKSUM_KEY hoặc cập nhật checksumKey trong k6_payment_test.js.")
	}

	numUsers := envInt("K6_PAY_USERS", defaultPaymentUsers)
	if numUsers <= 0 || numUsers > 32767 {
		log.Fatalf("K6_PAY_USERS phải trong khoảng [1..32767], giá trị nhận được: %d", numUsers)
	}

	db, err := sql.Open("postgres", dbURL)
	if err != nil {
		log.Fatalf("failed to connect to db: %v", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("failed to ping db: %v", err)
	}

	// 1. Dọn sạch dữ liệu K6_PAY cũ theo đúng thứ tự khóa ngoại (FK).
	log.Println("Cleaning up old K6_PAY data...")
	cleanupPaymentTestData(ctx, db)

	// 2. Tra cứu role_id động thay vì hardcode ID.
	adminRoleID := lookupRoleID(ctx, db, "admin")
	candRoleID := lookupRoleID(ctx, db, "candidate")

	// 3. Tạo đợt thi, phòng thi, ca thi mở đăng ký + numUsers ghế đang ở trạng thái 'held'.
	log.Printf("Setting up K6_PAY session with %d pre-held seats & pending_payment registrations...\n", numUsers)

	var examTypeID, examRoomID, examPeriodID, examSessionID int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO exam_types (exam_type_code, exam_type_name, exam_type_description)
		VALUES ('K6_PAY', 'K6 Payment Load Test', 'Dữ liệu kiểm thử tải Payment/Webhook k6')
		RETURNING exam_type_id`,
	).Scan(&examTypeID); err != nil {
		log.Fatalf("insert exam_types failed: %v", err)
	}

	if err := db.QueryRowContext(ctx, `
		INSERT INTO exam_rooms (exam_room_name, exam_room_capacity)
		VALUES ('K6 Pay Room', $1)
		RETURNING exam_room_id`, numUsers,
	).Scan(&examRoomID); err != nil {
		log.Fatalf("insert exam_rooms failed: %v", err)
	}

	if err := db.QueryRowContext(ctx, `
		INSERT INTO exam_periods (
			exam_period_name, exam_period_code,
			exam_period_start_date, exam_period_end_date,
			exam_period_registration_start, exam_period_registration_deadline,
			exam_period_status
		) VALUES (
			'Đợt thi K6 Payment Test', 'K6_PAY_PERIOD',
			CURRENT_DATE + 7, CURRENT_DATE + 7,
			now() - interval '1 hour', now() + interval '7 days',
			'registration_open'
		) RETURNING exam_period_id`,
	).Scan(&examPeriodID); err != nil {
		log.Fatalf("insert exam_periods failed: %v", err)
	}

	if err := db.QueryRowContext(ctx, `
		INSERT INTO exam_sessions (
			exam_session_exam_type_id, exam_session_exam_room_id, exam_session_exam_period_id,
			exam_session_name, exam_session_date, exam_session_shift,
			exam_session_capacity, exam_session_fee, exam_session_registration_deadline,
			exam_session_status
		) VALUES (
			$1, $2, $3,
			'HSK K6 Payment Load Test', CURRENT_DATE + 7, 'morning',
			$4, 500000, now() + interval '7 days',
			'open'
		) RETURNING exam_session_id`,
		examTypeID, examRoomID, examPeriodID, numUsers,
	).Scan(&examSessionID); err != nil {
		log.Fatalf("insert exam_sessions failed: %v", err)
	}

	// 4. Tạo 1 Admin account (index 0) để tương thích khi cần gọi Admin endpoints.
	users := make([]PaymentUserData, 0, numUsers+1)
	var adminAccID int64
	if err := db.QueryRowContext(ctx, `
		INSERT INTO accounts (account_role_id, account_username, account_full_name, account_password_hash, account_email, account_status)
		VALUES ($1, 'k6_pay_admin', 'K6 Pay Admin', 'hash', 'k6payadmin@test.com', 'active')
		RETURNING account_id`, adminRoleID,
	).Scan(&adminAccID); err != nil {
		log.Fatalf("insert admin account failed: %v", err)
	}
	users = append(users, PaymentUserData{
		Token:         signJWT(jwtSecret, adminAccID, "admin"),
		ExamSessionID: examSessionID,
		AccountID:     adminAccID,
		Role:          "admin",
	})

	// 5. Tạo numUsers thí sinh + ghế 'held' + phiếu 'pending_payment' theo batch.
	const chunkSize = 250
	for start := 1; start <= numUsers; start += chunkSize {
		end := start + chunkSize - 1
		if end > numUsers {
			end = numUsers
		}

		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			log.Fatalf("begin tx failed: %v", err)
		}

		for idx := start; idx <= end; idx++ {
			var accID, candID, seatID, regID int64
			err := tx.QueryRowContext(ctx, `
				INSERT INTO accounts (account_role_id, account_username, account_full_name, account_password_hash, account_email, account_status)
				VALUES ($1, $2, $3, 'hash', $4, 'active')
				RETURNING account_id`,
				candRoleID, fmt.Sprintf("k6_pay_user_%d", idx), fmt.Sprintf("K6 Pay User %d", idx), fmt.Sprintf("k6payuser%d@test.com", idx),
			).Scan(&accID)
			if err != nil {
				_ = tx.Rollback()
				log.Fatalf("insert account %d failed: %v", idx, err)
			}

			err = tx.QueryRowContext(ctx, `
				INSERT INTO candidates (candidate_account_id, candidate_full_name, candidate_gender, candidate_dob)
				VALUES ($1, $2, 'male', '2000-01-01')
				RETURNING candidate_id`,
				accID, fmt.Sprintf("K6 Pay User %d", idx),
			).Scan(&candID)
			if err != nil {
				_ = tx.Rollback()
				log.Fatalf("insert candidate %d failed: %v", idx, err)
			}

			err = tx.QueryRowContext(ctx, `
				INSERT INTO exam_seats (exam_seat_exam_session_id, exam_seat_number, exam_seat_status, exam_seat_held_until)
				VALUES ($1, $2, 'held', now() + interval '24 hours')
				RETURNING exam_seat_id`,
				examSessionID, idx,
			).Scan(&seatID)
			if err != nil {
				_ = tx.Rollback()
				log.Fatalf("insert seat %d failed: %v", idx, err)
			}

			err = tx.QueryRowContext(ctx, `
				INSERT INTO exam_registrations (exam_registration_candidate_id, exam_registration_exam_session_id, exam_registration_exam_seat_id, exam_registration_status)
				VALUES ($1, $2, $3, 'pending_payment')
				RETURNING exam_registration_id`,
				candID, examSessionID, seatID,
			).Scan(&regID)
			if err != nil {
				_ = tx.Rollback()
				log.Fatalf("insert registration %d failed: %v", idx, err)
			}

			users = append(users, PaymentUserData{
				Token:          signJWT(jwtSecret, accID, "candidate"),
				ExamSessionID:  examSessionID,
				AccountID:      accID,
				CandidateID:    candID,
				RegistrationID: regID,
				Role:           "candidate",
			})
		}

		if err := tx.Commit(); err != nil {
			log.Fatalf("commit tx failed: %v", err)
		}
		if end%500 == 0 || end == numUsers {
			log.Printf("Prepared %d/%d payment registrations...\n", end, numUsers)
		}
	}

	// 6. Ghi ra payment_users.json.
	writeJSON("payment_users.json", users)
	log.Printf("Done! Wrote payment_users.json (%d candidates + 1 admin, exam_session_id=%d)\n", numUsers, examSessionID)
}

func cleanupPaymentTestData(ctx context.Context, db *sql.DB) {
	sessionFilter := `
		SELECT es.exam_session_id FROM exam_sessions es
		LEFT JOIN exam_types et ON et.exam_type_id = es.exam_session_exam_type_id
		LEFT JOIN exam_periods ep ON ep.exam_period_id = es.exam_session_exam_period_id
		WHERE et.exam_type_code = 'K6_PAY' OR ep.exam_period_code = 'K6_PAY_PERIOD'`
	regFilter := fmt.Sprintf(`SELECT exam_registration_id FROM exam_registrations WHERE exam_registration_exam_session_id IN (%s)`, sessionFilter)
	payFilter := fmt.Sprintf(`SELECT payment_id FROM payments WHERE payment_exam_registration_id IN (%s)`, regFilter)
	resultFilter := fmt.Sprintf(`SELECT exam_result_id FROM exam_results WHERE exam_result_exam_registration_id IN (%s)`, regFilter)
	certFilter := fmt.Sprintf(`SELECT certificate_id FROM certificates WHERE certificate_exam_result_id IN (%s)`, resultFilter)
	acctFilter := `SELECT account_id FROM accounts WHERE account_username LIKE 'k6_pay_%'`

	queries := []string{
		fmt.Sprintf(`DELETE FROM payment_suspense_transactions WHERE suspense_matched_payment_id IN (%s) OR suspense_matched_registration_id IN (%s) OR suspense_matched_by_admin_id IN (%s)`, payFilter, regFilter, acctFilter),
		fmt.Sprintf(`DELETE FROM payment_webhook_logs WHERE webhook_log_payment_id IN (%s)`, payFilter),
		fmt.Sprintf(`UPDATE payments SET payment_parent_payment_id = NULL WHERE payment_exam_registration_id IN (%s)`, regFilter),
		fmt.Sprintf(`DELETE FROM payments WHERE payment_exam_registration_id IN (%s)`, regFilter),
		fmt.Sprintf(`DELETE FROM certificate_deliveries WHERE certificate_delivery_certificate_id IN (%s)`, certFilter),
		fmt.Sprintf(`DELETE FROM certificates WHERE certificate_exam_result_id IN (%s)`, resultFilter),
		fmt.Sprintf(`DELETE FROM exam_recheck_requests WHERE exam_recheck_exam_result_id IN (%s)`, resultFilter),
		fmt.Sprintf(`DELETE FROM exam_results WHERE exam_result_exam_registration_id IN (%s)`, regFilter),
		fmt.Sprintf(`DELETE FROM exam_waitlists WHERE exam_waitlist_exam_session_id IN (%s)`, sessionFilter),
		fmt.Sprintf(`UPDATE exam_registrations SET exam_registration_transferred_from_id = NULL WHERE exam_registration_exam_session_id IN (%s)`, sessionFilter),
		fmt.Sprintf(`DELETE FROM exam_registrations WHERE exam_registration_exam_session_id IN (%s)`, sessionFilter),
		fmt.Sprintf(`DELETE FROM exam_seats WHERE exam_seat_exam_session_id IN (%s)`, sessionFilter),
		fmt.Sprintf(`DELETE FROM exam_sessions WHERE exam_session_id IN (%s)`, sessionFilter),
		`DELETE FROM exam_periods WHERE exam_period_code = 'K6_PAY_PERIOD'`,
		`DELETE FROM exam_rooms WHERE exam_room_name = 'K6 Pay Room'`,
		`DELETE FROM exam_types WHERE exam_type_code = 'K6_PAY'`,
		fmt.Sprintf(`DELETE FROM audit_logs WHERE audit_log_actor_account_id IN (%s)`, acctFilter),
		fmt.Sprintf(`DELETE FROM notifications WHERE notification_account_id IN (%s)`, acctFilter),
		fmt.Sprintf(`DELETE FROM auth_sessions WHERE auth_session_account_id IN (%s)`, acctFilter),
		fmt.Sprintf(`UPDATE candidates SET candidate_review_locked_by = NULL WHERE candidate_review_locked_by IN (%s)`, acctFilter),
		fmt.Sprintf(`UPDATE candidates SET candidate_last_viewed_by = NULL WHERE candidate_last_viewed_by IN (%s)`, acctFilter),
		fmt.Sprintf(`DELETE FROM candidates WHERE candidate_account_id IN (%s)`, acctFilter),
		`DELETE FROM accounts WHERE account_username LIKE 'k6_pay_%'`,
	}

	for _, q := range queries {
		if _, err := db.ExecContext(ctx, q); err != nil {
			log.Fatalf("cleanup error on %s: %v", q, err)
		}
	}
}

func lookupRoleID(ctx context.Context, db *sql.DB, code string) int64 {
	var id int64
	if err := db.QueryRowContext(ctx, `SELECT role_id FROM roles WHERE role_code = $1 AND role_is_deleted = FALSE`, code).Scan(&id); err != nil {
		log.Fatalf("lookup role %q failed: %v", code, err)
	}
	return id
}

func signJWT(secret string, accID int64, role string) string {
	claims := jwt.MapClaims{
		"sub":       strconv.FormatInt(accID, 10),
		"user_id":   accID,
		"user_role": role,
		"exp":       jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
		"iat":       jwt.NewNumericDate(time.Now()),
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(secret))
	if err != nil {
		log.Fatalf("sign jwt failed: %v", err)
	}
	return tok
}

func writeJSON(path string, v any) {
	f, err := os.Create(path)
	if err != nil {
		log.Fatalf("create %s failed: %v", path, err)
	}
	defer f.Close()

	b, err := json.Marshal(v)
	if err != nil {
		log.Fatalf("marshal %s failed: %v", path, err)
	}
	if _, err := f.Write(b); err != nil {
		log.Fatalf("write %s failed: %v", path, err)
	}
}

func envInt(key string, fallback int) int {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		log.Fatalf("invalid integer env %s=%q: %v", key, raw, err)
	}
	return v
}
