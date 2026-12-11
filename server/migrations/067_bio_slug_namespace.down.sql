-- 067_bio_slug_namespace.down.sql
-- Reverses 067. Non-destructive: drops guards only, no data is touched.
--
-- ⚠ After this runs, a bio page and a short link CAN both claim trims.app/<same>,
-- and one of them will silently stop resolving. Only roll this back if the triggers
-- themselves are causing a problem, and expect to re-apply them.

BEGIN;

DROP TRIGGER IF EXISTS trg_link_alias_bio_conflict ON links;
DROP FUNCTION IF EXISTS link_alias_bio_conflict_check();

DROP TRIGGER IF EXISTS trg_bio_slug_conflict ON bio_pages;
DROP FUNCTION IF EXISTS bio_slug_conflict_check();

DROP INDEX IF EXISTS idx_links_alias_lower_platform;
DROP INDEX IF EXISTS idx_bio_pages_slug_lower;

COMMIT;
