-- migrations/012_saas_schema.down.sql
-- Rolls back 012_saas_schema.sql
--
-- SAFE FOR TRANSACTIONAL MIGRATION RUNNERS
--
-- WARNING: Destructive on a live system. Prefer a forward-fix migration
-- in production. Use this only in development or staging.
--
-- Order: indexes first → triggers → new tables (reverse FK order)
--        → columns removed from existing tables → workspaces reverted last.

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. Drop view
-- ─────────────────────────────────────────────────────────────────────────────

DROP VIEW IF EXISTS daily_link_stats;

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. Drop indexes on surviving tables (must precede column drops)
-- ─────────────────────────────────────────────────────────────────────────────

-- links
DROP INDEX IF EXISTS idx_links_domain_alias;
DROP INDEX IF EXISTS idx_links_workspace_created;
DROP INDEX IF EXISTS idx_links_workspace_status;
DROP INDEX IF EXISTS idx_links_workspace_active;
DROP INDEX IF EXISTS idx_links_folder;
DROP INDEX IF EXISTS idx_links_alias;
DROP INDEX IF EXISTS idx_links_deleted_at;
-- idx_links_short_code was created in 001; do not drop it here.

-- workspaces
DROP INDEX IF EXISTS idx_workspaces_owner_active;
DROP INDEX IF EXISTS idx_workspaces_deleted_at;

-- domains (table dropped later, but drop named indexes explicitly for clarity)
DROP INDEX IF EXISTS idx_domains_workspace_active;
DROP INDEX IF EXISTS idx_domains_deleted_at;

-- campaigns
DROP INDEX IF EXISTS idx_campaigns_workspace_active;
DROP INDEX IF EXISTS idx_campaigns_deleted_at;

-- folders, qr_codes, pixels (tables dropped later)
DROP INDEX IF EXISTS idx_folders_deleted_at;
DROP INDEX IF EXISTS idx_qr_codes_deleted_at;
DROP INDEX IF EXISTS idx_pixels_deleted_at;

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. Drop triggers (leave set_updated_at() function — it may be used elsewhere)
-- ─────────────────────────────────────────────────────────────────────────────

DROP TRIGGER IF EXISTS trg_set_updated_at_visitor_cohorts  ON visitor_cohorts;
DROP TRIGGER IF EXISTS trg_set_updated_at_ml_insights      ON ml_insights;
DROP TRIGGER IF EXISTS trg_set_updated_at_subscriptions    ON subscriptions;
DROP TRIGGER IF EXISTS trg_set_updated_at_pixels           ON pixels;
DROP TRIGGER IF EXISTS trg_set_updated_at_campaigns        ON campaigns;
DROP TRIGGER IF EXISTS trg_set_updated_at_folders          ON folders;
DROP TRIGGER IF EXISTS trg_set_updated_at_domains          ON domains;
DROP TRIGGER IF EXISTS trg_set_updated_at_workspace_members ON workspace_members;
DROP TRIGGER IF EXISTS trg_set_updated_at_workspaces       ON workspaces;

-- Drop set_updated_at() only if no other triggers still reference it.
-- Avoids breaking triggers created outside this migration.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgfoid = 'set_updated_at()'::regprocedure
    ) THEN
        DROP FUNCTION IF EXISTS set_updated_at();
    END IF;
END $$;

-- ─────────────────────────────────────────────────────────────────────────────
-- 4. Drop new tables (reverse FK dependency order)
-- ─────────────────────────────────────────────────────────────────────────────

DROP TABLE IF EXISTS ml_insights;
DROP TABLE IF EXISTS visitor_cohorts;
DROP TABLE IF EXISTS subscriptions;
DROP TABLE IF EXISTS invitations;
DROP TABLE IF EXISTS audit_logs;
-- Drop session expiry constraint before dropping the table
ALTER TABLE sessions DROP CONSTRAINT IF EXISTS sessions_expiry_chk;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS link_pixels;
DROP TABLE IF EXISTS pixels;
DROP TABLE IF EXISTS campaign_links;
DROP TABLE IF EXISTS campaigns;
DROP TABLE IF EXISTS qr_codes;
DROP TABLE IF EXISTS link_tags;
DROP TABLE IF EXISTS tags;
DROP TABLE IF EXISTS link_redirect_rules;
DROP TABLE IF EXISTS workspace_members;

