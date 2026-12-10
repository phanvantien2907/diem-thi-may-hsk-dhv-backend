-- Migration 000024: Progressive 3-tier account login lockout (5m -> 15m -> admin unlock required)

ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS account_lock_strike_count INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS account_requires_admin_unlock BOOLEAN NOT NULL DEFAULT FALSE;
