-- 065_multitouch_attribution.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Phase 5: multi-touch attribution, revenue cohorts, and anomaly detection.
--
-- WHAT THIS ADDS THAT PHASES 1-4 COULD NOT ANSWER. Everything so far attributes a
-- conversion to ONE link: the click stored on the conversion row. That answers "which
-- link closed the sale" and nothing else. It cannot answer the question marketers
-- actually argue about -- "which channel deserves the credit" -- because the earlier
-- touches that created the demand are invisible to it.
--
-- A touch LEDGER is what makes that answerable. One row per (conversion, touch), with
-- the touch's position in the path recorded, so any attribution model is arithmetic
-- over the same stored facts rather than a different pipeline per model. Switching
-- from last-touch to time-decay must not change what was collected, only how it is
-- weighted -- otherwise the numbers are not comparable and the comparison is the whole
-- point.
--
-- WHY MATERIALISE IT rather than deriving on read. The derivation walks
-- analytics_events (the largest table) through visitors for every conversion in the
-- window. Doing that per dashboard request is a table scan per page load. The ledger
-- is written once by a background worker and read cheaply many times.
--
-- ⚠ THE WORKER MUST NEVER GATE INGESTION. This ledger is derived data. If the builder
-- stops, conversions still record, revenue still reports, ad delivery still fires --
-- only the multi-touch view goes stale. That constraint is why the ledger is a
-- separate table with its own cursor instead of columns on sale_events.
--
-- ADDITIVE ONLY. New tables; nothing existing is altered.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── 1. The touch ledger ─────────────────────────────────────────────────────
--
-- One row per touch that contributed to one conversion. A conversion with four clicks
-- in its path produces four rows, all sharing conversion_id and amount_minor.
CREATE TABLE IF NOT EXISTS attribution_touches (
    id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,

    -- The conversion this touch contributed to. Not a foreign key, because it points
    -- at one of two tables (sale_events or lead_events) depending on conversion_type;
    -- a real FK would need two nullable columns and a CHECK, for no benefit -- the
    -- builder is the only writer and it deletes a conversion's rows before rewriting.
    conversion_id   UUID        NOT NULL,
    conversion_type TEXT        NOT NULL CHECK (conversion_type IN ('sale','lead')),
    conversion_at   TIMESTAMPTZ NOT NULL,
    customer_id     UUID        REFERENCES customers(id) ON DELETE CASCADE,

    -- Revenue of the conversion, in minor units, DENORMALISED onto every touch.
    -- Deliberate: credit is revenue x weight, and every model's aggregate is then a
    -- single scan of this table with no join back to sale_events. Safe to denormalise
    -- because the builder rewrites a conversion's whole path atomically, so the value
    -- cannot drift between rows of the same path. 0 for leads.
    amount_minor    BIGINT      NOT NULL DEFAULT 0,
    currency        TEXT        NOT NULL DEFAULT 'usd',

    -- The touch itself.
    click_id        UUID,
    link_id         UUID,
    campaign_id     UUID,
    -- Marketing source/medium, resolved at build time from the link's UTMs and the
    -- click's referrer. Stored rather than joined because a link's UTMs can be edited
    -- later, and rewriting history when someone renames a UTM would silently change
    -- past reports.
    source          TEXT        NOT NULL DEFAULT 'direct',
    medium          TEXT        NOT NULL DEFAULT '',
    -- 'link' or 'qr', carried from the click.
    channel         TEXT        NOT NULL DEFAULT 'link',
    occurred_at     TIMESTAMPTZ NOT NULL,

    -- ── Position in the path ────────────────────────────────────────────────
    --
    -- touch_index is 0-based and chronological; total_touches is the path length.
    -- Both stored so every model's weight is computable without a window function
    -- over the whole table -- which matters because these queries filter by date and
    -- would otherwise have to materialise every path in the range to know its length.
    touch_index     INT         NOT NULL,
    total_touches   INT         NOT NULL,

    -- is_direct marks a touch with no identifiable marketing source. Needed because
    -- the DEFAULT model is last-NON-direct: a customer who converts after typing the
    -- URL should credit whatever brought them the first time, not "direct".
    is_direct       BOOLEAN     NOT NULL DEFAULT FALSE,
    -- Precomputed by the builder rather than derived in every query: "the last touch
    -- that was not direct" is a per-path decision, and expressing it in SQL for each
    -- report is where an off-by-one silently reassigns revenue.
    is_last_non_direct BOOLEAN  NOT NULL DEFAULT FALSE,

    -- Days between this touch and the conversion, for time-decay weighting. Stored as
    -- a number so the decay is arithmetic instead of an interval cast per row.
    days_before     NUMERIC(10,4) NOT NULL DEFAULT 0,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- One row per touch per conversion. Makes the builder idempotent: rebuilding a
    -- path cannot duplicate its touches.
    UNIQUE (conversion_type, conversion_id, touch_index)
);

