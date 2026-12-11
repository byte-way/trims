-- 062_ad_campaign_map.down.sql
-- Reverses 062.
--
-- ⚠ Drops MANUAL campaign mappings, which are human decisions and are not derivable.
-- After a rollback, spend falls back to name matching only, so any platform campaign
-- whose name does not exactly match a TRIMS campaign becomes unattributed and its ROI
-- silently loses that cost.
--
-- ad_spend rows survive (they belong to 060); their campaign_id values remain but
-- nothing can re-derive them.

DROP TABLE IF EXISTS ad_campaign_map;
