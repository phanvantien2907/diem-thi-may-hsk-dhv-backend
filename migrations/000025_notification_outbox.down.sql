-- Rollback Migration 000025: Transactional outbox for notification events.

DROP TRIGGER IF EXISTS trg_notification_outbox_touch ON notification_outbox;
DROP INDEX IF EXISTS idx_notification_outbox_due;
DROP TABLE IF EXISTS notification_outbox;
