-- =============================================================================
-- Migration 000029: Payment Refund Recipient Tracking (Under-14 Protection)
-- Records who receives manual bank refunds ('original_payer' | 'legal_guardian' | 'candidate'),
-- preventing direct refunds to under-14 candidates and ensuring accounting auditability.
-- =============================================================================

ALTER TABLE payments
    ADD COLUMN IF NOT EXISTS payment_refund_recipient_type VARCHAR(30)
        CONSTRAINT chk_payments_refund_recipient_type
        CHECK (payment_refund_recipient_type IN ('original_payer', 'legal_guardian', 'candidate')),
    ADD COLUMN IF NOT EXISTS payment_refund_recipient_name VARCHAR(150),
    ADD COLUMN IF NOT EXISTS payment_refund_recipient_account_note VARCHAR(255);
