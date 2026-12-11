-- 068_bio_namespace_mode.down.sql
-- Reverses 068 by restoring the unconditional guards from 067.
--
-- Non-destructive apart from dropping the mode flag. After this the triggers always
-- compare bio slugs against short-link aliases, which is correct ONLY while bio pages
-- are served from the same host as short links.
--
-- ⚠ If bio pages have already moved to their own domain, rolling this back will start
-- refusing valid slugs and valid aliases that merely share a name. Roll back 067 too in
-- that case, rather than this alone.

BEGIN;

CREATE OR REPLACE FUNCTION bio_slug_conflict_check() RETURNS TRIGGER AS $$
DECLARE
    conflict_alias TEXT;
BEGIN
    IF NEW.slug IS NULL OR NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    SELECT l.alias INTO conflict_alias
      FROM links l
     WHERE l.domain_id IS NULL AND l.deleted_at IS NULL
       AND lower(l.alias) = lower(NEW.slug)
     LIMIT 1;
    IF conflict_alias IS NOT NULL THEN
        RAISE EXCEPTION 'slug "%" is already used by a short link', NEW.slug
            USING ERRCODE = 'unique_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION link_alias_bio_conflict_check() RETURNS TRIGGER AS $$
DECLARE
    conflict_slug TEXT;
BEGIN
    IF NEW.domain_id IS NOT NULL OR NEW.alias IS NULL OR NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;
    SELECT p.slug INTO conflict_slug
      FROM bio_pages p
     WHERE p.deleted_at IS NULL AND lower(p.slug) = lower(NEW.alias)
     LIMIT 1;
    IF conflict_slug IS NOT NULL THEN
        RAISE EXCEPTION 'alias "%" is already used by a bio page', NEW.alias
            USING ERRCODE = 'unique_violation';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP FUNCTION IF EXISTS bio_namespace_is_shared();
DROP TABLE IF EXISTS bio_config;

COMMIT;
