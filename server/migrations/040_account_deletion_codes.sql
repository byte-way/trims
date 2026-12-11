-- 040_account_deletion_codes.sql
--
-- Account deletion now requires a short one-time code emailed to the account
-- owner (proof of email possession), replacing the "type your password"
-- confirmation. This table stores the hashed, single-use, short-lived codes.

CREATE TABLE IF NOT EXISTS account_deletion_codes (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash  TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used       BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_account_deletion_codes_user ON account_deletion_codes(user_id);
