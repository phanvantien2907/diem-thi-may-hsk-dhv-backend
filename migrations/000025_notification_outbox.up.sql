-- Migration 000025: Transactional outbox for notification events.
-- Domain services insert an event row inside their business transaction; the outbox
-- relay then persists notifications and pushes WebSocket events with retry/backoff.

CREATE TABLE IF NOT EXISTS notification_outbox (
    outbox_id           BIGINT GENERATED ALWAYS AS IDENTITY,
    outbox_event_type   VARCHAR(40) NOT NULL,
    outbox_payload      JSONB       NOT NULL,
    outbox_status       VARCHAR(12) NOT NULL DEFAULT 'pending'
                             CHECK (outbox_status IN ('pending', 'processing', 'processed', 'failed')),
    outbox_retry_count  INT         NOT NULL DEFAULT 0,
    outbox_max_retries  INT         NOT NULL DEFAULT 5,
    outbox_next_retry_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    outbox_last_error   TEXT,
    outbox_processed_at TIMESTAMPTZ,
    outbox_created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    outbox_updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (outbox_id)
);

-- Hot path: claim due events ordered by insertion. Partial index keeps it small.
CREATE INDEX IF NOT EXISTS idx_notification_outbox_due
    ON notification_outbox (outbox_status, outbox_next_retry_at, outbox_id)
    WHERE outbox_status IN ('pending', 'processing', 'failed');

DROP TRIGGER IF EXISTS trg_notification_outbox_touch ON notification_outbox;
CREATE TRIGGER trg_notification_outbox_touch
    BEFORE UPDATE ON notification_outbox
    FOR EACH ROW EXECUTE FUNCTION fn_touch_updated_at('outbox_updated_at');
