-- migrations/002_anonymous_links.sql
-- Allow anonymous link creation by making user_id nullable

ALTER TABLE links ALTER COLUMN user_id DROP NOT NULL;
ALTER TABLE links DROP CONSTRAINT IF EXISTS links_user_id_fkey;
ALTER TABLE links ADD CONSTRAINT links_user_id_fkey
    FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL;

-- Index for efficient lookup of unclaimed links
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_user_id_null ON links(created_at DESC) WHERE user_id IS NULL;
