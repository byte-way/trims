-- Puts back the associations 084 removed, from its copy table. Run by hand
-- only if a removed pair turns out to be wanted; the pairs crossed workspaces.
DO $$
BEGIN
    IF to_regclass('link_assoc_084_removed') IS NULL THEN
        RETURN;
    END IF;
    INSERT INTO campaign_links (campaign_id, link_id)
    SELECT ref_id, link_id FROM link_assoc_084_removed WHERE kind = 'campaign_links'
    ON CONFLICT DO NOTHING;
    INSERT INTO link_tags (link_id, tag_id)
    SELECT link_id, ref_id FROM link_assoc_084_removed WHERE kind = 'link_tags'
    ON CONFLICT DO NOTHING;
    INSERT INTO link_pixels (link_id, pixel_id)
    SELECT link_id, ref_id FROM link_assoc_084_removed WHERE kind = 'link_pixels'
    ON CONFLICT DO NOTHING;
    UPDATE links l SET primary_campaign_id = r.ref_id
      FROM link_assoc_084_removed r
     WHERE r.kind = 'links.primary_campaign_id' AND r.link_id = l.id AND l.primary_campaign_id IS NULL;
    UPDATE links l SET folder_id = r.ref_id
      FROM link_assoc_084_removed r
     WHERE r.kind = 'links.folder_id' AND r.link_id = l.id AND l.folder_id IS NULL;
END $$;
