-- Rollback Migration 000026: PayOS webhook retry & recovery queue.

DROP TRIGGER IF EXISTS trg_payment_webhook_retries_touch ON payment_webhook_retries;
DROP INDEX IF EXISTS idx_payment_webhook_retries_due;
DROP INDEX IF EXISTS uq_payment_webhook_retries_open;
DROP TABLE IF EXISTS payment_webhook_retries;
