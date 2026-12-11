-- One-off cleanup of link associations that cross workspaces (S5-047 handoff,
-- and S7-043).
--
-- Before S5-025, moving a link to another workspace changed only
-- links.workspace_id. Its campaign, tag and pixel rows, its primary campaign and
-- its folder stayed with the OLD workspace, and the 058/075 backfills copied
-- campaign_links into links.primary_campaign_id without checking workspaces. So
-- the old workspace's campaign views, totals and exports still counted a link it
-- no longer owns, and revenue could be credited to another tenant's campaign.
-- S5 fixed the move and filters some reads; this removes the leftovers.
--
-- Only DEFINITE cross-workspace pairs are touched: the link has a workspace and
-- the campaign, tag, pixel or folder belongs to a different one. Legacy links
-- with no workspace are left alone. Nothing about the links themselves changes
-- except the two pointer columns.
--
-- Safe on production data: deletes and pointer updates through joins cannot
-- violate a constraint, every removed pair is copied to link_assoc_084_removed
-- first (dropped again if nothing was found), and the whole thing is one
-- statement, so one transaction, with a 15 s lock_timeout instead of an
-- unbounded wait. Check before shipping (read-only):
--   scripts/check-migration.sh scripts/check-084-link-associations.sql
--
-- Not changed here: links whose custom domain belongs to another workspace.
-- Moving them would collide with platform aliases; the check lists them and
-- they are handed to S5.
DO $$
DECLARE
    n_campaign int;
    n_tag      int;
    n_pixel    int;
    n_primary  int;
    n_folder   int;
BEGIN
    PERFORM set_config('lock_timeout', '15s', true);

    CREATE TABLE IF NOT EXISTS link_assoc_084_removed (
        kind       TEXT        NOT NULL,
        link_id    UUID        NOT NULL,
        ref_id     UUID        NOT NULL,
        removed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
    );

    WITH gone AS (
        DELETE FROM campaign_links cl
         USING links l, campaigns c
         WHERE cl.link_id = l.id AND cl.campaign_id = c.id
           AND l.workspace_id IS NOT NULL AND l.workspace_id <> c.workspace_id
        RETURNING cl.link_id, cl.campaign_id
    )
    INSERT INTO link_assoc_084_removed (kind, link_id, ref_id)
    SELECT 'campaign_links', link_id, campaign_id FROM gone;
    GET DIAGNOSTICS n_campaign = ROW_COUNT;

    WITH gone AS (
        DELETE FROM link_tags lt
         USING links l, tags t
         WHERE lt.link_id = l.id AND lt.tag_id = t.id
           AND l.workspace_id IS NOT NULL AND l.workspace_id <> t.workspace_id
        RETURNING lt.link_id, lt.tag_id
    )
    INSERT INTO link_assoc_084_removed (kind, link_id, ref_id)
    SELECT 'link_tags', link_id, tag_id FROM gone;
    GET DIAGNOSTICS n_tag = ROW_COUNT;

    WITH gone AS (
        DELETE FROM link_pixels lp
         USING links l, pixels p
         WHERE lp.link_id = l.id AND lp.pixel_id = p.id
           AND l.workspace_id IS NOT NULL AND l.workspace_id <> p.workspace_id
        RETURNING lp.link_id, lp.pixel_id
    )
    INSERT INTO link_assoc_084_removed (kind, link_id, ref_id)
    SELECT 'link_pixels', link_id, pixel_id FROM gone;
    GET DIAGNOSTICS n_pixel = ROW_COUNT;

    WITH gone AS (
        UPDATE links l
           SET primary_campaign_id = NULL
          FROM campaigns c
         WHERE c.id = l.primary_campaign_id
           AND l.workspace_id IS NOT NULL AND l.workspace_id <> c.workspace_id
        RETURNING l.id AS link_id, c.id AS campaign_id
    )
    INSERT INTO link_assoc_084_removed (kind, link_id, ref_id)
    SELECT 'links.primary_campaign_id', link_id, campaign_id FROM gone;
    GET DIAGNOSTICS n_primary = ROW_COUNT;

    WITH gone AS (
        UPDATE links l
           SET folder_id = NULL
          FROM folders f
         WHERE f.id = l.folder_id
           AND l.workspace_id IS NOT NULL AND l.workspace_id <> f.workspace_id
        RETURNING l.id AS link_id, f.id AS folder_id
    )
    INSERT INTO link_assoc_084_removed (kind, link_id, ref_id)
    SELECT 'links.folder_id', link_id, folder_id FROM gone;
    GET DIAGNOSTICS n_folder = ROW_COUNT;

    IF n_campaign + n_tag + n_pixel + n_primary + n_folder = 0 THEN
        DROP TABLE link_assoc_084_removed;
    ELSE
        RAISE WARNING '084: removed cross-workspace link associations: campaign_links %, link_tags %, link_pixels %, primary_campaign_id %, folder_id %; copies in link_assoc_084_removed',
            n_campaign, n_tag, n_pixel, n_primary, n_folder;
    END IF;
END $$;
