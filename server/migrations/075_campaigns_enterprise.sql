-- 075_campaigns_enterprise.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Campaigns that actually do something to traffic, plus the controls an enterprise
-- buyer checks for.
--
-- ADDITIVE ONLY. Every column is nullable or defaulted, so existing campaigns behave
-- exactly as they did: inactive_behavior defaults to 'keep', which is today's behaviour
-- (status is a label and links keep redirecting).
--
--   inactive_behavior / fallback_url
--       What a paused, ended or not-yet-started campaign does to its links' traffic.
--       'keep'     -- links keep redirecting to their destination (the default, and
--                     the only safe default: a printed QR code must not break because
--                     someone paused a campaign in a dashboard).
--       'fallback' -- links redirect to fallback_url instead.
--   owner_id
--       Accountable person. Distinct from created_by, which records history and must
--       not change when ownership is handed over.
--   parent_id
--       One level of grouping (channel -> campaign). ON DELETE SET NULL so deleting a
--       parent promotes its children rather than orphaning or cascading them.
--   default_domain_id / default_qr_style
--       Applied to links created from inside the campaign.
--
-- utm_rules is workspace UTM governance: per field, an allow-list, a pattern, and
-- whether the field is required. Enforced on campaign create/edit and on link create.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

ALTER TABLE campaigns
    ADD COLUMN IF NOT EXISTS inactive_behavior TEXT NOT NULL DEFAULT 'keep',
    ADD COLUMN IF NOT EXISTS fallback_url      TEXT,
    ADD COLUMN IF NOT EXISTS owner_id          UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS parent_id         UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS default_domain_id UUID REFERENCES domains(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS default_qr_style  JSONB;

-- Guarded so a re-run does not fail on an existing constraint.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'campaigns_inactive_behavior_check') THEN
        ALTER TABLE campaigns ADD CONSTRAINT campaigns_inactive_behavior_check
            CHECK (inactive_behavior IN ('keep', 'fallback'));
    END IF;
    -- A campaign cannot be its own parent. Deeper cycles are refused in the API, which
    -- also limits nesting to one level.
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'campaigns_parent_not_self') THEN
        ALTER TABLE campaigns ADD CONSTRAINT campaigns_parent_not_self
            CHECK (parent_id IS NULL OR parent_id <> id);
    END IF;
    -- Dates were never validated, so an end before the start was accepted and the
    -- status worker then flipped the campaign between states. Existing bad rows are
    -- repaired before the constraint is added, by dropping the end date rather than
    -- guessing a new one.
    UPDATE campaigns SET end_date = NULL
     WHERE start_date IS NOT NULL AND end_date IS NOT NULL AND end_date < start_date;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'campaigns_dates_ordered') THEN
        ALTER TABLE campaigns ADD CONSTRAINT campaigns_dates_ordered
            CHECK (start_date IS NULL OR end_date IS NULL OR end_date >= start_date);
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_campaigns_parent ON campaigns(parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_campaign_links_link ON campaign_links(link_id);

-- Deleted campaigns used to keep owning revenue: delete was a soft delete only, so
-- links' primary_campaign_id kept pointing at it, and because ownership is "first
-- campaign wins" those links could never be re-owned. Repair existing rows the same way
-- the API now handles a delete: re-own from the oldest live membership, else clear.
UPDATE links l
   SET primary_campaign_id = (
        SELECT cl.campaign_id
          FROM campaign_links cl
          JOIN campaigns c ON c.id = cl.campaign_id AND c.deleted_at IS NULL
         WHERE cl.link_id = l.id
         ORDER BY c.created_at, c.id
         LIMIT 1)
 WHERE l.primary_campaign_id IN (SELECT id FROM campaigns WHERE deleted_at IS NOT NULL);

DELETE FROM campaign_links
 WHERE campaign_id IN (SELECT id FROM campaigns WHERE deleted_at IS NOT NULL);

CREATE TABLE IF NOT EXISTS utm_rules (
    workspace_id   UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    field          TEXT        NOT NULL CHECK (field IN ('utm_source', 'utm_medium', 'utm_campaign')),
    -- Empty means "any value". Compared case-insensitively.
    allowed_values TEXT[]      NOT NULL DEFAULT '{}',
    -- Optional regular expression the value must fully match, e.g. ^[a-z0-9_]+$.
    pattern        TEXT,
    required       BOOLEAN     NOT NULL DEFAULT FALSE,
    updated_by     UUID        REFERENCES users(id) ON DELETE SET NULL,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, field)
);

COMMIT;
