-- migrations/029_audit_fixes.sql
-- Audit fixes: missing indexes, updated_at triggers, analytics partitioning prep

-- ─────────────────────────────────────────────────────────────────────────────
-- P1-8: Index on auth_refresh_tokens.token_hash (critical for refresh lookups)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_auth_refresh_tokens_token_hash
    ON auth_refresh_tokens(token_hash);

CREATE INDEX IF NOT EXISTS idx_auth_refresh_tokens_family
    ON auth_refresh_tokens(family_id);

CREATE INDEX IF NOT EXISTS idx_auth_refresh_tokens_user
    ON auth_refresh_tokens(user_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- P2-8: Rate limit support for password reset (track recent requests per email)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_password_reset_tokens_user_created
    ON password_reset_tokens(user_id, created_at DESC);

-- ─────────────────────────────────────────────────────────────────────────────
-- P3-2: Add workspace_id column and index on analytics_events for workspace-scoped queries
-- ─────────────────────────────────────────────────────────────────────────────

-- First add the column if it doesn't exist
ALTER TABLE analytics_events ADD COLUMN IF NOT EXISTS workspace_id UUID;

CREATE INDEX IF NOT EXISTS idx_analytics_events_workspace
    ON analytics_events(workspace_id, created_at DESC)
    WHERE workspace_id IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- P3-3: Auto-update updated_at triggers for key tables
-- ─────────────────────────────────────────────────────────────────────────────

CREATE OR REPLACE FUNCTION trims_set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
DECLARE
    tbl TEXT;
    trg_name TEXT;
    trg_exists BOOLEAN;
BEGIN
    FOR tbl IN SELECT unnest(ARRAY[
        'users', 'workspaces', 'links', 'subscriptions',
        'workspace_members', 'domains', 'folders'
    ])
    LOOP
        trg_name := format('trg_%s_updated_at', tbl);
        -- Check if trigger already exists
        SELECT EXISTS(
            SELECT 1 FROM pg_trigger 
            WHERE tgname = trg_name AND tgrelid = tbl::regclass
        ) INTO trg_exists;
        
        IF NOT trg_exists THEN
            EXECUTE format(
                'CREATE TRIGGER %I
                 BEFORE UPDATE ON %I
                 FOR EACH ROW EXECUTE FUNCTION trims_set_updated_at()',
                trg_name, tbl
            );
        END IF;
    END LOOP;
END;
$$;

-- ─────────────────────────────────────────────────────────────────────────────
-- ANALYZE new indexes
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE auth_refresh_tokens;
ANALYZE password_reset_tokens;
ANALYZE analytics_events;