-- The reporting access pattern: everything for a workspace in a date window.
CREATE INDEX IF NOT EXISTS idx_attr_touches_ws_time
    ON attribution_touches(workspace_id, conversion_at DESC);
-- Per-link and per-campaign rollups.
CREATE INDEX IF NOT EXISTS idx_attr_touches_link
    ON attribution_touches(link_id, conversion_at DESC) WHERE link_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_attr_touches_campaign
    ON attribution_touches(campaign_id, conversion_at DESC) WHERE campaign_id IS NOT NULL;
-- Rebuilding one conversion's path.
CREATE INDEX IF NOT EXISTS idx_attr_touches_conversion
    ON attribution_touches(conversion_type, conversion_id);

-- ─── 2. Builder cursor ───────────────────────────────────────────────────────
--
-- The builder processes conversions incrementally and must survive restarts without
-- either reprocessing everything or skipping a gap. One row per workspace per
-- conversion type, holding the high-water mark.
--
-- Keyed on the conversion's own timestamp rather than an auto-increment, because
-- webhooks arrive late and out of order: a sale that happened yesterday can be
-- recorded today. The builder therefore re-examines a small overlap window behind the
-- cursor, which the UNIQUE constraint above makes free.
CREATE TABLE IF NOT EXISTS attribution_build_state (
    workspace_id    UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    conversion_type TEXT        NOT NULL CHECK (conversion_type IN ('sale','lead')),
    -- Highest conversion timestamp already processed.
    cursor_at       TIMESTAMPTZ NOT NULL DEFAULT '1970-01-01',
    last_run_at     TIMESTAMPTZ,
    last_error      TEXT,
    processed_total BIGINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (workspace_id, conversion_type)
);

-- ─── 3. Anomalies ────────────────────────────────────────────────────────────
--
-- Detected unusual movements in a workspace's own metrics.
--
-- WHY STORE THEM rather than computing on read: an anomaly is a statement about a
-- moment ("clicks collapsed on the 14th"), and it has to stay stable once shown. If it
-- were recomputed from a rolling baseline on every page load, yesterday's alert would
-- quietly change or vanish as the baseline moved -- which trains people to ignore
-- alerts. Storing them also gives acknowledgement somewhere to live.
CREATE TABLE IF NOT EXISTS anomalies (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    -- 'clicks' | 'conversions' | 'revenue'
    metric       TEXT        NOT NULL,
    -- The day the anomaly was observed for.
    observed_on  DATE        NOT NULL,
    -- 'spike' or 'drop'.
    direction    TEXT        NOT NULL CHECK (direction IN ('spike','drop')),
    -- What happened vs what was expected, so the UI never has to recompute either.
    actual       NUMERIC(20,4) NOT NULL,
    expected     NUMERIC(20,4) NOT NULL,
    -- Robust z-score (median/MAD based). Kept so severity can be re-thresholded later
    -- without re-detecting.
    score        NUMERIC(10,4) NOT NULL,
    severity     TEXT        NOT NULL CHECK (severity IN ('info','warning','critical')),
    -- Plain-language explanation, composed at detection time.
    summary      TEXT        NOT NULL,
    acknowledged_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- One anomaly per workspace/metric/day, so a re-run updates rather than spamming.
    UNIQUE (workspace_id, metric, observed_on)
);

CREATE INDEX IF NOT EXISTS idx_anomalies_ws_time
    ON anomalies(workspace_id, observed_on DESC);
-- The dashboard's default view: unacknowledged, newest first.
CREATE INDEX IF NOT EXISTS idx_anomalies_open
    ON anomalies(workspace_id, created_at DESC) WHERE acknowledged_at IS NULL;

COMMIT;
