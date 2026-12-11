-- 042_notification_extra_prefs.sql
--
-- The notification settings page has toggle groups (Usage / Security / Team /
-- In-App alerts) beyond the seven typed event columns. Persist them in a
-- flexible JSON blob so a user's choices survive a reload instead of silently
-- resetting to defaults.

ALTER TABLE notification_preferences
    ADD COLUMN IF NOT EXISTS extra JSONB NOT NULL DEFAULT '{}'::jsonb;
