-- Scalable analytics rollups and exact unique-session materialization.
-- This removes read-path dependence on expensive COUNT(DISTINCT session_id).

CREATE TABLE IF NOT EXISTS analytics_rollups_daily (
    day_date DATE NOT NULL,
    short_code TEXT NOT NULL,
    total_clicks BIGINT NOT NULL DEFAULT 0 CHECK (total_clicks >= 0),
    human_clicks BIGINT NOT NULL DEFAULT 0 CHECK (human_clicks >= 0),
    bot_clicks BIGINT NOT NULL DEFAULT 0 CHECK (bot_clicks >= 0),
    dark_social_clicks BIGINT NOT NULL DEFAULT 0 CHECK (dark_social_clicks >= 0),
    return_visitor_clicks BIGINT NOT NULL DEFAULT 0 CHECK (return_visitor_clicks >= 0),
    conversion_count BIGINT NOT NULL DEFAULT 0 CHECK (conversion_count >= 0),
    conversion_value NUMERIC(20,6) NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (day_date, short_code)
);

CREATE TABLE IF NOT EXISTS analytics_unique_sessions_daily (
    day_date DATE NOT NULL,
    short_code TEXT NOT NULL,
    session_id TEXT NOT NULL,
    referer TEXT,
    country TEXT,
    city TEXT,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (day_date, short_code, session_id)
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_analytics_rollups_daily_short_code_day
    ON analytics_rollups_daily(short_code, day_date DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_analytics_unique_sessions_daily_short_code_day
    ON analytics_unique_sessions_daily(short_code, day_date DESC);

-- Optional partition-ready table for future zero-downtime migration.
-- New writes can be migrated from analytics_events to this table in a phased rollout.
CREATE TABLE IF NOT EXISTS analytics_events_partitioned (
    id UUID DEFAULT gen_random_uuid(),
    short_code TEXT NOT NULL,
    ip TEXT,
    user_agent TEXT,
    referer TEXT,
    country TEXT,
    city TEXT,
    browser TEXT,
    os TEXT,
    device TEXT,
    is_bot BOOLEAN NOT NULL DEFAULT FALSE,
    session_id TEXT,
    dark_social BOOLEAN NOT NULL DEFAULT FALSE,
    click_score DOUBLE PRECISION NOT NULL DEFAULT 0,
    is_return_visitor BOOLEAN NOT NULL DEFAULT FALSE,
    hour_of_day INT,
    day_of_week INT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
) PARTITION BY RANGE (created_at);

CREATE TABLE IF NOT EXISTS analytics_events_partitioned_default
    PARTITION OF analytics_events_partitioned DEFAULT;
