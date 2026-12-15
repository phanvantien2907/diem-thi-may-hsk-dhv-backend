-- =============================================================================
-- Migration 000028: Candidate Guardians & Birth Certificate Support (< 14 years)
-- Complies with Article 19, Vietnam Identity Law 2023 (Luật Căn cước 2023):
--   - Citizens >= 14 years old MUST use CCCD/CMND or Passport.
--   - Citizens < 14 years old without a CCCD card may submit 'birth_certificate'
--     (Giấy khai sinh / VNeID Personal ID Notice) accompanied by mandatory
--     legal guardian identification and proof documents.
-- =============================================================================

-- 1. Expand candidate_document_type CHECK constraint to allow 'birth_certificate'
ALTER TABLE candidate_documents
    DROP CONSTRAINT IF EXISTS candidate_documents_candidate_document_type_check;

ALTER TABLE candidate_documents
    ADD CONSTRAINT candidate_documents_candidate_document_type_check
    CHECK (candidate_document_type IN ('cccd', 'passport', 'birth_certificate'));

-- 2. Create candidate_guardians table (PostgreSQL 16 | Soft-delete | Optimistic Locking)
CREATE TABLE IF NOT EXISTS candidate_guardians (
    guardian_id                    BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    guardian_candidate_id          BIGINT       NOT NULL REFERENCES candidates (candidate_id),
    guardian_full_name             VARCHAR(150) NOT NULL,
    guardian_relationship          VARCHAR(30)  NOT NULL
                                        CHECK (guardian_relationship IN ('father', 'mother', 'legal_guardian')),
    guardian_id_number             VARCHAR(20)  NOT NULL,
    guardian_phone                 VARCHAR(20)  NOT NULL,
    guardian_email                 VARCHAR(150),
    guardian_front_image_url       VARCHAR(255) NOT NULL,
    guardian_back_image_url        VARCHAR(255) NOT NULL,
    guardian_authorization_doc_url VARCHAR(255),
    guardian_is_deleted            BOOLEAN      NOT NULL DEFAULT FALSE,
    guardian_deleted_at            TIMESTAMPTZ,
    guardian_created_at            TIMESTAMPTZ  NOT NULL DEFAULT now(),
    guardian_updated_at            TIMESTAMPTZ  NOT NULL DEFAULT now(),
    version                        INTEGER      NOT NULL DEFAULT 1
                                        CONSTRAINT chk_candidate_guardians_version_min CHECK (version >= 1)
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_candidate_guardians_active
    ON candidate_guardians (guardian_candidate_id)
    WHERE guardian_is_deleted = FALSE;

CREATE INDEX IF NOT EXISTS idx_candidate_guardians_candidate
    ON candidate_guardians (guardian_candidate_id)
    WHERE guardian_is_deleted = FALSE;

CREATE OR REPLACE TRIGGER trg_candidate_guardians_updated_at
    BEFORE UPDATE ON candidate_guardians
    FOR EACH ROW EXECUTE FUNCTION fn_touch_updated_at('guardian_updated_at');

CREATE OR REPLACE TRIGGER trg_candidate_guardians_bump_version
    BEFORE UPDATE ON candidate_guardians
    FOR EACH ROW EXECUTE FUNCTION fn_bump_version_if_unchanged();
