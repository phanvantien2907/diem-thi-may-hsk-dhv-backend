-- =============================================================================
-- Migration 000028 Down: Revert Candidate Guardians & Birth Certificate Support
-- =============================================================================

DROP TRIGGER IF EXISTS trg_candidate_guardians_bump_version ON candidate_guardians;
DROP TRIGGER IF EXISTS trg_candidate_guardians_updated_at ON candidate_guardians;
DROP INDEX IF EXISTS idx_candidate_guardians_candidate;
DROP INDEX IF EXISTS uq_candidate_guardians_active;
DROP TABLE IF EXISTS candidate_guardians;

ALTER TABLE candidate_documents
    DROP CONSTRAINT IF EXISTS candidate_documents_candidate_document_type_check;

ALTER TABLE candidate_documents
    ADD CONSTRAINT candidate_documents_candidate_document_type_check
    CHECK (candidate_document_type IN ('cccd', 'passport'));
