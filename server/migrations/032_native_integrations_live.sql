-- ─────────────────────────────────────────────────────────────────────────────
-- 032_native_integrations_live.sql
--
-- Flip the marketplace flags on integrations TRIMS now ships native code for:
--   * slack    — OAuth install + slash command + Block-Kit notifications
--   * zapier   — REST hooks subscribe / unsubscribe
--   * make     — user-supplied webhook URL with native event delivery
--   * segment  — write-key install with Track API formatted payloads
--   * discord  — embed-shaped POSTs to incoming webhooks
--
-- Stripe was already live in migration 031.
-- ─────────────────────────────────────────────────────────────────────────────

UPDATE integrations
   SET coming_soon = FALSE,
       updated_at  = NOW()
 WHERE workspace_id IS NULL
   AND slug IN ('slack', 'zapier', 'make', 'segment', 'discord');
