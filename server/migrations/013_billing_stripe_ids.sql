-- migrations/013_billing_stripe_ids.sql
-- Adds a fast lookup index on stripe_customer_id (used by the webhook handler
-- to resolve workspace from Stripe customer) and a stripe_price_id column to
-- track which Stripe price the workspace is currently subscribed to.
-- Safe to run inside a transaction.

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. Index on stripe_customer_id for fast webhook lookups
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_subscriptions_stripe_customer
    ON subscriptions(stripe_customer_id)
    WHERE stripe_customer_id IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. Track the active Stripe price ID for the subscription
--    Needed for upgrade/downgrade detection in the webhook handler.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS stripe_price_id TEXT;

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. Update planner statistics
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE subscriptions;
