-- migrations/013_security_hardening.sql
-- Part 18 — Security hardening: Safe Browsing, bot detection, click spam,
-- VPN detection, 2FA recovery codes, enhanced sessions.

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. LINKS — malicious URL flag
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS is_malicious        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS malicious_reason     TEXT,
    ADD COLUMN IF NOT EXISTS malicious_checked_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_links_malicious
    ON links(is_malicious) WHERE is_malicious = TRUE;

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. ANALYTICS_EVENTS — VPN/proxy and bot detection fields
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS is_vpn         BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS is_proxy       BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS is_bot         BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS bot_reason     TEXT,
    ADD COLUMN IF NOT EXISTS ip_reputation  TEXT;

CREATE INDEX IF NOT EXISTS idx_analytics_events_vpn
    ON analytics_events(is_vpn) WHERE is_vpn = TRUE;

CREATE INDEX IF NOT EXISTS idx_analytics_events_bot
    ON analytics_events(is_bot) WHERE is_bot = TRUE;

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. TOTP_RECOVERY_CODES — 10 codes per user, stored as bcrypt hashes
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS totp_recovery_codes (
    id        UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id   UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    code_hash TEXT        NOT NULL,
    used_at   TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_totp_recovery_codes_user
    ON totp_recovery_codes(user_id) WHERE used_at IS NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 4. SESSIONS — enhanced fields for device tracking and alerts
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS device_name    TEXT,
    ADD COLUMN IF NOT EXISTS device_type    TEXT,
    ADD COLUMN IF NOT EXISTS browser        TEXT,
    ADD COLUMN IF NOT EXISTS os             TEXT,
    ADD COLUMN IF NOT EXISTS country        TEXT,
    ADD COLUMN IF NOT EXISTS city           TEXT,
    ADD COLUMN IF NOT EXISTS is_current     BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS alerted_at     TIMESTAMPTZ;

-- ─────────────────────────────────────────────────────────────────────────────
-- 5. SECURITY_ALERTS — admin notifications for malicious links etc.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS security_alerts (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID        REFERENCES users(id) ON DELETE CASCADE,
    alert_type    TEXT        NOT NULL CHECK (alert_type IN (
        'malicious_link', 'new_device_login', 'suspicious_activity',
        'bot_detected', 'click_spam', 'vpn_abuse', 'totp_disabled'
    )),
    severity      TEXT        NOT NULL DEFAULT 'medium' CHECK (severity IN ('low','medium','high','critical')),
    title         TEXT        NOT NULL,
    message       TEXT,
    metadata      JSONB,
    is_read       BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_security_alerts_user
    ON security_alerts(user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_security_alerts_unread
    ON security_alerts(user_id, is_read) WHERE is_read = FALSE;

-- ─────────────────────────────────────────────────────────────────────────────
-- 6. USERS — ensure 2FA columns exist (already added in 012 but guard)
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS totp_secret      TEXT,
    ADD COLUMN IF NOT EXISTS totp_enabled     BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS totp_verified_at TIMESTAMPTZ;

-- ─────────────────────────────────────────────────────────────────────────────
-- 7. ANALYZE updated tables
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE links;
ANALYZE sessions;
ANALYZE users;
