-- 069_bio_templates_seed.down.sql
--
-- Removes the seeded templates by name, not by truncating the table: a workspace-authored
-- or later-added template must survive a rollback of this migration.
--
-- The unique index is dropped too, since 069 created it. Nothing references it.

BEGIN;

DELETE FROM bio_templates
 WHERE name IN ('Creator', 'Coach', 'Musician', 'Freelancer', 'Shop', 'Personal');

DROP INDEX IF EXISTS idx_bio_templates_name;

COMMIT;
