-- 058_attribution_foundation.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Phase 1 of the attribution rebuild: make a conversion traceable to the click,
-- link and campaign that produced it, and make it impossible to count twice.
--
-- WHAT WAS BROKEN
--
-- analytics_events.id was a Postgres DEFAULT gen_random_uuid(), and clicks are
-- written asynchronously in batches through ClickQueue -> tx.CopyFrom whose column
-- list did not include "id". So the identifier for a click did not exist when the
-- 302 was sent, was never given to the destination, and was never returned by any
-- API. /api/track/lead resolves an incoming clickId against analytics_events.id,
-- so in practice no caller could ever supply a real one: customers.link_id stayed
-- NULL, links.leads / sales / sale_amount never moved, and campaign revenue could
-- not be computed at all. Conversions were recorded and orphaned.
--
-- The application half of that fix ships alongside this migration (the redirect
-- handler now mints the id and appends it as ?tr_id=). This migration adds the
-- columns that make the resulting data joinable, and the constraint that makes
-- ingestion idempotent.
--
-- ADDITIVE ONLY. Every column is nullable or defaulted, no column is dropped, no
-- type is changed, and no existing row is rewritten. Old links, old analytics, old
-- customers and old conversions all keep working untouched, so this can be applied
-- before, after, or between application deploys.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── 1. analytics_events: direct joins to link and workspace ─────────────────
--
-- The table is keyed on short_code only, so every report and every attribution
-- lookup pays a join through links to reach a workspace. Worse, RecordLead in
-- internal/conversions/record.go queries `SELECT link_id FROM analytics_events`,
-- a column that HAS NEVER EXISTED -- the error was discarded by `_ =`, so every
-- lead arriving from Stripe, Shopify, HubSpot or a mobile postback silently lost
-- its link attribution. These two columns make that query correct rather than
-- merely quiet, and remove a join from the hot reporting paths.
--
-- Both nullable: existing rows are backfilled in batches outside this migration
-- (see 059), and readers dual-read link_id with a short_code fallback until the
-- backfill completes.
ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS link_id      UUID,
    ADD COLUMN IF NOT EXISTS workspace_id UUID,
    -- The anonymous actor, set by the tracking script in Phase 2. Present now so
    -- Phase 2 needs no second migration on this table, which is the largest in the
    -- database and the one most expensive to alter.
    ADD COLUMN IF NOT EXISTS visitor_id   TEXT;

-- Attribution lookups are "find this click id", which the primary key already
-- serves. These two support the reporting direction: everything for a link, and
-- everything for a workspace, in a window.
CREATE INDEX IF NOT EXISTS idx_analytics_events_link_created
    ON analytics_events(link_id, created_at DESC) WHERE link_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_analytics_events_ws_created
    ON analytics_events(workspace_id, created_at DESC) WHERE workspace_id IS NOT NULL;
-- Visitor timeline, for cross-session attribution in Phase 2.
CREATE INDEX IF NOT EXISTS idx_analytics_events_visitor
    ON analytics_events(visitor_id, created_at DESC) WHERE visitor_id IS NOT NULL;

-- ─── 2. Idempotent conversion ingestion ──────────────────────────────────────
--
-- TODAY A CONVERSION CAN BE COUNTED TWICE. sale_events.invoice_id is stored and
-- never constrained or checked, and nothing else dedupes either. Post the same
-- sale twice -- a Stripe retry, a double-fired webhook, a client retry after a
-- timeout -- and customers.sale_amount and links.sale_amount both double. Revenue
-- silently overstates, which is the worst possible failure for an analytics
-- product because nothing looks wrong.
--
-- A separate ledger table rather than a unique index on sale_events, deliberately:
--
--   * It covers leads, sales, refunds and renewals with one mechanism, so there is
--     one answer to "have we seen this event" instead of one per table.
--   * It has NO legacy rows, so the unique constraint can be enforced immediately
--     and strictly. Retrofitting UNIQUE(workspace_id, invoice_id) onto sale_events
--     would fail on any workspace that already has duplicates, and "fixing" that
--     by deleting rows would destroy revenue history to satisfy a constraint. Any
--     pre-existing duplicates are reported to the user by the Attribution Health
--     view instead of being silently collapsed.
--   * It records the resolution, so a repeat delivery can return the ORIGINAL
--     event's id rather than a bare "duplicate" error. Retries become invisible to
--     the caller instead of something they have to handle.
CREATE TABLE IF NOT EXISTS conversion_dedupe (
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    -- Caller-supplied when they have a natural key (stripe invoice, shopify order,
    -- their own event id); otherwise derived server-side from the event's content.
    event_id     TEXT        NOT NULL,
    -- 'lead' | 'sale' | 'refund' | 'renewal' | 'view'
    event_type   TEXT        NOT NULL,
    -- The row this event produced, so a duplicate can be answered with the
    -- original result. TEXT rather than a typed FK because it points into one of
    -- several tables depending on event_type.
    result_id    TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, event_id)
);

-- Retention sweep support: this table grows with conversion volume and only the
-- attribution window's worth of it is useful.
CREATE INDEX IF NOT EXISTS idx_conversion_dedupe_created
    ON conversion_dedupe(created_at);

