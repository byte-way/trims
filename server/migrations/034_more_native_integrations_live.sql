-- ─────────────────────────────────────────────────────────────────────────────
-- 034_more_native_integrations_live.sql
--
-- Flip the marketplace flags on integrations TRIMS now ships native code for:
--   * shopify   — store connect + webhook receiver + order pixel
--   * hubspot   — OAuth + webhook receiver + lead/deal/sale recording
--   * appsflyer — postback receiver with IP allowlist
--   * singular  — postback receiver (independent of AppsFlyer)
--   * bitly     — OAuth + import job + groups picker
-- ─────────────────────────────────────────────────────────────────────────────

UPDATE integrations
   SET coming_soon = FALSE,
       updated_at  = NOW()
 WHERE workspace_id IS NULL
   AND slug IN ('shopify', 'hubspot', 'appsflyer', 'singular', 'bitly');
