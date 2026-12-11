-- 061_ad_account_id.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Ad-spend sync needs the AD ACCOUNT id, which is a different Meta object from the
-- pixel id already stored in ad_destinations.account_id.
--
--   account_id     -> the PIXEL / dataset id. Conversions (CAPI) are POSTed to it.
--   ad_account_id  -> the AD ACCOUNT (act_<n>). Spend is pulled from its Insights.
--
-- They are separate ids on Meta, owned by the same business, and the same access
-- token can address both when it carries ads_read in addition to the CAPI scope.
-- Kept nullable: a destination configured only for conversion delivery has no ad
-- account, and spend sync simply skips it. Populating this (by paste now, by OAuth
-- later) is what turns on spend sync and makes campaign ROI self-updating instead
-- of typed.
--
-- last_spend_synced_at lets the sync worker and the dashboard show when spend was
-- last refreshed, and lets a future incremental sync know where it left off.
--
-- ADDITIVE ONLY. Two nullable columns on an existing table.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

ALTER TABLE ad_destinations
    ADD COLUMN IF NOT EXISTS ad_account_id        TEXT,
    ADD COLUMN IF NOT EXISTS last_spend_synced_at  TIMESTAMPTZ;

COMMIT;
