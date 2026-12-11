-- Add device_name (model, e.g. "iPhone", "Galaxy S22") to click events so the
-- click log can show the actual device, not just the device type. Nullable and
-- backfilled implicitly (old rows stay NULL → shown as the device type in UI).
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS device_name TEXT;
