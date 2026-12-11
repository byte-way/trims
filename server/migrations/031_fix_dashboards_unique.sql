-- Fix: Remove UNIQUE constraints on link_id and folder_id in dashboards table.
-- Multiple dashboards can exist without being scoped to a specific link/folder.
-- The UNIQUE constraint was causing INSERT failures when link_id/folder_id are NULL
-- (PostgreSQL treats NULL as distinct in UNIQUE, but the real issue is the constraint
-- prevents multiple workspace-level dashboards).

ALTER TABLE IF EXISTS dashboards DROP CONSTRAINT IF EXISTS dashboards_link_id_key;
ALTER TABLE IF EXISTS dashboards DROP CONSTRAINT IF EXISTS dashboards_folder_id_key;

-- Also drop the unique index if it was created separately
DROP INDEX IF EXISTS dashboards_link_id_key;
DROP INDEX IF EXISTS dashboards_folder_id_key;
