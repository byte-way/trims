-- Remove six indexes from analytics_events that cannot serve any query.
--
-- Why this matters more than it sounds: analytics_events carried 21 indexes
-- totalling 3.8 MB against a 2.5 MB heap — indexes were 1.5x the size of the
-- data. Every click INSERT had to update all 21 B-trees, so the write path was
-- paying for indexes that no read could ever use. Under sustained click volume
-- that ingest cost, not query latency, is what falls over first.
--
-- The bar for dropping is deliberately "provably unusable", not "unused today".
-- idx_scan = 0 on a 9k-row table is weak evidence: Postgres seq-scans small
-- tables regardless of what indexes exist, so an index can read as unused and
-- still become essential at 100x the size. Each drop below is justified by the
-- index's own definition or by the absence of any query shape that could use it,
-- both of which hold at any table size.
--
-- Explicitly NOT dropped:
--
--   analytics_events_pkey — reports 0 scans, but it backs the PRIMARY KEY
--     constraint. The zero only means nothing looks a row up by id; it still
--     enforces uniqueness, and COUNT(DISTINCT ae.id) reads the column, not the
--     index. Dropping it would be a correctness change disguised as a tuning one.
--
--   idx_ae_referer, idx_analytics_events_vpn — single-column indexes with low but
--     non-zero use. The same "GROUP BY over an already-scoped set" argument that
--     condemns the language index applies, but they are cheap (112 kB, 16 kB) and
--     something did use them. Not worth the risk for the bytes.
--
--   idx_analytics_events_short_code — logically redundant with
--     (short_code, created_at DESC), since a composite serves equality on its
--     leading column. Kept because it is the busiest index in the table (127k
--     scans) and the narrower one, so dropping it would push every one of those
--     lookups onto a tree 2.7x larger. Better writes, worse reads: not obviously
--     a win either way, so leave it.
--
-- DROP INDEX CONCURRENTLY takes only SHARE UPDATE EXCLUSIVE, so ingestion keeps
-- running. It cannot execute inside a transaction block, which is fine here:
-- internal/migrations runs each statement with its own Exec.

-- ── Exact duplicates ────────────────────────────────────────────────────────
-- Two indexes with byte-identical definitions. One is provably redundant at any
-- table size, and no query filters analytics_events by ip at all, so both go:
-- COUNT(DISTINCT ae.ip) aggregates over a scope that has already been narrowed by
-- short_code, which an index on (ip) cannot help with.
DROP INDEX CONCURRENTLY IF EXISTS idx_ae_ip;                 -- btree (ip), 0 scans
DROP INDEX CONCURRENTLY IF EXISTS idx_analytics_events_ip;   -- btree (ip), 1 scan in 95 days

-- Identical to idx_analytics_events_short_code_created, which has 14,626 scans
-- against this one's 19. The planner was already choosing the other copy.
DROP INDEX CONCURRENTLY IF EXISTS idx_ae_shortcode_created;  -- btree (short_code, created_at DESC)

-- ── Partial index over an empty predicate ───────────────────────────────────
-- Defined as (workspace_id, created_at DESC) WHERE workspace_id IS NOT NULL, but
-- workspace_id is NULL on every row in the table — ingestion never writes it.
-- The index therefore contains zero entries and can never be used.
--
-- Worth knowing rather than just deleting: the column is vestigial, and every
-- workspace-scoped analytics query currently reaches the workspace by joining
-- links. Populating workspace_id at ingestion and recreating this index would
-- remove that join, which is a genuine win at scale. That is a separate change —
-- it needs the ingestion path, a backfill, and the query rewrites together.
DROP INDEX CONCURRENTLY IF EXISTS idx_analytics_events_workspace;

-- ── Unscoped lookups that no query performs ─────────────────────────────────
-- (is_bot) WHERE is_bot = true. Every reference to is_bot in the codebase is an
-- aggregate inside an already-scoped query — COUNT(DISTINCT CASE WHEN
-- ae.is_bot ...) or COUNT(*) FILTER (WHERE is_bot = true) — never a standalone
-- lookup of bot rows. The real work is done by idx_ae_bot (short_code, is_bot),
-- which has 1,391 scans.
DROP INDEX CONCURRENTLY IF EXISTS idx_analytics_events_bot;

-- (language) WHERE language IS NOT NULL. Language is only ever read as a
-- breakdown — GROUP BY COALESCE(ae.language,'Unknown') — within a scope already
-- filtered by short_code and created_at. A single-column index cannot serve that.
-- idx_analytics_events_shortcode_language_created (short_code, language,
-- created_at DESC) is kept precisely because it can, once the table is large
-- enough for the planner to prefer an index-only scan.
DROP INDEX CONCURRENTLY IF EXISTS idx_analytics_events_language;

-- Refresh planner statistics so the remaining indexes are costed against current
-- reality rather than a plan shape that assumed the dropped ones existed.
ANALYZE analytics_events;
