-- 037_link_rotation.sql
--
-- Adds link rotation ("round-robin between multiple URLs") support. The
-- Create-a-link modal exposes a Link-rotation toggle and POSTs to
-- /api/links/:id/rotation, but the backing column + table were never created
-- by any migration, so every rotation write 500'd ("Failed to update link").
-- This brings the schema in line with linkRotationHandler.

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS rotation_enabled BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS link_rotation_urls (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id         UUID NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    destination_url TEXT NOT NULL,
    position        INTEGER NOT NULL DEFAULT 0,
    click_count     INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_link_rotation_urls_link_id ON link_rotation_urls(link_id);
