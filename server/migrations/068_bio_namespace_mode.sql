-- 068_bio_namespace_mode.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Make the bio/short-link namespace coupling a CONFIGURATION, not a hard rule.
--
-- WHY THIS EXISTS. Migration 067 added triggers that stop a bio page and a short link
-- both claiming trims.app/<same>. That is correct while bio pages are served from the
-- SAME host as short links. It becomes actively wrong the moment they are not:
--
--   bio on trims.app  -> trims.app/john is either a bio page or a short link.
--                        The namespaces collide. Triggers must fire.
--   bio on trims.ee   -> trims.ee/john and trims.app/john are different URLs owned by
--                        different systems. Nothing collides. A trigger that still
--                        compared them would REFUSE a perfectly valid slug because an
--                        unrelated short link happened to share the name.
--
-- So the guard is now conditional on a stored mode. Moving bio pages to their own
-- domain becomes a config flip plus a DNS change, rather than a migration that has to
-- unpick constraints while live pages depend on them.
--
-- WHY THE FLAG LIVES IN THE DATABASE and not only in the app config: the triggers run
-- inside Postgres. They cannot read an environment variable. Putting it here also means
-- a psql session or a backfill is governed by the same rule as the application, which
-- was the whole reason for choosing a trigger over an application-level check.
--
-- DEFAULT IS shared = TRUE, matching how the system ships (bio on trims.app). Failing
-- towards "enforce the guard" is the safe direction: a spurious rejection is visible and
-- annoying, whereas a missed collision silently breaks somebody's page.
--
-- ADDITIVE ONLY. One tiny table plus two replaced trigger functions.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- One row, enforced by the CHECK on a fixed primary key. A settings table that can grow
-- extra rows invites the question of which row is authoritative.
CREATE TABLE IF NOT EXISTS bio_config (
    id                BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id),
    -- TRUE  : bio pages share a host with short links, so slugs and aliases collide.
    -- FALSE : bio pages have their own host; the namespaces are independent.
    shared_namespace  BOOLEAN NOT NULL DEFAULT TRUE,
    -- Recorded for operators, so the reason for the current mode is visible in the
    -- database rather than only in a deploy note.
    public_origin     TEXT,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO bio_config (id, shared_namespace, public_origin)
VALUES (TRUE, TRUE, NULL)
ON CONFLICT (id) DO NOTHING;

-- Read once per trigger invocation. A single-row lookup on a one-page table is a cache
-- hit in practice, so this costs nothing measurable on the write paths it guards.
CREATE OR REPLACE FUNCTION bio_namespace_is_shared() RETURNS BOOLEAN AS $$
DECLARE
    v BOOLEAN;
BEGIN
    SELECT shared_namespace INTO v FROM bio_config WHERE id = TRUE;
    -- A missing config row means someone truncated the table. Enforce the guard rather
    -- than silently dropping it: the failure mode of over-enforcing is a visible error,
    -- and of under-enforcing is a page that stops resolving with no error anywhere.
    RETURN COALESCE(v, TRUE);
END;
$$ LANGUAGE plpgsql STABLE;

-- ─── Replace both guards with mode-aware versions ────────────────────────────
--
-- The bodies are otherwise unchanged from 067; only the early exit is new.

CREATE OR REPLACE FUNCTION bio_slug_conflict_check() RETURNS TRIGGER AS $$
DECLARE
    conflict_alias TEXT;
BEGIN
    IF NEW.slug IS NULL OR NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;

    -- Bio pages on their own domain share no path with short links.
    IF NOT bio_namespace_is_shared() THEN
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
            'slug "%" is already used by a short link', NEW.slug
            USING ERRCODE = 'unique_violation',
                  HINT = 'Choose a different slug, or delete the short link that uses it.';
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

    -- Once bio pages move to their own host, a short link must never be refused
    -- because a bio page happens to share its name. This is the branch that makes the
    -- domain move a config change instead of a schema change.
    IF NOT bio_namespace_is_shared() THEN
        RETURN NEW;
    END IF;

    SELECT p.slug INTO conflict_slug
      FROM bio_pages p
     WHERE p.deleted_at IS NULL
       AND lower(p.slug) = lower(NEW.alias)
     LIMIT 1;

    IF conflict_slug IS NOT NULL THEN
        RAISE EXCEPTION
            'alias "%" is already used by a bio page', NEW.alias
            USING ERRCODE = 'unique_violation',
                  HINT = 'Choose a different custom code, or rename the bio page that uses it.';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

COMMIT;
