-- 063_ad_click_ids.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Capture the ad platform's own click identifiers on each click.
--
-- WHY THIS IS REQUIRED, not an optimisation. When someone clicks a paid ad the
-- platform appends its own id to the landing URL -- gclid (Google), ttclid (TikTok),
-- fbclid (Meta), li_fat_id (LinkedIn), msclkid (Microsoft). Google Ads offline
-- conversion upload accepts ONLY gclid/wbraid/gbraid to identify a click; there is
-- no hashed-email fallback. So without this column a Google Ads connector cannot
-- function regardless of how much OAuth is built around it. For Meta, TikTok and
-- LinkedIn the id is not mandatory but is a materially stronger match signal than a
-- hashed email alone.
--
-- Capture is the irreversible half. The id exists only on the inbound redirect
-- request and is gone as soon as the visitor navigates again, so this ships ahead of
-- the connectors that consume it: by the time Google approval lands, historical
-- clicks already carry their gclid instead of starting from zero.
--
-- WHY ONE JSONB COLUMN INSTEAD OF SEVEN TEXT COLUMNS. analytics_events is the
-- largest table in the database and every column is paid for on the click hot path
-- (the CopyFrom batch carries one more value per row per column). Seven separate
-- columns would be NULL for essentially all traffic -- organic clicks carry no ad
-- ids at all -- so one nullable JSONB keeps the common case at a single NULL and
-- lets a new platform's id be captured later without another ALTER on this table.
--
-- Read via ad_click_ids->>'gclid'. The partial index supports the only query the
-- delivery layer runs in bulk ("did this click come from an ad at all"), and is
-- partial so it indexes only the small paid-traffic subset rather than every row.
--
-- ADDITIVE ONLY. One nullable column, no rewrite of existing rows.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS ad_click_ids JSONB;

-- Only paid clicks have a value, so a partial index stays small even on a table
-- with hundreds of millions of rows.
CREATE INDEX IF NOT EXISTS idx_analytics_events_ad_click_ids
    ON analytics_events(created_at DESC)
    WHERE ad_click_ids IS NOT NULL;

COMMIT;
