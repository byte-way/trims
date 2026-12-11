-- 047_explicit_api_token_scopes.sql
--
-- All-access API tokens used to be represented by a NULL/empty `scopes` column,
-- and TokenInfo.HasScope treated "no scopes" as "every scope". That made a blank
-- column indistinguishable from a deliberate superuser token, so any bad
-- migration or partial insert silently minted full access.
--
-- HasScope is now deny-by-default and full access is spelled '*'. Backfill the
-- existing rows that relied on the old implicit behaviour so live integrations
-- keep working, then stop new blank rows from appearing.

-- 1. Existing implicit all-access tokens become explicit.
UPDATE api_tokens
   SET scopes = '*'
 WHERE scopes IS NULL
    OR btrim(scopes) = '';

-- 2. Never store a blank scope set again.
ALTER TABLE api_tokens
    ALTER COLUMN scopes SET DEFAULT '*';

UPDATE api_tokens SET scopes = '*' WHERE scopes IS NULL;

ALTER TABLE api_tokens
    ALTER COLUMN scopes SET NOT NULL;

-- 3. Reject empty-string scopes at the schema level.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'api_tokens_scopes_not_blank'
    ) THEN
        ALTER TABLE api_tokens
            ADD CONSTRAINT api_tokens_scopes_not_blank
            CHECK (btrim(scopes) <> '');
    END IF;
END $$;
