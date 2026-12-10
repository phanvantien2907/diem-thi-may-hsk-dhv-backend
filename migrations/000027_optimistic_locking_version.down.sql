-- =============================================================================
-- Rollback Migration 000027: End-to-End Optimistic Locking (`version`)
-- =============================================================================

DROP TRIGGER IF EXISTS trg_wards_bump_version ON wards;
DROP TRIGGER IF EXISTS trg_provinces_bump_version ON provinces;
DROP TRIGGER IF EXISTS trg_certificate_deliveries_bump_version ON certificate_deliveries;
DROP TRIGGER IF EXISTS trg_certificates_bump_version ON certificates;
DROP TRIGGER IF EXISTS trg_exam_recheck_requests_bump_version ON exam_recheck_requests;
DROP TRIGGER IF EXISTS trg_exam_results_bump_version ON exam_results;
DROP TRIGGER IF EXISTS trg_payments_bump_version ON payments;
DROP TRIGGER IF EXISTS trg_exam_registrations_bump_version ON exam_registrations;
DROP TRIGGER IF EXISTS trg_exam_seats_bump_version ON exam_seats;
DROP TRIGGER IF EXISTS trg_exam_sessions_bump_version ON exam_sessions;
DROP TRIGGER IF EXISTS trg_exam_periods_bump_version ON exam_periods;
DROP TRIGGER IF EXISTS trg_candidate_documents_bump_version ON candidate_documents;
DROP TRIGGER IF EXISTS trg_candidates_bump_version ON candidates;
DROP TRIGGER IF EXISTS trg_accounts_bump_version ON accounts;

DROP FUNCTION IF EXISTS fn_bump_version_if_unchanged();

ALTER TABLE wards DROP COLUMN IF EXISTS version;
ALTER TABLE provinces DROP COLUMN IF EXISTS version;
ALTER TABLE certificate_deliveries DROP COLUMN IF EXISTS version;
ALTER TABLE certificates DROP COLUMN IF EXISTS version;
ALTER TABLE exam_recheck_requests DROP COLUMN IF EXISTS version;
ALTER TABLE exam_results DROP COLUMN IF EXISTS version;
ALTER TABLE payments DROP COLUMN IF EXISTS version;
ALTER TABLE exam_registrations DROP COLUMN IF EXISTS version;
ALTER TABLE exam_seats DROP COLUMN IF EXISTS version;
ALTER TABLE exam_sessions DROP COLUMN IF EXISTS version;
ALTER TABLE exam_periods DROP COLUMN IF EXISTS version;
ALTER TABLE candidate_documents DROP COLUMN IF EXISTS version;
ALTER TABLE candidates DROP COLUMN IF EXISTS version;
ALTER TABLE accounts DROP COLUMN IF EXISTS version;
