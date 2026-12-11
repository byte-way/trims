-- 064_ad_oauth_and_health.down.sql
-- Reverses 064.
--
-- ⚠ DESTRUCTIVE: drops OAuth refresh tokens for Google/LinkedIn destinations. Any
-- connected account must be reconnected through the OAuth flow afterwards -- the
-- refresh token cannot be recovered, only re-issued by the provider.
--
-- Not destructive for Meta/TikTok: their credential lives in access_token (added in
-- 060) and is untouched here.

DROP INDEX IF EXISTS idx_ad_destinations_token_expiry;

ALTER TABLE ad_destinations
    DROP COLUMN IF EXISTS last_test_error,
    DROP COLUMN IF EXISTS last_test_status,
    DROP COLUMN IF EXISTS last_test_at,
    DROP COLUMN IF EXISTS last_spend_error,
    DROP COLUMN IF EXISTS login_customer_id,
    DROP COLUMN IF EXISTS oauth_scopes,
    DROP COLUMN IF EXISTS token_expires_at,
    DROP COLUMN IF EXISTS refresh_token;
