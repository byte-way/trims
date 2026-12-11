-- 067_bio_slug_namespace.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Make the bio-page slug namespace and the short-link alias namespace mutually
-- exclusive on the platform domain (Option A: shared namespace).
--
-- THE PROBLEM. A bio page is served at trims.app/<slug>. A short link with alias
-- <slug> and no custom domain is served at trims.app/<slug>. Same path, two owners.
-- bio_pages.slug UNIQUE only prevents two BIO pages colliding; it says nothing about
-- links, and links.alias says nothing about bio pages. Whichever surface resolves
-- first silently shadows the other, and the loser is a page or a link that simply
-- stops working with no error anywhere.
--
-- WHY THIS IS ENFORCED IN THE DATABASE AND NOT IN GO. The obvious fix is a lookup in
-- each creation path: check links before inserting a bio page, check bio_pages before
-- inserting a link. That is two independent checks in two codepaths, and it is racy --
-- two concurrent requests can both pass their check and both insert. It also does
-- nothing about a row created by a migration, a backfill, an admin script or a psql
-- session. A constraint holds for every writer, always.
--
-- Postgres has no cross-table UNIQUE, so this is a trigger pair. Both directions are
-- covered, because covering only one leaves the hole open from the other side.
--
-- SCOPE, deliberately narrow:
--   * Only the PLATFORM namespace. A link on a customer's own domain
--     (domain_id IS NOT NULL) shares no path with trims.app/<slug>, so
--     yourbrand.com/john and trims.app/john may coexist -- refusing that would be an
--     arbitrary restriction on something the customer pays for. This mirrors how
--     validateAlias already scopes its reserved-word check.
--   * Soft-deleted rows on either side are ignored: a deleted link frees its path.
--   * Case-insensitive, because the paths resolve case-insensitively.
--
-- This is the one place this feature touches link behaviour. It is additive (a
-- trigger, not a change to any existing statement) and it only ever REFUSES a write
-- that would have produced a broken path.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── Guard: a bio page may not take a path a live platform link owns ─────────
CREATE OR REPLACE FUNCTION bio_slug_conflict_check() RETURNS TRIGGER AS $$
DECLARE
    conflict_alias TEXT;
BEGIN
    -- Only meaningful when the slug is actually set and the page is not deleted.
    IF NEW.slug IS NULL OR NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;

    SELECT l.alias INTO conflict_alias
      FROM links l
     WHERE l.domain_id IS NULL
       AND l.deleted_at IS NULL
       AND lower(l.alias) = lower(NEW.slug)
     LIMIT 1;

    IF conflict_alias IS NOT NULL THEN
        RAISE EXCEPTION
            'slug "%" is already used by a short link on trims.app', NEW.slug
            USING ERRCODE = 'unique_violation',
                  HINT = 'Choose a different slug, or delete the short link that uses it.';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_bio_slug_conflict ON bio_pages;
CREATE TRIGGER trg_bio_slug_conflict
    BEFORE INSERT OR UPDATE OF slug, deleted_at ON bio_pages
    FOR EACH ROW EXECUTE FUNCTION bio_slug_conflict_check();

-- ─── Guard: a platform link may not take a path a live bio page owns ────────
CREATE OR REPLACE FUNCTION link_alias_bio_conflict_check() RETURNS TRIGGER AS $$
DECLARE
    conflict_slug TEXT;
BEGIN
    -- Custom-domain links share no namespace with trims.app/<slug>.
    IF NEW.domain_id IS NOT NULL OR NEW.alias IS NULL OR NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;

    SELECT p.slug INTO conflict_slug
      FROM bio_pages p
     WHERE p.deleted_at IS NULL
       AND lower(p.slug) = lower(NEW.alias)
     LIMIT 1;

    IF conflict_slug IS NOT NULL THEN
        RAISE EXCEPTION
            'alias "%" is already used by a bio page on trims.app', NEW.alias
            USING ERRCODE = 'unique_violation',
                  HINT = 'Choose a different custom code, or rename the bio page that uses it.';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_link_alias_bio_conflict ON links;
CREATE TRIGGER trg_link_alias_bio_conflict
    BEFORE INSERT OR UPDATE OF alias, domain_id, deleted_at ON links
    FOR EACH ROW EXECUTE FUNCTION link_alias_bio_conflict_check();

-- Supports the lookup the bio-side trigger performs on every bio page write.
-- Case-insensitive to match the comparison, and partial so it only covers the
-- platform namespace the trigger actually queries.
CREATE INDEX IF NOT EXISTS idx_links_alias_lower_platform
    ON links (lower(alias))
    WHERE domain_id IS NULL AND deleted_at IS NULL;

-- Supports the link-side trigger's lookup.
CREATE INDEX IF NOT EXISTS idx_bio_pages_slug_lower
    ON bio_pages (lower(slug))
    WHERE deleted_at IS NULL;

COMMIT;
