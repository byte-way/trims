-- 062_ad_campaign_map.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Explicit platform-campaign -> TRIMS-campaign mapping.
--
-- WHAT THIS FIXES. Spend sync originally matched a Meta campaign to a TRIMS campaign
-- by exact, case-insensitive NAME. That has two silent failure modes, and both
-- corrupt ROI without erroring:
--
--   near miss  : Meta "Summer Sale 2026" vs TRIMS "Summer Sale" -> no match, so real
--                spend is dropped on the floor and ROI reads infinitely good.
--   duplicate  : two TRIMS campaigns named "Retargeting" -> the old query took
--                ORDER BY created_at LIMIT 1, i.e. it silently picked one. Spend
--                attached to an arbitrary campaign is worse than unattached spend,
--                because it looks correct.
--
-- So names are demoted to a FALLBACK, and this table is the source of truth. The
-- name fallback now also refuses to act when it is ambiguous (see resolveCampaign):
-- exactly one candidate or nothing.
--
-- ALSO A DISCOVERY LOG. Every platform campaign the sync sees gets a row here, named
-- and timestamped, whether or not it maps to anything. That is what lets the UI show
-- "here is the spend we found and could not attribute" and offer a dropdown, instead
-- of the user having to guess why a campaign shows no cost.
--
-- ignored exists because "not mapped yet" and "deliberately not counted" are
-- different states. Without it, an explicit "don't attribute this campaign" decision
-- would be silently undone the next time the name fallback happened to match.
--
-- ADDITIVE ONLY. One new table.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

CREATE TABLE IF NOT EXISTS ad_campaign_map (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id   UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    destination_id UUID        NOT NULL REFERENCES ad_destinations(id) ON DELETE CASCADE,

    -- The ad platform's own campaign id, and its name as last seen. The name is
    -- stored for display and for the fallback match; the id is what we key on,
    -- because a campaign can be renamed on the platform without becoming a
    -- different campaign.
    platform_campaign_id   TEXT NOT NULL,
    platform_campaign_name TEXT,

    -- The TRIMS campaign this spend belongs to. NULL means unresolved: either not
    -- mapped yet, or mapped-by-name failed. Spend rows then carry a NULL campaign_id
    -- and surface as unattributed rather than being attached to a guess.
    campaign_id    UUID        REFERENCES campaigns(id) ON DELETE SET NULL,

    -- TRUE when the user has explicitly said this platform campaign should not count
    -- toward any TRIMS campaign. Distinct from campaign_id IS NULL so the name
    -- fallback cannot quietly re-attach it later.
    ignored        BOOLEAN     NOT NULL DEFAULT FALSE,

    -- How campaign_id was decided: 'manual' (a person chose it) or 'name' (the
    -- fallback matched). Manual mappings are never overwritten by the fallback.
    match_source   TEXT        NOT NULL DEFAULT 'name' CHECK (match_source IN ('manual','name')),

    -- Last time the sync saw this campaign in the ad account, so the UI can age out
    -- campaigns that no longer exist.
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- One mapping per platform campaign per destination, so each sync is an upsert.
    UNIQUE (destination_id, platform_campaign_id)
);

CREATE INDEX IF NOT EXISTS idx_ad_campaign_map_ws
    ON ad_campaign_map(workspace_id);
CREATE INDEX IF NOT EXISTS idx_ad_campaign_map_campaign
    ON ad_campaign_map(campaign_id) WHERE campaign_id IS NOT NULL;

COMMIT;
