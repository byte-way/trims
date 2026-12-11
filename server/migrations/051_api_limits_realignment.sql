-- Bring the plans table in line with the enforced API limits, and record the
-- session-API budget alongside them.
--
-- Why this exists: internal/saas is the enforcement source of truth and never
-- SELECTs this table, but the pricing surface and admin tooling read it. After
-- migration 048 the two agreed. They no longer do, because the published limits
-- turned out to be wrong in two directions at once:
--
--   * src/app/docs/page.tsx advertised Pro at 1,200 requests/minute while the
--     code enforced 30 — a customer building to the documented figure was
--     throttled at 2.5% of it. Pro is now 600/min, which is a usable rate for
--     batch work rather than one request every two seconds.
--   * The monthly quota was never published at all, so it was a cliff customers
--     discovered through 429s. It is now in the docs next to the rate.
--
-- session_rate_per_minute is new. It bounds the app's OWN authenticated API
-- (/api/*), which is not the metered developer allowance and must never be
-- confused with it — the dashboard is a heavy legitimate consumer of those
-- endpoints. Before this, a signed-in user got 1,800 requests a minute there,
-- more than any paid API tier, which made the whole API price ladder bypassable
-- by scripting the cookie endpoints with a session.

ALTER TABLE plans
  ADD COLUMN IF NOT EXISTS session_rate_per_minute INTEGER NOT NULL DEFAULT 120;

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'plans_session_rate_per_minute_check') THEN
    ALTER TABLE plans ADD CONSTRAINT plans_session_rate_per_minute_check
      CHECK (session_rate_per_minute > 0);
  END IF;
END $$;

-- Keep these in step with planFromName in internal/saas/service.go and the
-- published table in src/app/docs/page.tsx. Three places is two too many, but
-- silently disagreeing is worse than duplicated.
UPDATE plans SET api_requests_per_month =    1000, api_rate_per_minute =   10, session_rate_per_minute =  120 WHERE name IN ('free', 'starter', 'basic');
UPDATE plans SET api_requests_per_month =  100000, api_rate_per_minute =  600, session_rate_per_minute =  600 WHERE name = 'pro';
UPDATE plans SET api_requests_per_month =  500000, api_rate_per_minute = 1500, session_rate_per_minute =  900 WHERE name = 'intermediate';
UPDATE plans SET api_requests_per_month = 2000000, api_rate_per_minute = 3000, session_rate_per_minute = 1200 WHERE name = 'advanced';
