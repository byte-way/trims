-- At most one live, VERIFIED row per custom-domain host, compared without case.
--
-- DNS names are case-insensitive, and the redirect resolver, autocert and the
-- Caddy tls-check all match `lower(domain) = $1`. The only unique rule so far
-- was the exact-match `domain TEXT UNIQUE`, so another workspace could add
-- `Victim.com` next to a verified `victim.com`, verify it on the victim's own
-- CNAME, and have its links served on the victim's domain (S5-005, fixed in the
-- handlers; this is the database backstop, S5-036 handoff).
--
-- The index is deliberately narrow:
--   * only verified rows: the add handler's ON CONFLICT (domain) flow lets an
--     unverified row be taken over by the real owner, and new rows are always
--     inserted unverified, so inserts can never trip it;
--   * only live rows: removed domains stay as soft-deleted rows.
--
-- ── Safe on data production already has (round 2) ──────────────────────────
-- Run scripts/check-083-domains.sh against the app's DATABASE_URL before this
-- ships: it is read-only and lists exactly what this file will change.
--
--  1. Existing duplicates never make it fail. Before the index is built, every
--     later case variant of a verified host is set back to unverified (TXT
--     re-verification required). The row that keeps the host is the one the
--     resolver already serves (oldest verified, `ORDER BY created_at, id`),
--     except that a row whose WORKSPACE is deleted always loses to a live one:
--     a deleted workspace must not keep a customer's host. No row and no link
--     is deleted, and every demoted row is copied to domains_083_demoted first,
--     so the change can be reviewed and reversed.
--  2. No race with live traffic. Everything below is one statement, so one
--     transaction. It first takes SHARE ROW EXCLUSIVE on domains: writers wait
--     a few milliseconds, readers (redirects, pg_dump backups) never do, and no
--     concurrent verify can slip a new duplicate in between the cleanup and the
--     index build.
--  3. A bounded wait. lock_timeout is 15 s for this transaction. If another
--     session holds a write lock that long, the migration errors and the app
--     retries on its next start, instead of hanging startup indefinitely.
--  4. Self-contained. ownership_txt_required is added here if 082 has not run
--     (only when missing, so no ACCESS EXCLUSIVE lock in the normal case).
--  5. If duplicates could somehow still exist when the index is built (they
--     cannot, under the lock), the index is skipped with a WARNING instead of
--     failing startup. The check script reports a missing or invalid index
--     after deploy.
--
-- Environments that already applied the first version of this file (main
-- 01a3356 .. 7ec4b63) end in the same state (same index name and definition);
-- start them once with SKIP_MIGRATION_CHECKSUMS=true to accept the new checksum.
DO $$
DECLARE
    demote_ids uuid[];
BEGIN
    PERFORM set_config('lock_timeout', '15s', true);

    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
         WHERE table_schema = current_schema()
           AND table_name = 'domains'
           AND column_name = 'ownership_txt_required'
    ) THEN
        ALTER TABLE domains ADD COLUMN ownership_txt_required BOOLEAN NOT NULL DEFAULT FALSE;
    END IF;

    LOCK TABLE domains IN SHARE ROW EXCLUSIVE MODE;

    SELECT coalesce(array_agg(id), '{}'::uuid[])
      INTO demote_ids
      FROM (
        SELECT d.id,
               row_number() OVER (
                   PARTITION BY lower(d.domain)
                   ORDER BY (w.deleted_at IS NOT NULL), d.created_at, d.id
               ) AS rn
          FROM domains d
          LEFT JOIN workspaces w ON w.id = d.workspace_id
         WHERE d.verified = true AND d.deleted_at IS NULL
      ) ranked
     WHERE rn > 1;

    IF cardinality(demote_ids) > 0 THEN
        CREATE TABLE IF NOT EXISTS domains_083_demoted (
            id                     UUID PRIMARY KEY,
            workspace_id           UUID,
            domain                 TEXT NOT NULL,
            ssl_status             TEXT,
            ownership_txt_required BOOLEAN,
            demoted_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
        );
        INSERT INTO domains_083_demoted (id, workspace_id, domain, ssl_status, ownership_txt_required)
        SELECT id, workspace_id, domain, ssl_status, ownership_txt_required
          FROM domains
         WHERE id = ANY (demote_ids)
        ON CONFLICT (id) DO NOTHING;

        UPDATE domains
           SET verified               = false,
               ssl_status             = 'pending',
               ownership_txt_required = true,
               updated_at             = NOW()
         WHERE id = ANY (demote_ids);

        RAISE WARNING '083: % duplicate verified custom-domain row(s) set back to unverified (TXT required); copies in domains_083_demoted',
            cardinality(demote_ids);
    END IF;

    BEGIN
        CREATE UNIQUE INDEX IF NOT EXISTS idx_domains_one_verified_host
            ON domains (lower(domain))
            WHERE verified = true AND deleted_at IS NULL;
    EXCEPTION WHEN unique_violation THEN
        RAISE WARNING '083: idx_domains_one_verified_host NOT created, verified duplicates remain (%). Run scripts/check-083-domains.sh', SQLERRM;
    END;
END $$;