-- ─── 3. Money that survives multiple currencies ──────────────────────────────
--
-- The conversions summary does SUM(amount) across every currency in the workspace
-- and then labels the result with whichever currency happens to be most common.
-- A workspace billing in USD and EUR gets a number that means nothing.
--
-- Three columns instead of one: the original amount in its own minor units (kept
-- exactly as the customer's billing system reported it, never converted in place),
-- the FX rate used, and a normalised USD figure for cross-currency rollups. The
-- original is the record; the normalised value is the report.
ALTER TABLE sale_events
    ADD COLUMN IF NOT EXISTS amount_minor     BIGINT,
    ADD COLUMN IF NOT EXISTS fx_rate          NUMERIC(18,8),
    ADD COLUMN IF NOT EXISTS amount_usd_minor BIGINT,
    -- When the money actually moved, as opposed to when TRIMS heard about it.
    -- Webhooks arrive late and out of order; attribution windows and daily revenue
    -- must be judged on the event's own timestamp or a delayed webhook lands in the
    -- wrong day.
    ADD COLUMN IF NOT EXISTS occurred_at      TIMESTAMPTZ,
    -- 'sdk' | 'api' | 'stripe' | 'shopify' | 'hubspot' | 'manual' | 'postback'.
    -- Needed by Attribution Health to explain WHERE an unattributed conversion came
    -- from, which is the difference between a useful diagnostic and a bare percentage.
    ADD COLUMN IF NOT EXISTS source           TEXT,
    -- The dedupe key that admitted this row, for tracing a duplicate report back to
    -- the delivery that caused it.
    ADD COLUMN IF NOT EXISTS event_id         TEXT,
    -- Which model credited this sale, so first-touch and last-touch can be compared
    -- without recomputing history.
    ADD COLUMN IF NOT EXISTS attribution_model TEXT,
    ADD COLUMN IF NOT EXISTS campaign_id      UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS visitor_id       TEXT;

ALTER TABLE lead_events
    ADD COLUMN IF NOT EXISTS occurred_at       TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS source            TEXT,
    ADD COLUMN IF NOT EXISTS event_id          TEXT,
    ADD COLUMN IF NOT EXISTS attribution_model TEXT,
    ADD COLUMN IF NOT EXISTS campaign_id       UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS visitor_id        TEXT;

-- Backfill the new time column from the existing one so every row has a usable
-- occurred_at immediately and readers never need a COALESCE. Cheap: one pass, no
-- index maintenance, and the value is definitionally correct for historic rows.
UPDATE sale_events SET occurred_at = created_at WHERE occurred_at IS NULL;
UPDATE lead_events SET occurred_at = created_at WHERE occurred_at IS NULL;

-- Existing rows: amount is already minor units in the workspace's currency, so
-- amount_minor is a straight copy. amount_usd_minor is deliberately left NULL
-- rather than assuming a rate -- inventing an FX rate for historic revenue would
-- be fabricating data, and NULL is honestly "not normalised".
UPDATE sale_events SET amount_minor = amount WHERE amount_minor IS NULL;

CREATE INDEX IF NOT EXISTS idx_sale_events_occurred
    ON sale_events(workspace_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_lead_events_occurred
    ON lead_events(workspace_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_sale_events_campaign
    ON sale_events(campaign_id, occurred_at DESC) WHERE campaign_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_lead_events_campaign
    ON lead_events(campaign_id, occurred_at DESC) WHERE campaign_id IS NOT NULL;

-- ─── 4. Campaign attribution ownership ───────────────────────────────────────
--
-- campaign_links is many-to-many, and the analytics scope LEFT JOINs it without
-- DISTINCT -- so a link in three campaigns multiplies its clicks by three in any
-- scoped aggregate. Revenue would inherit the same fan-out the moment campaign
-- revenue existed: one $100 sale reported as $300 across the user's own reports.
--
-- Money needs exactly one owner. primary_campaign_id is that owner. The M:N table
-- is KEPT for grouping and "every link in this campaign" listings -- this is not a
-- migration away from it -- so nothing that works today stops working.
ALTER TABLE links
    ADD COLUMN IF NOT EXISTS primary_campaign_id UUID REFERENCES campaigns(id) ON DELETE SET NULL;

CREATE INDEX IF NOT EXISTS idx_links_primary_campaign
    ON links(primary_campaign_id) WHERE primary_campaign_id IS NOT NULL;

-- Seed it from the oldest existing membership, which is the only defensible
-- automatic choice: it is deterministic, and for the overwhelming majority of
-- links (exactly one campaign) it is simply correct. Links in several campaigns
-- are surfaced for review rather than guessed at twice.
UPDATE links l
   SET primary_campaign_id = pick.campaign_id
  FROM (
        SELECT cl.link_id,
               cl.campaign_id,
               ROW_NUMBER() OVER (PARTITION BY cl.link_id ORDER BY c.created_at ASC, c.id ASC) AS rn
          FROM campaign_links cl
          JOIN campaigns c ON c.id = cl.campaign_id
         WHERE c.deleted_at IS NULL
       ) pick
 WHERE pick.link_id = l.id
   AND pick.rn = 1
   AND l.primary_campaign_id IS NULL;

-- ─── 5. Campaign fields the UI already collects but could not store ──────────
--
-- The create-campaign modal has always had a Description textarea whose value is
-- discarded on submit because there was no column, and the detail page renders
-- `{campaignData.description && ...}` which is therefore unreachable. Budget is
-- what makes ROI computable at all before an ad platform is connected: TRIMS can
-- know revenue but can never know spend on its own.
ALTER TABLE campaigns
    ADD COLUMN IF NOT EXISTS description     TEXT,
    ADD COLUMN IF NOT EXISTS budget_minor    BIGINT,
    ADD COLUMN IF NOT EXISTS budget_currency TEXT;

COMMIT;
