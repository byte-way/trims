-- Reconcile the embed_tokens schema with what the Go handlers actually use.
-- The original table (migration 030) was missing user_id/link_id and made
-- partial_token NOT NULL, but the create handler inserts user_id + link_id and
-- did not set partial_token — causing every insert to fail with a 500.

ALTER TABLE IF EXISTS embed_tokens
  ADD COLUMN IF NOT EXISTS user_id UUID;

ALTER TABLE IF EXISTS embed_tokens
  ADD COLUMN IF NOT EXISTS link_id UUID;

-- partial_token is display-only; allow NULL so older/newer inserts both work.
DO $$
BEGIN
  IF EXISTS (
    SELECT 1 FROM information_schema.columns
    WHERE table_name = 'embed_tokens' AND column_name = 'partial_token' AND is_nullable = 'NO'
  ) THEN
    EXECUTE 'ALTER TABLE embed_tokens ALTER COLUMN partial_token DROP NOT NULL';
  END IF;
END
$$;
