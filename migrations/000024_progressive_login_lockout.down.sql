-- Rollback Migration 000024: Progressive login lockout columns

ALTER TABLE accounts
    DROP COLUMN IF EXISTS account_requires_admin_unlock,
    DROP COLUMN IF EXISTS account_lock_strike_count;
