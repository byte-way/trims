-- 035_audit_logs_fix.sql
--
-- Reconcile the audit_logs table with what the application code reads/writes.
-- Two earlier migrations (012_saas_schema.sql and 030_dub_features.sql) both
-- define audit_logs with `CREATE TABLE IF NOT EXISTS`. Whichever ran first
-- wins, and the 012 variant lacks the `description`, `user_agent` and
-- `change_set` columns and stores `ip_address` as INET. The auditlog package
-- SELECTs/INSERTs description/user_agent/change_set and treats ip_address as
-- TEXT, so on a 012-shaped table every audit read 500s and every write fails
-- silently. This migration brings any existing table up to the expected shape.

ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS description TEXT;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS user_agent  TEXT;
ALTER TABLE audit_logs ADD COLUMN IF NOT EXISTS change_set  JSONB;

-- The app reads ip_address into a *string. If it was created as INET, convert
-- it to TEXT so pgx scans it cleanly and the INSERT (TEXT param) matches.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'audit_logs'
          AND column_name = 'ip_address'
          AND data_type = 'inet'
    ) THEN
        ALTER TABLE audit_logs ALTER COLUMN ip_address TYPE TEXT USING ip_address::TEXT;
    END IF;
END $$;

-- Carry over any legacy data from the old `metadata` column into change_set.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'audit_logs' AND column_name = 'metadata'
    ) THEN
        UPDATE audit_logs
           SET change_set = metadata
         WHERE change_set IS NULL AND metadata IS NOT NULL;
    END IF;
END $$;
