-- Reverses 074.
--
-- Dropping the column loses the backfilled detection for rows whose device label was
-- the only evidence, but that evidence is still in the device and browser columns, so
-- re-running the up migration reconstructs exactly the same result. Nothing here is
-- one-way.
--
-- is_bot is untouched by 074 and is untouched here.

DROP INDEX IF EXISTS idx_analytics_events_bot_detected;

ALTER TABLE analytics_events
    DROP COLUMN IF EXISTS bot_detected;
