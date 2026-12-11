-- 059_visitor_identity.down.sql
-- Reverses 059.
--
-- ⚠⚠ HIGHLY DESTRUCTIVE. Do not run this to "undo a deploy" -- roll back the binary
-- instead. The schema here is additive and harmless when unused.
--
-- What is lost and cannot be rebuilt:
--   visitors        -- the anonymous-visitor ledger. Every returning-visitor and
--                      cross-session link is discarded. Rebuilding is impossible: it
--                      accumulates from live traffic over time.
--   identities      -- the deterministic identity graph (email/external-id -> customer).
--                      Backfilled identities could be re-derived from customers, but any
--                      identity learned from a tracking-script identify() call is gone.
--   customer_merges -- the audit trail of merged duplicate customers. Losing this makes
--                      a past merge unexplainable and unreviewable.
--
-- Multi-touch attribution degrades to single-touch after this, because paths are
-- reconstructed through visitors.
--
-- publishable_key / allowed_hostnames on workspaces are intentionally LEFT IN PLACE:
-- they were added in migration 030, long before this work, and 059 only started using
-- them. Dropping them here would revert someone else's migration.

DROP TABLE IF EXISTS customer_merges;
DROP TABLE IF EXISTS identities;
DROP TABLE IF EXISTS visitors;
