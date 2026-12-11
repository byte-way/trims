-- 060_ad_destinations.down.sql
-- Reverses 060.
--
-- ⚠ DESTRUCTIVE: drops every connected ad destination, including encrypted access
-- tokens, the whole delivery history, and all synced spend. Each destination must be
-- reconnected and re-tokenised by hand afterwards.
--
-- ORDER MATTERS. ad_event_deliveries and ad_spend both reference ad_destinations, so
-- children are dropped first. ad_campaign_map (062) also references it -- if 062 has
-- not already been rolled back, drop it first or this will fail on a dependency.
--
-- The legacy `pixels` table is deliberately NOT touched: 060 left it in place and
-- rolling back must not remove configuration that predates this work.

DROP TABLE IF EXISTS ad_spend;
DROP TABLE IF EXISTS ad_event_deliveries;
DROP TABLE IF EXISTS ad_destinations;
