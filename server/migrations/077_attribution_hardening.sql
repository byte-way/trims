-- 077_attribution_hardening.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Hardening for the multi-touch ledger (065) and the anomaly detector.
--
-- 1. attribution_build_state gets a keyset cursor. The builder now walks conversions
--    by INGEST time, (created_at, id), strictly forward. A late webhook has a recent
--    created_at, so it is picked up by the same forward pass -- no overlap window,
--    and no "500 conversions inside 48h stall the cursor forever" failure.
--    cursor_at keeps its name but now holds created_at; an existing value (an
--    occurred_at high-water mark) is always <= the matching created_at, so reusing it
--    can only cause some rows to be re-examined, never skipped.
-- 2. attribution_touches gets the columns the builder now fills: effective UTM
--    campaign, country, device, referrer host, the unattributed marker and a path
--    hash used to skip rewriting unchanged paths.
-- 3. attribution_settings: per-workspace lookback window, time-decay half-life and
--    reporting timezone.
-- 4. anomaly_scan_state: last scanned day + first-activity cache, so a worker that was
--    down backfills the missed days; anomalies.currency records the revenue currency.
--
-- ADDITIVE ONLY: new nullable/defaulted columns and new tables.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── 1. Builder keyset cursor ───────────────────────────────────────────────
ALTER TABLE attribution_build_state
    ADD COLUMN IF NOT EXISTS cursor_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000';

-- ─── 2. Touch ledger columns ────────────────────────────────────────────────
ALTER TABLE attribution_touches
    ADD COLUMN IF NOT EXISTS currency        TEXT    NOT NULL DEFAULT 'usd',
    ADD COLUMN IF NOT EXISTS utm_campaign    TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS country         TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS device          TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS referrer_host   TEXT    NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS is_unattributed BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS path_hash       TEXT;

-- Currency must match the sale it came from (lowercased, as reports compare it
-- verbatim). Leads carry no money and therefore no currency.
UPDATE attribution_touches t
   SET currency = lower(s.currency)
  FROM sale_events s
 WHERE t.conversion_type = 'sale'
   AND t.conversion_id = s.id
   AND t.currency IS DISTINCT FROM lower(s.currency);

UPDATE attribution_touches SET currency = '' WHERE conversion_type = 'lead' AND currency <> '';

-- Report filters: workspace + type + window, and currency picking.
CREATE INDEX IF NOT EXISTS idx_attr_touches_ws_type_time
    ON attribution_touches(workspace_id, conversion_type, conversion_at DESC);

-- ─── 3. Per-workspace attribution settings ──────────────────────────────────
CREATE TABLE IF NOT EXISTS attribution_settings (
    workspace_id   UUID        PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    lookback_days  INT         NOT NULL DEFAULT 90 CHECK (lookback_days BETWEEN 1 AND 365),
    half_life_days INT         NOT NULL DEFAULT 7  CHECK (half_life_days BETWEEN 1 AND 90),
    -- IANA name; NULL = fall back to the owner's users.timezone, then UTC. Validated
    -- by the API (Postgres cannot check against the tz database in a CHECK).
    timezone       TEXT,
    updated_by     UUID,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ─── 4. Anomaly scan state ──────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS anomaly_scan_state (
    workspace_id      UUID        PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
    last_scanned_day  DATE,
    first_activity_at TIMESTAMPTZ,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

ALTER TABLE anomalies
    ADD COLUMN IF NOT EXISTS currency TEXT;

-- The builder's forward pass reads conversions by ingest time.
CREATE INDEX IF NOT EXISTS idx_sale_events_ws_created_id
    ON sale_events(workspace_id, created_at, id);
CREATE INDEX IF NOT EXISTS idx_lead_events_ws_created_id
    ON lead_events(workspace_id, created_at, id);

COMMIT;
