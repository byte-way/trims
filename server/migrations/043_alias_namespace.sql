-- 043_alias_namespace.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Separate the internal identifier from the user-facing slug.
--
--   short_code  → internal, globally-unique identifier (never shown to users;
--                 stays the stable key for analytics_events and internal joins)
--   alias       → user-facing slug that appears in the short URL
--   (domain_id, alias) → unique together, so every custom domain gets its own
--                 namespace and the same slug can live under multiple domains.
--
-- short_code keeps its global UNIQUE constraint (from 001) — it is the internal
-- id. Uniqueness of the user-facing slug moves to (domain_id, alias).
-- ─────────────────────────────────────────────────────────────────────────────

-- 1. Backfill any rows missing an alias (older auto-created links inserted a
--    NULL alias). Mirror the internal short_code so existing links keep working.
UPDATE links SET alias = short_code WHERE alias IS NULL;

-- 2. Every link must now carry a user-facing alias.
ALTER TABLE links ALTER COLUMN alias SET NOT NULL;

-- 3. Replace the old partial index with active-row (non-deleted) unique indexes
--    that cover BOTH namespaces:
--      • custom-domain links  → (domain_id, alias)
--      • platform links        → (alias) where domain_id IS NULL
--    Soft-deleted rows are excluded so a deleted link never blocks reuse of its
--    slug.
DROP INDEX IF EXISTS idx_links_domain_alias;

CREATE UNIQUE INDEX IF NOT EXISTS idx_links_domain_alias_active
    ON links(domain_id, alias)
    WHERE domain_id IS NOT NULL AND deleted_at IS NULL;

CREATE UNIQUE INDEX IF NOT EXISTS idx_links_platform_alias_active
    ON links(alias)
    WHERE domain_id IS NULL AND deleted_at IS NULL;

-- 4. Redirect resolution looks links up by (alias, domain_id); index it.
CREATE INDEX IF NOT EXISTS idx_links_alias_lookup
    ON links(alias)
    WHERE deleted_at IS NULL;
