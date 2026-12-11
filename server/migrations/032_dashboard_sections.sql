-- Add a `sections` JSONB column to dashboards so creators can choose exactly
-- which analytics blocks are visible on the shared dashboard.
-- Also ensure link_id scoping works (already exists, just documenting intent).

ALTER TABLE IF EXISTS dashboards
  ADD COLUMN IF NOT EXISTS sections JSONB NOT NULL DEFAULT '{
    "overview": true,
    "traffic": true,
    "geo": true,
    "devices": true,
    "referrers": true,
    "hourly": true,
    "top_links": true
  }'::jsonb;

ALTER TABLE IF EXISTS dashboards
  ADD COLUMN IF NOT EXISTS name TEXT;
