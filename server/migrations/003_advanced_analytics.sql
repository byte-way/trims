-- migrations/003_advanced_analytics.sql
-- Advanced analytics: enriched click columns, ML feature store, alerts, cohorts, webhooks, conversions

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1A. Enrich existing analytics_events table
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS is_bot            BOOLEAN DEFAULT false;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS is_unique         BOOLEAN DEFAULT false;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS click_score       FLOAT   DEFAULT 1.0;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS dark_social       BOOLEAN DEFAULT false;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS session_id        TEXT;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS asn               TEXT;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS is_return_visitor BOOLEAN DEFAULT false;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS days_since_first_click INT DEFAULT 0;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS conversion_event  TEXT;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS conversion_value  FLOAT   DEFAULT 0;

-- Pre-computed temporal columns (populated by application on insert)
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS hour_of_day INT DEFAULT 0;
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS day_of_week INT DEFAULT 0;

-- Performance indexes
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_shortcode_created  ON analytics_events(short_code, created_at DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_bot                ON analytics_events(short_code, is_bot);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_session            ON analytics_events(session_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_hour               ON analytics_events(short_code, hour_of_day);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_dow                ON analytics_events(short_code, day_of_week);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_dark_social        ON analytics_events(short_code) WHERE dark_social = true;
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_unique             ON analytics_events(short_code) WHERE is_unique = true;


-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1B. ML feature store
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

CREATE TABLE IF NOT EXISTS ml_features (
    short_code            TEXT        NOT NULL,
    computed_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- Time series
    daily_clicks          INT[]       NOT NULL DEFAULT '{}',
    hourly_dist           FLOAT[]     NOT NULL DEFAULT '{}',

    -- Trend model (linear regression)
    trend_slope           FLOAT       NOT NULL DEFAULT 0,
    trend_r2              FLOAT       NOT NULL DEFAULT 0,
    trend_direction       TEXT        NOT NULL DEFAULT 'stable',
    growth_rate_pct       FLOAT       NOT NULL DEFAULT 0,
    trend_p_value         FLOAT       NOT NULL DEFAULT 1,

    -- Anomaly detection (EWMA Z-score)
    anomaly_score         FLOAT       NOT NULL DEFAULT 0,
    anomaly_dates         TEXT[]      NOT NULL DEFAULT '{}',
    anomaly_count         INT         NOT NULL DEFAULT 0,
    anomaly_rate          FLOAT       NOT NULL DEFAULT 0,

    -- Forecasting (Holt-Winters)
    forecast_7d           INT[]       NOT NULL DEFAULT '{}',
    forecast_upper        INT[]       NOT NULL DEFAULT '{}',
    forecast_lower        INT[]       NOT NULL DEFAULT '{}',
    forecast_confidence   FLOAT       NOT NULL DEFAULT 0,

    -- Visitor segmentation (k-means)
    segment_power_user_count  INT     NOT NULL DEFAULT 0,
    segment_casual_count      INT     NOT NULL DEFAULT 0,
    segment_bot_risk_count    INT     NOT NULL DEFAULT 0,
    segment_power_user_pct    FLOAT   NOT NULL DEFAULT 0,
    segment_casual_pct        FLOAT   NOT NULL DEFAULT 0,
    segment_bot_risk_pct      FLOAT   NOT NULL DEFAULT 0,

    -- Pattern recognition
    peak_hour             INT         NOT NULL DEFAULT 0,
    best_day_of_week      INT         NOT NULL DEFAULT 0,
    worst_day_of_week     INT         NOT NULL DEFAULT 0,
    weekend_boost_pct     FLOAT       NOT NULL DEFAULT 0,

    -- Link health
    link_half_life_days   FLOAT       NOT NULL DEFAULT 0,
    decay_rate            FLOAT       NOT NULL DEFAULT 0,

    -- Audience intelligence
    return_visitor_rate   FLOAT       NOT NULL DEFAULT 0,
    dark_social_pct       FLOAT       NOT NULL DEFAULT 0,
    bot_pct               FLOAT       NOT NULL DEFAULT 0,
    human_click_pct       FLOAT       NOT NULL DEFAULT 0,
    geographic_reach      INT         NOT NULL DEFAULT 0,
    geographic_diversity  TEXT        NOT NULL DEFAULT 'local',

    PRIMARY KEY (short_code, computed_at)
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ml_features_latest ON ml_features(short_code, computed_at DESC);


-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1C. Click alerts
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

CREATE TABLE IF NOT EXISTS click_alerts (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code    TEXT        NOT NULL,
    user_id       TEXT        NOT NULL,
    alert_type    TEXT        NOT NULL,
    threshold     FLOAT       NOT NULL,
    triggered_at  TIMESTAMPTZ,
    value         FLOAT,
    resolved      BOOLEAN     DEFAULT false,
    created_at    TIMESTAMPTZ DEFAULT NOW()
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_click_alerts_user   ON click_alerts(user_id, resolved);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_click_alerts_code   ON click_alerts(short_code, created_at DESC);


-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1D. Conversion events
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

CREATE TABLE IF NOT EXISTS conversion_events (
    id                       UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code               TEXT        NOT NULL,
    session_id               TEXT        NOT NULL,
    event_name               TEXT        NOT NULL,
    event_value              FLOAT       DEFAULT 0,
    occurred_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    time_to_convert_seconds  INT
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_conversion_events_code ON conversion_events(short_code, occurred_at DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_conversion_events_session ON conversion_events(session_id);


-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1E. Visitor cohorts (weekly retention)
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

CREATE TABLE IF NOT EXISTS visitor_cohorts (
    short_code        TEXT NOT NULL,
    cohort_date       DATE NOT NULL,
    week_offset       INT  NOT NULL,
    retained_visitors INT  NOT NULL DEFAULT 0,
    total_in_cohort   INT  NOT NULL DEFAULT 0,
    PRIMARY KEY (short_code, cohort_date, week_offset)
);


-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- 1F. Webhook config + delivery log
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━

CREATE TABLE IF NOT EXISTS webhook_configs (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       TEXT        NOT NULL UNIQUE,
    endpoint_url  TEXT        NOT NULL,
    secret        TEXT        NOT NULL,
    events        TEXT[]      NOT NULL,
    active        BOOLEAN     DEFAULT true,
    created_at    TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code    TEXT        NOT NULL,
    user_id       TEXT        NOT NULL,
    endpoint_url  TEXT        NOT NULL,
    payload       JSONB       NOT NULL,
    status_code   INT,
    delivered_at  TIMESTAMPTZ,
    failed        BOOLEAN     DEFAULT false,
    retry_count   INT         DEFAULT 0
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_webhook_deliveries_user ON webhook_deliveries(user_id, delivered_at DESC);
