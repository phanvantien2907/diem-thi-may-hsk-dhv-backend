-- Migration 000026: PayOS webhook retry & recovery queue.
-- A webhook whose DB side-effect failed transiently must not be lost, because PayOS stops
-- retrying once it receives 200 OK. Failed webhooks are parked here and replayed with
-- exponential backoff by the webhook-retry worker.

CREATE TABLE IF NOT EXISTS payment_webhook_retries (
    retry_id              BIGINT GENERATED ALWAYS AS IDENTITY,
    retry_gateway         VARCHAR(20) NOT NULL DEFAULT 'payos',
    retry_order_code      BIGINT      NOT NULL,
    retry_payload         JSONB       NOT NULL,
    retry_status          VARCHAR(12) NOT NULL DEFAULT 'pending'
                              CHECK (retry_status IN ('pending', 'processing', 'completed', 'dead_letter')),
    retry_attempt_count   INT         NOT NULL DEFAULT 0,
    retry_max_attempts    INT         NOT NULL DEFAULT 5,
    retry_next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    retry_last_error      TEXT,
    retry_created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    retry_updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (retry_id)
);

-- One open retry row per gateway+order_code keeps repeated webhook deliveries idempotent.
CREATE UNIQUE INDEX IF NOT EXISTS uq_payment_webhook_retries_open
    ON payment_webhook_retries (retry_gateway, retry_order_code)
    WHERE retry_status IN ('pending', 'processing');

-- Hot path: due rows ordered by retry time.
CREATE INDEX IF NOT EXISTS idx_payment_webhook_retries_due
    ON payment_webhook_retries (retry_status, retry_next_attempt_at, retry_id)
    WHERE retry_status IN ('pending', 'processing');

DROP TRIGGER IF EXISTS trg_payment_webhook_retries_touch ON payment_webhook_retries;
CREATE TRIGGER trg_payment_webhook_retries_touch
    BEFORE UPDATE ON payment_webhook_retries
    FOR EACH ROW EXECUTE FUNCTION fn_touch_updated_at('retry_updated_at');
