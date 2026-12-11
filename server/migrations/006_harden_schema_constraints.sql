UPDATE analytics_events
SET created_at = NOW()
WHERE created_at IS NULL;

ALTER TABLE analytics_events
    ALTER COLUMN created_at SET DEFAULT NOW();

ALTER TABLE analytics_events
    ALTER COLUMN created_at SET NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_country ON analytics_events(country);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_referer ON analytics_events(referer);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_shortcode_bot_created ON analytics_events(short_code, is_bot, created_at DESC);

DO $$
DECLARE
    rows_deleted INT;
BEGIN
    CREATE TEMP TABLE IF NOT EXISTS tmp_ml_features_latest (
        short_code TEXT PRIMARY KEY,
        keep_computed_at TIMESTAMPTZ NOT NULL
    ) ON COMMIT DROP;

    TRUNCATE TABLE tmp_ml_features_latest;
    INSERT INTO tmp_ml_features_latest (short_code, keep_computed_at)
    SELECT short_code, MAX(computed_at) AS keep_computed_at
    FROM ml_features
    GROUP BY short_code;

    LOOP
        WITH stale AS (
            SELECT m.ctid
            FROM ml_features m
            JOIN tmp_ml_features_latest latest ON latest.short_code = m.short_code
            WHERE m.computed_at < latest.keep_computed_at
            LIMIT 2000
        )
        DELETE FROM ml_features m
        USING stale
        WHERE m.ctid = stale.ctid;

        GET DIAGNOSTICS rows_deleted = ROW_COUNT;
        EXIT WHEN rows_deleted = 0;
    END LOOP;
END $$;

ALTER TABLE ml_features
    DROP CONSTRAINT IF EXISTS ml_features_pkey;

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_ml_features_unique_code ON ml_features(short_code);

ALTER TABLE ml_features
    ADD CONSTRAINT ml_features_pkey PRIMARY KEY USING INDEX idx_ml_features_unique_code;

ALTER TABLE ml_features
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ DEFAULT NOW();

UPDATE ml_features
SET updated_at = COALESCE(updated_at, computed_at, NOW())
WHERE updated_at IS NULL;

ALTER TABLE ml_features
    ALTER COLUMN updated_at SET NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'ml_features_geographic_diversity_check'
    ) THEN
        ALTER TABLE ml_features
            ADD CONSTRAINT ml_features_geographic_diversity_check
            CHECK (geographic_diversity IN ('local', 'regional', 'global'));
    END IF;
END $$;

UPDATE click_alerts
SET triggered_at = COALESCE(triggered_at, created_at, NOW())
WHERE triggered_at IS NULL;

ALTER TABLE click_alerts
    ALTER COLUMN triggered_at SET DEFAULT NOW();

ALTER TABLE click_alerts
    ALTER COLUMN triggered_at SET NOT NULL;

ALTER TABLE click_alerts
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ DEFAULT NOW();

UPDATE click_alerts
SET updated_at = COALESCE(updated_at, triggered_at, created_at, NOW())
WHERE updated_at IS NULL;

ALTER TABLE click_alerts
    ALTER COLUMN updated_at SET NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'click_alerts_severity_check'
    ) THEN
        ALTER TABLE click_alerts
            ADD CONSTRAINT click_alerts_severity_check
            CHECK (severity IN ('info', 'warning', 'critical'));
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'click_alerts_alert_type_check'
    ) THEN
        ALTER TABLE click_alerts
            ADD CONSTRAINT click_alerts_alert_type_check
            CHECK (alert_type IN ('spike', 'decay', 'bot_surge', 'milestone'));
    END IF;
END $$;

ALTER TABLE visitor_cohorts
    ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ DEFAULT NOW();

ALTER TABLE visitor_cohorts
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ DEFAULT NOW();

UPDATE visitor_cohorts
SET created_at = COALESCE(created_at, NOW()),
    updated_at = COALESCE(updated_at, NOW())
WHERE created_at IS NULL
   OR updated_at IS NULL;

ALTER TABLE visitor_cohorts
    ALTER COLUMN created_at SET NOT NULL;

ALTER TABLE visitor_cohorts
    ALTER COLUMN updated_at SET NOT NULL;

ALTER TABLE webhook_configs
    ALTER COLUMN updated_at SET DEFAULT NOW();

UPDATE webhook_configs
SET updated_at = COALESCE(updated_at, created_at, NOW())
WHERE updated_at IS NULL;

ALTER TABLE webhook_configs
    ALTER COLUMN updated_at SET NOT NULL;

ALTER TABLE conversion_events
    ADD COLUMN IF NOT EXISTS user_id TEXT;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_conversion_events_user_occurred
    ON conversion_events(user_id, occurred_at DESC)
    WHERE user_id IS NOT NULL;

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS password_attempts INT NOT NULL DEFAULT 0;

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS password_locked_until TIMESTAMPTZ;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'links_short_code_length_check'
    ) THEN
        ALTER TABLE links
            ADD CONSTRAINT links_short_code_length_check
            CHECK (char_length(short_code) BETWEEN 3 AND 50);
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'links_short_code_format_check'
    ) THEN
        ALTER TABLE links
            ADD CONSTRAINT links_short_code_format_check
            CHECK (short_code ~ '^[A-Za-z0-9_-]+$');
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'links_title_length_check'
    ) THEN
        ALTER TABLE links
            ADD CONSTRAINT links_title_length_check
            CHECK (title IS NULL OR char_length(title) <= 200);
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'links_password_hash_nonempty_check'
    ) THEN
        ALTER TABLE links
            ADD CONSTRAINT links_password_hash_nonempty_check
            CHECK (password_hash IS NULL OR btrim(password_hash) <> '');
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'links_password_attempts_nonnegative_check'
    ) THEN
        ALTER TABLE links
            ADD CONSTRAINT links_password_attempts_nonnegative_check
            CHECK (password_attempts >= 0);
    END IF;
END $$;
