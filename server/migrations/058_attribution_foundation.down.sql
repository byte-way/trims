-- 058_attribution_foundation.down.sql
-- Reverses 058.
--
-- ⚠⚠ HIGHLY DESTRUCTIVE AND ALMOST CERTAINLY THE WRONG TOOL. Roll back the binary
-- instead; every column here is additive and nullable, so leaving it in place costs
-- nothing and breaks nothing on the old code path.
--
-- What is lost:
--   analytics_events.link_id / workspace_id -- the batch backfill is discarded. It can be
--       re-derived from short_code, but only by re-running a backfill over the largest
--       table in the database.
--   conversion_dedupe                        -- THE IDEMPOTENCY LEDGER. Dropping it means
--       every previously seen event_id is forgotten, so a webhook that retries after this
--       point will be admitted a SECOND time and revenue will double. This is the exact
--       bug 058 was written to fix.
--   money columns on sale_events / lead_events -- amount_minor, occurred_at, source,
--       event_id and the campaign/visitor links. occurred_at in particular cannot be
--       recovered: created_at is when TRIMS heard about the sale, not when it happened,
--       so late-arriving webhooks permanently land in the wrong day.
--   links.primary_campaign_id                -- the single-owner campaign for revenue
--       attribution. campaign_links (M:N) survives, so ownership can be re-seeded from
--       the oldest membership as 058 originally did.
--   campaigns.budget_minor / budget_currency -- user-entered budgets. Manual re-entry only.
--
-- Because conversion_dedupe is dropped, treat a rollback of 058 as ACCEPTING A DUPLICATE
-- REVENUE RISK until it is re-applied. If you must roll back, prefer dropping only the
-- specific column implicated in the failure rather than running this whole file.

-- Dropped in dependency-free order; each guarded so a partial rollback can be re-run.
ALTER TABLE campaigns
    DROP COLUMN IF EXISTS budget_currency,
    DROP COLUMN IF EXISTS budget_minor,
    DROP COLUMN IF EXISTS description;

ALTER TABLE links
    DROP COLUMN IF EXISTS primary_campaign_id;

ALTER TABLE lead_events
    DROP COLUMN IF EXISTS attribution_model,
    DROP COLUMN IF EXISTS visitor_id,
    DROP COLUMN IF EXISTS campaign_id,
    DROP COLUMN IF EXISTS event_id,
    DROP COLUMN IF EXISTS source,
    DROP COLUMN IF EXISTS occurred_at;

ALTER TABLE sale_events
    DROP COLUMN IF EXISTS attribution_model,
    DROP COLUMN IF EXISTS visitor_id,
    DROP COLUMN IF EXISTS campaign_id,
    DROP COLUMN IF EXISTS event_id,
    DROP COLUMN IF EXISTS source,
    DROP COLUMN IF EXISTS occurred_at,
    DROP COLUMN IF EXISTS amount_usd_minor,
    DROP COLUMN IF EXISTS fx_rate,
    DROP COLUMN IF EXISTS amount_minor;

DROP TABLE IF EXISTS conversion_dedupe;

DROP INDEX IF EXISTS idx_analytics_events_visitor;
DROP INDEX IF EXISTS idx_analytics_events_ws_created;
DROP INDEX IF EXISTS idx_analytics_events_link_created;

ALTER TABLE analytics_events
    DROP COLUMN IF EXISTS visitor_id,
    DROP COLUMN IF EXISTS workspace_id,
    DROP COLUMN IF EXISTS link_id;