-- ─────────────────────────────────────────────────────────────────────────────
-- 5. Remove columns added to links
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE links
    DROP COLUMN IF EXISTS workspace_id,
    DROP COLUMN IF EXISTS domain_id,
    DROP COLUMN IF EXISTS alias,
    DROP COLUMN IF EXISTS destination_url,
    DROP COLUMN IF EXISTS og_title,
    DROP COLUMN IF EXISTS og_image,
    DROP COLUMN IF EXISTS og_description,
    DROP COLUMN IF EXISTS folder_id,
    DROP COLUMN IF EXISTS utm_source,
    DROP COLUMN IF EXISTS utm_medium,
    DROP COLUMN IF EXISTS utm_campaign,
    DROP COLUMN IF EXISTS utm_content,
    DROP COLUMN IF EXISTS utm_term,
    DROP COLUMN IF EXISTS archived,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS redirect_type,
    DROP COLUMN IF EXISTS created_by;

-- ─────────────────────────────────────────────────────────────────────────────
-- 6. Remove columns added to users
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE users
    DROP COLUMN IF EXISTS password_hash,
    DROP COLUMN IF EXISTS totp_secret,
    DROP COLUMN IF EXISTS totp_enabled,
    DROP COLUMN IF EXISTS avatar_url;

-- Restore google_id NOT NULL only if every row has a value
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM users WHERE google_id IS NULL LIMIT 1) THEN
        ALTER TABLE users ALTER COLUMN google_id SET NOT NULL;
    END IF;
END $$;

-- ─────────────────────────────────────────────────────────────────────────────
-- 7. Drop domains and folders (depend on workspaces; created in 012)
-- ─────────────────────────────────────────────────────────────────────────────

DROP TABLE IF EXISTS folders;
DROP TABLE IF EXISTS domains;

-- ─────────────────────────────────────────────────────────────────────────────
-- 8. Revert workspaces to 011 shape
-- ─────────────────────────────────────────────────────────────────────────────

-- 8a. Drop constraints added in 012
ALTER TABLE workspaces
    DROP CONSTRAINT IF EXISTS workspaces_plan_chk,
    DROP CONSTRAINT IF EXISTS workspaces_slug_format_chk,
    DROP CONSTRAINT IF EXISTS workspaces_slug_key,
    DROP COLUMN    IF EXISTS deleted_at,
    DROP COLUMN    IF EXISTS logo_url,
    DROP COLUMN    IF EXISTS favicon_url,
    DROP COLUMN    IF EXISTS brand_color,
    DROP COLUMN    IF EXISTS white_label,
    DROP COLUMN    IF EXISTS custom_dashboard_domain,
    DROP COLUMN    IF EXISTS custom_email_domain,
    DROP COLUMN    IF EXISTS parent_workspace_id;

-- 8b. Restore owner_id to nullable
ALTER TABLE workspaces
    ALTER COLUMN owner_id DROP NOT NULL;

-- 8c. Restore legacy user_id TEXT column and backfill
ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS user_id TEXT;

UPDATE workspaces
SET    user_id = owner_id::text
WHERE  user_id IS NULL AND owner_id IS NOT NULL;

-- 8d. Drop owner_id (was added in 012)
ALTER TABLE workspaces
    DROP COLUMN IF EXISTS owner_id;

-- 8e. Restore legacy logo TEXT column and backfill
ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS logo TEXT;

-- 8f. Restore composite unique from 011 (guard against duplicates)
DO $$
BEGIN
    IF EXISTS (
        SELECT user_id, slug FROM workspaces GROUP BY user_id, slug HAVING COUNT(*) > 1
    ) THEN
        RAISE WARNING
            'Duplicate (user_id, slug) pairs exist — skipping workspaces_user_id_slug_key restoration.';
    ELSIF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'workspaces_user_id_slug_key'
    ) THEN
        ALTER TABLE workspaces
            ADD CONSTRAINT workspaces_user_id_slug_key UNIQUE (user_id, slug);
    END IF;
END $$;

-- ─────────────────────────────────────────────────────────────────────────────
-- 9. ANALYZE — refresh planner statistics after destructive rollback
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE workspaces;
ANALYZE users;
ANALYZE links;
