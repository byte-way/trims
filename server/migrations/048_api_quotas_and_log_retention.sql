-- ─────────────────────────────────────────────────────────────────────────────
-- 048. Developer-API quotas + api_logs retention
--
-- Adds the two limits every paid tier needs and a durable place to keep monthly
-- usage. Redis is the hot path; this table is the source of truth that survives
-- an eviction or restart.
--
-- Ladder (monthly requests / per-minute burst):
--     basic (free)   1 000 /  10   -- grace only: API access itself is Pro+, but
--                                     an existing token keeps working after a
--                                     downgrade, so it degrades instead of
--                                     breaking outright.
--     pro   ($9)    50 000 /  30
--     intermediate  150 000 / 120
--     advanced      750 000 / 300
--
-- The monthly quota is the real ceiling; the per-minute limit exists so a single
-- caller cannot spend a month's allowance in one burst.
-- ─────────────────────────────────────────────────────────────────────────────

-- IMPORTANT: enforcement reads saas.planFromName(), not this table — same as
-- every other plan capability here (GetUserPlan maps a subscription's plan NAME
-- to a hardcoded Plan struct and never SELECTs these columns). These rows exist
-- so the pricing page and admin tooling have one queryable place to read.
-- Changing a limit means editing BOTH planFromName and the UPDATEs below.
ALTER TABLE plans
    ADD COLUMN IF NOT EXISTS api_requests_per_month INTEGER NOT NULL DEFAULT 1000,
    ADD COLUMN IF NOT EXISTS api_rate_per_minute    INTEGER NOT NULL DEFAULT 10;

-- Non-negative; 0 means "no API allowance" rather than unlimited, so a missing
-- value can never be mistaken for unmetered access.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plans_api_requests_per_month_check') THEN
        ALTER TABLE plans ADD CONSTRAINT plans_api_requests_per_month_check
            CHECK (api_requests_per_month >= 0);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plans_api_rate_per_minute_check') THEN
        ALTER TABLE plans ADD CONSTRAINT plans_api_rate_per_minute_check
            CHECK (api_rate_per_minute >= 0);
    END IF;
END $$;

-- 'free' and 'starter' are legacy rows seeded by 008. planFromName has no case
-- for either, so both resolve to defaultFreePlan() — spelled out here rather
-- than left to the column default, so the table cannot silently drift from the
-- code if that default ever changes. ('starter' is already dead: it is not in
-- the workspaces.plan CHECK constraint.)
UPDATE plans SET api_requests_per_month = 1000, api_rate_per_minute = 10 WHERE name IN ('free', 'starter', 'basic');
UPDATE plans SET api_requests_per_month =  50000, api_rate_per_minute =  30 WHERE name = 'pro';
UPDATE plans SET api_requests_per_month = 150000, api_rate_per_minute = 120 WHERE name = 'intermediate';
UPDATE plans SET api_requests_per_month = 750000, api_rate_per_minute = 300 WHERE name = 'advanced';

-- ─── Durable monthly usage ───────────────────────────────────────────────────
-- One row per workspace per UTC month. Redis holds the live counter and flushes
-- here periodically; on a Redis restart the counter reseeds from this table so a
-- customer cannot get a fresh allowance by knocking out the cache.
CREATE TABLE IF NOT EXISTS api_usage_monthly (
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    period_start DATE        NOT NULL,
    requests     BIGINT      NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, period_start)
);
CREATE INDEX IF NOT EXISTS idx_api_usage_monthly_period
    ON api_usage_monthly(period_start DESC);

-- ─── api_logs retention ──────────────────────────────────────────────────────
-- Every public-API call wrote a row here with the full response body as JSONB
-- and nothing ever deleted them, so the table grew without bound and scaled with
-- success. The pruner needs this index to delete by age cheaply; bodies are no
-- longer stored by default (see API_LOG_BODIES).
CREATE INDEX IF NOT EXISTS idx_api_logs_created_at ON api_logs(created_at);

-- Reclaim what has already accumulated: drop bodies from anything older than a
-- day. Cheap on a small table and immediately frees the bulk of the bytes.
UPDATE api_logs
   SET request_body = NULL, response_body = NULL
 WHERE created_at < NOW() - INTERVAL '1 day'
   AND (request_body IS NOT NULL OR response_body IS NOT NULL);
