-- =============================================================================
-- Migration 000029 Down: Revert Payment Refund Recipient Tracking
-- =============================================================================

ALTER TABLE payments
    DROP CONSTRAINT IF EXISTS chk_payments_refund_recipient_type,
    DROP COLUMN IF EXISTS payment_refund_recipient_account_note,
    DROP COLUMN IF EXISTS payment_refund_recipient_name,
    DROP COLUMN IF EXISTS payment_refund_recipient_type;
