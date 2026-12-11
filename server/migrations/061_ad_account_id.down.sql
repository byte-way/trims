-- 061_ad_account_id.down.sql
-- Reverses 061. Low impact.
--
-- Drops the ad-account id used for spend sync. Conversion DELIVERY is unaffected: that
-- uses account_id (the pixel), added in 060. Only spend sync stops, so campaign ROI
-- falls back to the manually entered budget.
--
-- The value is a short identifier the user can paste again from their ads manager, so
-- this is recoverable by hand.

ALTER TABLE ad_destinations
    DROP COLUMN IF EXISTS last_spend_synced_at,
    DROP COLUMN IF EXISTS ad_account_id;
