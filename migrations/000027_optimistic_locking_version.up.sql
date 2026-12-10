-- =============================================================================
-- Migration 000027: End-to-End Optimistic Locking (`version`) Concurrency Control
-- Adds `version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)` to all 14
-- mutable tables and attaches a BEFORE UPDATE safety trigger that bumps
-- `version = OLD.version + 1` whenever a non-version-explicit query or stored
-- procedure modifies a row (preventing double-increment when an explicit
-- `SET version = version + 1` query already incremented `NEW.version`).
-- =============================================================================

ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_accounts_version_min CHECK (version >= 1);

ALTER TABLE candidates
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_candidates_version_min CHECK (version >= 1);

ALTER TABLE candidate_documents
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_candidate_documents_version_min CHECK (version >= 1);

ALTER TABLE exam_periods
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_periods_version_min CHECK (version >= 1);

ALTER TABLE exam_sessions
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_sessions_version_min CHECK (version >= 1);

ALTER TABLE exam_seats
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_seats_version_min CHECK (version >= 1);

ALTER TABLE exam_registrations
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_registrations_version_min CHECK (version >= 1);

ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_payments_version_min CHECK (version >= 1);

ALTER TABLE exam_results
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_results_version_min CHECK (version >= 1);

ALTER TABLE exam_recheck_requests
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_exam_recheck_requests_version_min CHECK (version >= 1);

ALTER TABLE certificates
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_certificates_version_min CHECK (version >= 1);

ALTER TABLE certificate_deliveries
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_certificate_deliveries_version_min CHECK (version >= 1);

ALTER TABLE provinces
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_provinces_version_min CHECK (version >= 1);

ALTER TABLE wards
    ADD COLUMN IF NOT EXISTS version INTEGER NOT NULL DEFAULT 1
    CONSTRAINT chk_wards_version_min CHECK (version >= 1);

-- Automatic monotonic version bump for stored procedures, webhooks, and background crons
-- that update rows without writing `SET version = version + 1` explicitly.
CREATE OR REPLACE FUNCTION fn_bump_version_if_unchanged() RETURNS trigger AS $$
BEGIN
    IF NEW.version IS NULL OR NEW.version = OLD.version THEN
        NEW.version := OLD.version + 1;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER trg_accounts_bump_version
    BEFORE UPDATE ON accounts
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_candidates_bump_version
    BEFORE UPDATE ON candidates
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_candidate_documents_bump_version
    BEFORE UPDATE ON candidate_documents
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_periods_bump_version
    BEFORE UPDATE ON exam_periods
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_sessions_bump_version
    BEFORE UPDATE ON exam_sessions
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_seats_bump_version
    BEFORE UPDATE ON exam_seats
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_registrations_bump_version
    BEFORE UPDATE ON exam_registrations
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_payments_bump_version
    BEFORE UPDATE ON payments
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_results_bump_version
    BEFORE UPDATE ON exam_results
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_exam_recheck_requests_bump_version
    BEFORE UPDATE ON exam_recheck_requests
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_certificates_bump_version
    BEFORE UPDATE ON certificates
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_certificate_deliveries_bump_version
    BEFORE UPDATE ON certificate_deliveries
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_provinces_bump_version
    BEFORE UPDATE ON provinces
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();

CREATE OR REPLACE TRIGGER trg_wards_bump_version
    BEFORE UPDATE ON wards
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();
