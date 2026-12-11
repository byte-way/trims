-- 049_pixels_dedupe.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Stop a workspace holding two identical pixels.
--
-- Nothing prevented adding the same platform + pixel id + event twice, so the
-- Pixels page could show indistinguishable duplicate rows and the activity table
-- repeated the same figures under the same name. The headline totals were still
-- right (they de-duplicate by underlying event), which is exactly why this went
-- unnoticed.
--
-- event_name is nullable and '' and NULL mean the same thing here (a page-view
-- pixel), so the index keys on COALESCE(event_name,'') rather than the raw
-- column -- otherwise NULL rows would bypass the constraint entirely, since
-- Postgres treats NULLs as distinct in a unique index.
-- ─────────────────────────────────────────────────────────────────────────────

-- 1. Collapse pre-existing duplicates before the index goes on, keeping the
--    oldest row of each group. Soft-delete rather than DELETE so link_pixels
--    attachments and any audit trail survive.
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY workspace_id, pixel_type, pixel_id, COALESCE(event_name, '')
               ORDER BY created_at ASC, id ASC
           ) AS rn
      FROM pixels
     WHERE deleted_at IS NULL
)
UPDATE pixels p
   SET deleted_at = NOW(), updated_at = NOW()
  FROM ranked r
 WHERE p.id = r.id
   AND r.rn > 1;

-- 2. One live pixel per (workspace, platform, pixel id, event). Soft-deleted
--    rows are excluded so removing a pixel frees the combination for reuse.
CREATE UNIQUE INDEX IF NOT EXISTS idx_pixels_unique_active
    ON pixels (workspace_id, pixel_type, pixel_id, COALESCE(event_name, ''))
    WHERE deleted_at IS NULL;

-- 3. The activity endpoint resolves per-pixel link scope through link_pixels on
--    every request; index the lookup direction it actually uses.
CREATE INDEX IF NOT EXISTS idx_link_pixels_pixel ON link_pixels(pixel_id);
