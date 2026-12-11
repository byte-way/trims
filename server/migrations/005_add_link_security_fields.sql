ALTER TABLE links ADD COLUMN IF NOT EXISTS creator_fingerprint TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS password_hash TEXT;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_creator_fingerprint_created_at
    ON links(creator_fingerprint, created_at DESC)
    WHERE user_id IS NULL AND deleted_at IS NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_user_id_created_at_active
    ON links(user_id, created_at DESC)
    WHERE deleted_at IS NULL;
