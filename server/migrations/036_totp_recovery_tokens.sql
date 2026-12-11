-- Migration 036: One-time tokens for the "lost 2FA device" recovery flow.
-- The user requests a link by email, and clicking it disables TOTP on the
-- account (single-use, 30-minute expiry). Trust anchor is email possession —
-- identical to password reset.
CREATE TABLE IF NOT EXISTS totp_recovery_tokens (
    id         UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT        UNIQUE NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_totp_recovery_tokens_user
    ON totp_recovery_tokens(user_id, created_at DESC);
