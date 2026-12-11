-- 075_campaigns_enterprise.down.sql
--
-- Reverses 075. UTM rules, campaign owners, hierarchy, fallback behaviour and
-- per-campaign defaults are dropped and are not recoverable.
--
-- NOT reversed: the repair of links whose primary campaign had been deleted, and the
-- removal of memberships in deleted campaigns. Those rows described campaigns that no
-- longer exist; restoring them would reintroduce the bug.

BEGIN;

DROP TABLE IF EXISTS utm_rules;

ALTER TABLE campaigns
    DROP CONSTRAINT IF EXISTS campaigns_dates_ordered,
    DROP CONSTRAINT IF EXISTS campaigns_parent_not_self,
    DROP CONSTRAINT IF EXISTS campaigns_inactive_behavior_check;

DROP INDEX IF EXISTS idx_campaigns_parent;
DROP INDEX IF EXISTS idx_campaign_links_link;

ALTER TABLE campaigns
    DROP COLUMN IF EXISTS default_qr_style,
    DROP COLUMN IF EXISTS default_domain_id,
    DROP COLUMN IF EXISTS parent_id,
    DROP COLUMN IF EXISTS owner_id,
    DROP COLUMN IF EXISTS fallback_url,
    DROP COLUMN IF EXISTS inactive_behavior;

COMMIT;
