-- 039_email_verification.sql
--
-- Email verification for new sign-ups. Registration previously created an
-- account and sent nothing — there was no way to prove the email belongs to
-- the person signing up. This adds a verified flag + a single-use token table.
--
-- Verification is "soft": unverified users can still sign in (so this doesn't
-- lock anyone out), but the flag lets the UI nudge them and lets us gate
-- sensitive actions later if desired.

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email_verified    BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS email_verified_at TIMESTAMPTZ;

-- Grandfather every account that predates this feature so existing users
-- (and Google accounts, whose email Google already verified) aren't nagged.
UPDATE users SET email_verified = true WHERE email_verified = false;

CREATE TABLE IF NOT EXISTS email_verification_tokens (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used       BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_email_verification_tokens_hash ON email_verification_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_email_verification_tokens_user ON email_verification_tokens(user_id);
