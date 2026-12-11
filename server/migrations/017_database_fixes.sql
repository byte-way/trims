-- migrations/017_database_fixes.sql
-- Add missing indexes and constraints for performance and data integrity

-- ── Missing Indexes ───────────────────────────────────────────────

-- Index for expiring link cleanup
CREATE INDEX IF NOT EXISTS idx_links_expires_at 
ON links(expires_at) 
WHERE expires_at IS NOT NULL;

-- Index for token lookup in auth_sessions (only if table exists)
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = current_schema()
          AND table_name = 'auth_sessions'
    ) THEN
        CREATE INDEX IF NOT EXISTS idx_auth_sessions_jti ON auth_sessions(jti);
    END IF;
END $$;

-- Index for IP-based analytics
CREATE INDEX IF NOT EXISTS idx_analytics_events_ip 
ON analytics_events(ip);

-- ── Missing Constraints ────────────────────────────────────────────

-- Ensure click_count is non-negative
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_click_count_nonnegative'
    ) THEN
        ALTER TABLE links ADD CONSTRAINT chk_click_count_nonnegative CHECK (click_count >= 0);
    END IF;
END $$;

-- Validate email format
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'chk_email_format'
    ) THEN
        ALTER TABLE users ADD CONSTRAINT chk_email_format CHECK (email ~* '^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$');
    END IF;
END $$;
