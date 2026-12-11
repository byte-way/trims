DROP INDEX IF EXISTS idx_ae_unique;

ALTER TABLE analytics_events
    DROP COLUMN IF EXISTS is_unique,
    DROP COLUMN IF EXISTS days_since_first_click,
    DROP COLUMN IF EXISTS conversion_event,
    DROP COLUMN IF EXISTS conversion_value,
    DROP COLUMN IF EXISTS asn;

DROP INDEX IF EXISTS idx_click_alerts_user;

ALTER TABLE click_alerts
    DROP COLUMN IF EXISTS resolved;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_click_alerts_user_created
    ON click_alerts(user_id, created_at DESC);

DROP INDEX IF EXISTS idx_ml_features_latest;
