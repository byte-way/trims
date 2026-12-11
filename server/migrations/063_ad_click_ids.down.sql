-- 063_ad_click_ids.down.sql
-- Reverses 063.
--
-- ⚠ IRREVERSIBLE DATA LOSS, and the most costly rollback of the eight. Ad-platform
-- click ids (gclid, ttclid, fbclid, li_fat_id) exist only on the inbound request that
-- carried them. Dropping this column discards every one captured so far, and they
-- CANNOT be recaptured -- the clicks already happened.
--
-- Consequence: Google Ads conversion upload becomes impossible for every affected
-- click, permanently, because Google accepts no alternative identifier.
--
-- PREFER THE BINARY ROLLBACK INSTEAD. This column is additive and nullable; leaving it
-- in place costs nothing and keeps capture working. Only run this if the column itself
-- is implicated in a failure.

DROP INDEX IF EXISTS idx_analytics_events_ad_click_ids;

ALTER TABLE analytics_events
    DROP COLUMN IF EXISTS ad_click_ids;
