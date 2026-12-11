-- migrations/026_missing_indexes.sql
-- Part 26 — Missing indexes for performance optimization

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. LINKS — improve query performance for user lookups
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_links_user_created
    ON links(user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_links_short_code
    ON links(short_code) WHERE expires_at IS NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. ANALYTICS_EVENTS — optimize time-series queries
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_analytics_events_short_code_created
    ON analytics_events(short_code, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_analytics_events_created_at
    ON analytics_events(created_at DESC);

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. WORKSPACES — improve owner and plan lookups
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_workspaces_owner
    ON workspaces(owner_id);

CREATE INDEX IF NOT EXISTS idx_workspaces_plan
    ON workspaces(plan);

-- ─────────────────────────────────────────────────────────────────────────────
-- 4. SUBSCRIPTIONS — optimize customer and subscription lookups
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_subscriptions_customer
    ON subscriptions(stripe_customer_id);

CREATE INDEX IF NOT EXISTS idx_subscriptions_subscription
    ON subscriptions(stripe_subscription_id);

CREATE INDEX IF NOT EXISTS idx_subscriptions_workspace
    ON subscriptions(workspace_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 5. NOTIFICATIONS — optimize user notification queries
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_notifications_user_created
    ON notifications(user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_notifications_read
    ON notifications(user_id, read_at) WHERE read_at IS NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 6. WORKSPACE_MEMBERS — improve member lookup performance
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_workspace_members_workspace
    ON workspace_members(workspace_id);

CREATE INDEX IF NOT EXISTS idx_workspace_members_user
    ON workspace_members(user_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 7. SESSIONS — optimize session cleanup and user session lookups
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_sessions_user_expires
    ON sessions(user_id, expires_at);

CREATE INDEX IF NOT EXISTS idx_sessions_expires
    ON sessions(expires_at);

-- ─────────────────────────────────────────────────────────────────────────────
-- 8. LINK_AB_VARIANTS — improve A/B testing variant queries
-- ─────────────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_link_ab_variants_link
    ON link_ab_variants(link_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 9. ANALYZE indexed tables
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE links;
ANALYZE analytics_events;
ANALYZE workspaces;
ANALYZE subscriptions;
ANALYZE notifications;
ANALYZE workspace_members;
ANALYZE sessions;
ANALYZE link_ab_variants;
