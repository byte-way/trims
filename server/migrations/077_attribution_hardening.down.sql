-- 077_attribution_hardening.down.sql
-- Reverses 077. attribution_touches.currency predates 077 (065) and is kept.
BEGIN;

DROP INDEX IF EXISTS idx_lead_events_ws_created_id;
DROP INDEX IF EXISTS idx_sale_events_ws_created_id;

ALTER TABLE anomalies DROP COLUMN IF EXISTS currency;
DROP TABLE IF EXISTS anomaly_scan_state;
DROP TABLE IF EXISTS attribution_settings;

DROP INDEX IF EXISTS idx_attr_touches_ws_type_time;
ALTER TABLE attribution_touches
    DROP COLUMN IF EXISTS path_hash,
    DROP COLUMN IF EXISTS is_unattributed,
    DROP COLUMN IF EXISTS referrer_host,
    DROP COLUMN IF EXISTS device,
    DROP COLUMN IF EXISTS country,
    DROP COLUMN IF EXISTS utm_campaign;

ALTER TABLE attribution_build_state DROP COLUMN IF EXISTS cursor_id;

COMMIT;
