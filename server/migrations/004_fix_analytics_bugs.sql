-- migrations/004_fix_analytics_bugs.sql
-- Fix schema mismatches and add missing columns/indexes found during audit.

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- BUG-05: click_alerts missing columns used by handler
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
ALTER TABLE click_alerts ADD COLUMN IF NOT EXISTS message  TEXT NOT NULL DEFAULT '';
ALTER TABLE click_alerts ADD COLUMN IF NOT EXISTS is_read  BOOLEAN DEFAULT false;
ALTER TABLE click_alerts ADD COLUMN IF NOT EXISTS severity TEXT DEFAULT 'info';
ALTER TABLE click_alerts ADD COLUMN IF NOT EXISTS message_backfilled BOOLEAN NOT NULL DEFAULT false;

-- Backfill message for existing alerts from alert_type + value
UPDATE click_alerts
SET message = CASE
    WHEN alert_type = 'spike'     THEN 'Traffic spike detected (score ' || ROUND(value::numeric, 1) || ')'
    WHEN alert_type = 'decay'     THEN 'Link traffic is declining'
    WHEN alert_type = 'bot_surge' THEN 'Bot traffic surge (' || ROUND(value::numeric, 0) || '% bots)'
    WHEN alert_type = 'milestone' THEN 'Reached ' || ROUND(threshold::numeric, 0) || ' clicks!'
    ELSE alert_type
END,
    message_backfilled = true
WHERE message_backfilled = false
  AND message = '';

-- Backfill severity
UPDATE click_alerts
SET severity = CASE
    WHEN alert_type = 'spike'     THEN 'warning'
    WHEN alert_type = 'decay'     THEN 'warning'
    WHEN alert_type = 'bot_surge' THEN 'critical'
    WHEN alert_type = 'milestone' THEN 'info'
    ELSE 'info'
END
WHERE severity = 'info' OR severity IS NULL;

-- Migrate resolved → is_read for existing rows
UPDATE click_alerts SET is_read = resolved WHERE is_read = false AND resolved = true;

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- FIX: webhook_configs missing updated_at column referenced by handler
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ DEFAULT NOW();

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- Phase 7: Add index on analytics_events.ip for unique visitor queries
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_ae_ip ON analytics_events(ip);

-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- BUG-04: Add unique constraint on ml_features(short_code) for ON CONFLICT
-- We keep the composite PK but also add a unique index on short_code
-- so we can do ON CONFLICT (short_code) DO UPDATE for the "latest" row pattern.
-- ━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
-- First, remove duplicate ml_features rows keeping only the latest per short_code
DELETE FROM ml_features a
USING ml_features b
WHERE a.short_code = b.short_code
  AND a.computed_at < b.computed_at;

-- Now add a unique index so ON CONFLICT works
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_ml_features_unique_code ON ml_features(short_code);
