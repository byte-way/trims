CREATE DATABASE IF NOT EXISTS trims;

CREATE TABLE IF NOT EXISTS trims.analytics_events_raw
(
    event_id UUID DEFAULT generateUUIDv4(),
    short_code LowCardinality(String),
    occurred_at DateTime64(3, 'UTC'),
    session_id String,
    ip_hash FixedString(64),
    country LowCardinality(String),
    city String,
    device LowCardinality(String),
    browser LowCardinality(String),
    os LowCardinality(String),
    referer String,
    is_bot UInt8,
    dark_social UInt8,
    click_score Float32,
    ingested_at DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = MergeTree
PARTITION BY toYYYYMM(occurred_at)
ORDER BY (short_code, occurred_at, session_id)
TTL toDateTime(occurred_at) + INTERVAL 400 DAY DELETE
SETTINGS index_granularity = 8192;

CREATE TABLE IF NOT EXISTS trims.analytics_rollups_daily
(
    day Date,
    short_code LowCardinality(String),
    total_clicks AggregateFunction(count),
    unique_sessions AggregateFunction(uniqCombined64, String),
    bot_clicks AggregateFunction(sum, UInt8),
    dark_social_clicks AggregateFunction(sum, UInt8)
)
ENGINE = AggregatingMergeTree
PARTITION BY toYYYYMM(day)
ORDER BY (short_code, day)
TTL day + INTERVAL 3 YEAR DELETE;

CREATE MATERIALIZED VIEW IF NOT EXISTS trims.analytics_rollups_daily_mv
TO trims.analytics_rollups_daily
AS
SELECT
    toDate(occurred_at) AS day,
    short_code,
    countState() AS total_clicks,
    uniqCombined64State(session_id) AS unique_sessions,
    sumState(is_bot) AS bot_clicks,
    sumState(dark_social) AS dark_social_clicks
FROM trims.analytics_events_raw
GROUP BY day, short_code;

CREATE TABLE IF NOT EXISTS trims.click_events
(
    id UUID DEFAULT generateUUIDv4(),
    short_code String,
    workspace_id String,
    user_id String,
    ip_hash String,
    country LowCardinality(String),
    city String,
    region String,
    device LowCardinality(String),
    browser LowCardinality(String),
    os LowCardinality(String),
    referer String,
    is_bot UInt8,
    is_unique UInt8,
    created_at DateTime64(3, 'UTC')
)
ENGINE = MergeTree()
PARTITION BY toYYYYMM(created_at)
ORDER BY (workspace_id, short_code, created_at)
TTL created_at + INTERVAL 2 YEAR;

CREATE MATERIALIZED VIEW IF NOT EXISTS trims.click_events_daily_mv
ENGINE = SummingMergeTree()
PARTITION BY toYYYYMM(date)
ORDER BY (workspace_id, short_code, date)
AS SELECT
    workspace_id,
    short_code,
    toDate(created_at) AS date,
    countIf(is_bot = 0) AS clicks,
    uniqIf(ip_hash, is_bot = 0) AS unique_clicks,
    countIf(is_bot = 1) AS bot_clicks
FROM trims.click_events
GROUP BY workspace_id, short_code, date;
