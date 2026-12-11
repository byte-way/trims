-- migrations/001_init.sql
-- Initial schema for Trims URL Shortener on Heroku Postgres

CREATE TABLE IF NOT EXISTS users (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email       TEXT UNIQUE NOT NULL,
    google_id   TEXT UNIQUE NOT NULL,
    name        TEXT,
    avatar_url  TEXT,
    created_at  TIMESTAMPTZ DEFAULT NOW(),
    updated_at  TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS links (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    short_code    TEXT UNIQUE NOT NULL,
    original_url  TEXT NOT NULL,
    title         TEXT,
    click_count   BIGINT DEFAULT 0,
    expires_at    TIMESTAMPTZ,
    deleted_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ DEFAULT NOW(),
    updated_at    TIMESTAMPTZ DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS analytics_events (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code  TEXT NOT NULL,
    ip          TEXT,
    user_agent  TEXT,
    referer     TEXT,
    country     TEXT,
    city        TEXT,
    browser     TEXT,
    os          TEXT,
    device      TEXT,
    created_at  TIMESTAMPTZ DEFAULT NOW()
);

-- Indexes
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_links_short_code ON links(short_code);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_user_id ON links(user_id);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_created_at ON links(created_at DESC);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_analytics_events_short_code ON analytics_events(short_code);
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_analytics_events_created_at ON analytics_events(created_at DESC);
