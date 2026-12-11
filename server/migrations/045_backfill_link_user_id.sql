-- Data consistency: some links were created with a NULL user_id (workspace-only).
-- Authorization already handles these via workspace membership, but for clean
-- attribution and to keep user_id-scoped queries correct, backfill NULL user_id
-- from the link's workspace owner.
UPDATE links l
SET    user_id = w.owner_id
FROM   workspaces w
WHERE  l.workspace_id = w.id
  AND  l.user_id IS NULL
  AND  l.workspace_id IS NOT NULL;
