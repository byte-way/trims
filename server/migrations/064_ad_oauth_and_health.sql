-- 064_ad_oauth_and_health.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Completes the ad-platform layer: OAuth credentials, per-platform identifiers,
-- test-event state, and the delivery-health fields the dashboard reports on.
--
-- WHY OAUTH COLUMNS ARE SEPARATE FROM access_token. Meta and TikTok issue a
-- long-lived token the business generates itself and pastes once, which is why they
-- work today with no app review. Google and LinkedIn issue only short-lived access
-- tokens obtained through an OAuth redirect, and the durable credential is the
-- REFRESH token. Those are genuinely different shapes:
--
--   access_token   : Meta/TikTok -> the permanent credential.
--                    Google/LinkedIn -> a cache, valid ~1h, refreshed from below.
--   refresh_token  : Google/LinkedIn -> the credential that actually matters.
--   token_expires_at : when access_token must be refreshed.
--
-- Overloading one column for both would mean the refresh logic could not tell a
-- permanent token from an expired cached one, and would either refresh tokens that
-- never expire or let a Google destination silently stop delivering after an hour.
--
-- Both encrypted at rest via cryptobox, same as access_token.
--
-- ADDITIVE ONLY. Nullable columns on ad_destinations plus one index.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

ALTER TABLE ad_destinations
    -- ── OAuth credentials (Google, LinkedIn) ────────────────────────────────
    -- The refresh token is the durable credential and is ENCRYPTED before write.
    -- Null for token-auth platforms, which have no refresh concept.
    ADD COLUMN IF NOT EXISTS refresh_token    TEXT,
    -- When the cached access_token stops working. Null means "does not expire"
    -- (Meta/TikTok) so the refresh path can be driven entirely off this column
    -- being non-null rather than off the platform name.
    ADD COLUMN IF NOT EXISTS token_expires_at TIMESTAMPTZ,
    -- Scopes actually granted. Stored because a token can come back with FEWER
    -- scopes than requested (the user unticks a box), and the only way to explain
    -- "spend sync is not working" is to show that ads_read was never granted.
    ADD COLUMN IF NOT EXISTS oauth_scopes     TEXT,

    -- ── Google Ads specifics ────────────────────────────────────────────────
    -- The manager (MCC) account a customer account is accessed through. Sent as the
    -- login-customer-id header. Separate from ad_account_id because they are
    -- different accounts and Google requires both when a manager is involved.
    ADD COLUMN IF NOT EXISTS login_customer_id TEXT,

    -- Why the last spend sync failed. Without this a stale ROI shows only an old
    -- "last synced" timestamp, and the user cannot tell a revoked token from a
    -- platform outage from a missing permission.
    ADD COLUMN IF NOT EXISTS last_spend_error TEXT,

    -- ── Test / verification state ───────────────────────────────────────────
    -- The result of the user's last "send a test event", so the UI can show whether
    -- this destination has ever been proven to work. This is what lets enabling be
    -- an informed action instead of a guess.
    ADD COLUMN IF NOT EXISTS last_test_at     TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_test_status TEXT,
    ADD COLUMN IF NOT EXISTS last_test_error  TEXT;

-- Destinations whose access token needs refreshing before the next delivery. Partial
-- so it only covers OAuth destinations rather than every row.
CREATE INDEX IF NOT EXISTS idx_ad_destinations_token_expiry
    ON ad_destinations(token_expires_at)
    WHERE token_expires_at IS NOT NULL AND deleted_at IS NULL;

COMMIT;
