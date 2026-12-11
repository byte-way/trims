-- 072_bio_templates_v2.down.sql
--
-- Removes the SIX templates this migration introduced, by name.
--
-- ── WHY THE SIX ORIGINALS ARE NOT RESTORED ───────────────────────────────────
-- 072 rewrote Creator, Coach, Musician, Freelancer, Shop and Personal in place via
-- ON CONFLICT DO UPDATE, so their previous schema_json is gone -- a down migration cannot
-- recover a value it never stored.
--
-- Re-running 069 is the way back, and that is safe: it is idempotent and keyed on the same
-- unique index. It is deliberately NOT done here, because a down migration that silently
-- executes another migration's content is the kind of thing that makes a rollback
-- unpredictable. If the old six are wanted back, apply 069 again explicitly.
--
-- Deleting by name rather than truncating: a workspace-authored template must survive a
-- rollback of ours.

BEGIN;

DELETE FROM bio_templates
 WHERE name IN ('Podcast', 'Restaurant', 'Photographer', 'Fitness', 'Nonprofit', 'Event');

COMMIT;
