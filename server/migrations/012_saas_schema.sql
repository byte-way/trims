-- migrations/012_saas_schema.sql
-- Full SaaS schema: workspace model, link v2, analytics, ML insights,
-- auth sessions, audit logs, billing, and production hardening.
--
-- Covers everything from the Part 0B spec plus all hardening fixes.
-- Safe to run inside a transaction (no CONCURRENTLY indexes).
-- On a live DB with large tables swap CREATE INDEX for CREATE INDEX CONCURRENTLY
-- and run outside a transaction.

-- ─────────────────────────────────────────────────────────────────────────────
-- 0. EXTENSIONS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;

-- ─────────────────────────────────────────────────────────────────────────────
-- 1. USERS — spec columns + relax google_id for password-only accounts
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS password_hash TEXT,
    ADD COLUMN IF NOT EXISTS totp_secret   TEXT,
    ADD COLUMN IF NOT EXISTS totp_enabled  BOOLEAN NOT NULL DEFAULT FALSE;

-- avatar_url exists in 001 on some deployments; guard it
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS avatar_url TEXT;

-- 001 created google_id NOT NULL; relax for password-only users
ALTER TABLE users
    ALTER COLUMN google_id DROP NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 2. WORKSPACES — extend the minimal 011 table to the full spec
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS logo_url                TEXT,
    ADD COLUMN IF NOT EXISTS favicon_url             TEXT,
    ADD COLUMN IF NOT EXISTS brand_color             TEXT        NOT NULL DEFAULT '#0A0A0A',
    ADD COLUMN IF NOT EXISTS white_label             BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS custom_dashboard_domain TEXT,
    ADD COLUMN IF NOT EXISTS custom_email_domain     TEXT,
    ADD COLUMN IF NOT EXISTS owner_id                UUID        REFERENCES users(id),
    ADD COLUMN IF NOT EXISTS parent_workspace_id     UUID        REFERENCES workspaces(id),
    ADD COLUMN IF NOT EXISTS deleted_at              TIMESTAMPTZ;

-- Migrate legacy "logo" TEXT column → logo_url, then drop it
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name   = 'workspaces'
          AND column_name  = 'logo'
    ) THEN
        UPDATE workspaces SET logo_url = logo WHERE logo_url IS NULL AND logo IS NOT NULL;
        ALTER TABLE workspaces DROP COLUMN logo;
    END IF;
END $$;

-- Backfill owner_id from legacy user_id TEXT column
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name   = 'workspaces'
          AND column_name  = 'user_id'
    ) THEN
        UPDATE workspaces w
        SET    owner_id = u.id
        FROM   users u
        WHERE  u.id::text = w.user_id
          AND  w.owner_id IS NULL;
    END IF;
END $$;

-- Validate owner_id completeness BEFORE enforcing NOT NULL
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM workspaces WHERE owner_id IS NULL) THEN
        RAISE EXCEPTION
            'Cannot enforce owner_id NOT NULL: % workspace(s) have no owner. '
            'Resolve them before re-running this migration.',
            (SELECT COUNT(*) FROM workspaces WHERE owner_id IS NULL);
    END IF;
END $$;

ALTER TABLE workspaces
    ALTER COLUMN owner_id SET NOT NULL;

-- Drop the legacy TEXT column
ALTER TABLE workspaces
    DROP COLUMN IF EXISTS user_id;

-- Promote slug to globally unique (011 had UNIQUE(user_id, slug))
DO $$
BEGIN
    IF EXISTS (
        SELECT slug FROM workspaces GROUP BY slug HAVING COUNT(*) > 1
    ) THEN
        RAISE EXCEPTION
            'Duplicate workspace slugs exist — resolve them before running this migration.';
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'workspaces_slug_key'
    ) THEN
        ALTER TABLE workspaces DROP CONSTRAINT IF EXISTS workspaces_user_id_slug_key;
        ALTER TABLE workspaces ADD CONSTRAINT workspaces_slug_key UNIQUE (slug);
    END IF;
END $$;

-- Slug format: lowercase letters, digits, hyphens only
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'workspaces_slug_format_chk'
    ) THEN
        IF EXISTS (SELECT 1 FROM workspaces WHERE slug !~ '^[a-z0-9-]+$') THEN
            RAISE EXCEPTION
                'Invalid workspace slugs exist — normalise them before running this migration.';
        END IF;
        ALTER TABLE workspaces
            ADD CONSTRAINT workspaces_slug_format_chk CHECK (slug ~ '^[a-z0-9-]+$');
    END IF;
END $$;

-- Plan CHECK
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'workspaces_plan_chk'
    ) THEN
        ALTER TABLE workspaces
            ADD CONSTRAINT workspaces_plan_chk
            CHECK (plan IN ('free','basic','pro','intermediate','advanced'));
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_workspaces_owner_active
    ON workspaces(owner_id, created_at DESC)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS idx_workspaces_deleted_at
    ON workspaces(deleted_at)
    WHERE deleted_at IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 3. WORKSPACE_MEMBERS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS workspace_members (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id      UUID        NOT NULL REFERENCES users(id)      ON DELETE CASCADE,
    role         TEXT        NOT NULL CHECK (role IN ('owner','admin','editor','viewer','client')),
    invited_by   UUID        REFERENCES users(id),
    joined_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, user_id)
);

CREATE INDEX IF NOT EXISTS idx_workspace_members_workspace ON workspace_members(workspace_id);
CREATE INDEX IF NOT EXISTS idx_workspace_members_user      ON workspace_members(user_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 4. DOMAINS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS domains (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    domain       TEXT        UNIQUE NOT NULL,
    verified     BOOLEAN     NOT NULL DEFAULT FALSE,
    ssl_status   TEXT        NOT NULL DEFAULT 'pending'
                             CHECK (ssl_status IN ('pending','active','failed','disabled')),
    is_default   BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_domains_workspace  ON domains(workspace_id);
CREATE INDEX IF NOT EXISTS idx_domains_domain     ON domains(domain);
CREATE INDEX IF NOT EXISTS idx_domains_deleted_at ON domains(deleted_at) WHERE deleted_at IS NOT NULL;

-- Active-row partial index for domain management queries
CREATE INDEX IF NOT EXISTS idx_domains_workspace_active
    ON domains(workspace_id, created_at DESC)
    WHERE deleted_at IS NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 5. FOLDERS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS folders (
    id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name             TEXT        NOT NULL,
    parent_folder_id UUID        REFERENCES folders(id),
    color            TEXT,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_folders_workspace ON folders(workspace_id);

ALTER TABLE folders
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_folders_deleted_at
    ON folders(deleted_at) WHERE deleted_at IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 6. LINKS (v2) — extend existing table with spec columns
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS workspace_id    UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS domain_id       UUID        REFERENCES domains(id),
    ADD COLUMN IF NOT EXISTS alias           TEXT,
    ADD COLUMN IF NOT EXISTS destination_url TEXT,
    ADD COLUMN IF NOT EXISTS og_title        TEXT,
    ADD COLUMN IF NOT EXISTS og_image        TEXT,
    ADD COLUMN IF NOT EXISTS og_description  TEXT,
    ADD COLUMN IF NOT EXISTS folder_id       UUID        REFERENCES folders(id),
    ADD COLUMN IF NOT EXISTS utm_source      TEXT,
    ADD COLUMN IF NOT EXISTS utm_medium      TEXT,
    ADD COLUMN IF NOT EXISTS utm_campaign    TEXT,
    ADD COLUMN IF NOT EXISTS utm_content     TEXT,
    ADD COLUMN IF NOT EXISTS utm_term        TEXT,
    ADD COLUMN IF NOT EXISTS archived        BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS status          TEXT        NOT NULL DEFAULT 'active'
                                             CHECK (status IN ('active','paused','expired')),
    ADD COLUMN IF NOT EXISTS redirect_type   TEXT        NOT NULL DEFAULT 'standard'
                                             CHECK (redirect_type IN ('standard','ab','rotation','conditional')),
    ADD COLUMN IF NOT EXISTS created_by      UUID        REFERENCES users(id);

-- Backfill new columns from legacy equivalents
UPDATE links SET alias           = short_code   WHERE alias           IS NULL AND short_code   IS NOT NULL;
UPDATE links SET destination_url = original_url WHERE destination_url IS NULL AND original_url IS NOT NULL;

-- Partial unique index: (domain_id, alias) only when both are populated
CREATE UNIQUE INDEX IF NOT EXISTS idx_links_domain_alias
    ON links(domain_id, alias)
    WHERE domain_id IS NOT NULL AND alias IS NOT NULL;

-- Ensure short_code index exists for analytics join (created in 001, guard here)
-- Wrapped in DO block to avoid duplicate-index errors on re-run
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_indexes
        WHERE schemaname = current_schema()
          AND indexname  = 'idx_links_short_code'
    ) THEN
        CREATE UNIQUE INDEX idx_links_short_code ON links(short_code);
    END IF;
END $$;

-- Workspace-scoped query indexes
CREATE INDEX IF NOT EXISTS idx_links_workspace_created
    ON links(workspace_id, created_at DESC) WHERE workspace_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_links_workspace_status
    ON links(workspace_id, status) WHERE workspace_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_links_folder
    ON links(folder_id) WHERE folder_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_links_alias
    ON links(alias) WHERE alias IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_links_deleted_at
    ON links(deleted_at) WHERE deleted_at IS NOT NULL;

-- Active-row partial index: excludes soft-deleted links for fast workspace queries
CREATE INDEX IF NOT EXISTS idx_links_workspace_active
    ON links(workspace_id, created_at DESC)
    WHERE deleted_at IS NULL;

COMMENT ON COLUMN links.workspace_id IS
    'NULL only for pre-workspace legacy links. '
    'All new links must supply workspace_id. '
    'Enforce at the application layer until a backfill migration sets NOT NULL.';

-- ─────────────────────────────────────────────────────────────────────────────
-- 7. LINK_REDIRECT_RULES
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS link_redirect_rules (
    id              UUID    PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id         UUID    NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    rule_type       TEXT    NOT NULL CHECK (rule_type IN ('geo','device','language','time','ab','rotation')),
    condition_key   TEXT,
    condition_value TEXT,
    destination_url TEXT    NOT NULL,
    weight          INTEGER NOT NULL DEFAULT 100 CHECK (weight > 0),
    priority        INTEGER NOT NULL DEFAULT 0,
    active_from     TIMESTAMPTZ,
    active_until    TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_link_redirect_rules_link ON link_redirect_rules(link_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 8. TAGS + LINK_TAGS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS tags (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    color        TEXT NOT NULL DEFAULT '#888888',
    UNIQUE (workspace_id, name)
);

CREATE INDEX IF NOT EXISTS idx_tags_workspace ON tags(workspace_id);

CREATE TABLE IF NOT EXISTS link_tags (
    link_id UUID NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    tag_id  UUID NOT NULL REFERENCES tags(id)  ON DELETE CASCADE,
    PRIMARY KEY (link_id, tag_id)
);

-- ─────────────────────────────────────────────────────────────────────────────
-- 9. QR_CODES
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS qr_codes (
    id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    link_id          UUID        REFERENCES links(id),
    name             TEXT,
    qr_type          TEXT        NOT NULL DEFAULT 'dynamic' CHECK (qr_type IN ('dynamic','static')),
    destination_url  TEXT,
    dot_style        TEXT        NOT NULL DEFAULT 'square',
    eye_style        TEXT        NOT NULL DEFAULT 'square',
    foreground_color TEXT        NOT NULL DEFAULT '#000000',
    background_color TEXT        NOT NULL DEFAULT '#FFFFFF',
    logo_url         TEXT,
    expires_at       TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_qr_codes_workspace ON qr_codes(workspace_id);
CREATE INDEX IF NOT EXISTS idx_qr_codes_link      ON qr_codes(link_id) WHERE link_id IS NOT NULL;

ALTER TABLE qr_codes
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_qr_codes_deleted_at
    ON qr_codes(deleted_at) WHERE deleted_at IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 10. CAMPAIGNS + CAMPAIGN_LINKS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS campaigns (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    status       TEXT        NOT NULL DEFAULT 'active'
                             CHECK (status IN ('active','paused','ended','scheduled')),
    utm_source   TEXT,
    utm_medium   TEXT,
    utm_campaign TEXT,
    start_date   DATE,
    end_date     DATE,
    created_by   UUID        REFERENCES users(id),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_campaigns_workspace  ON campaigns(workspace_id);
CREATE INDEX IF NOT EXISTS idx_campaigns_deleted_at ON campaigns(deleted_at) WHERE deleted_at IS NOT NULL;

-- Active-row partial index for campaign dashboard queries
CREATE INDEX IF NOT EXISTS idx_campaigns_workspace_active
    ON campaigns(workspace_id, created_at DESC)
    WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS campaign_links (
    campaign_id UUID NOT NULL REFERENCES campaigns(id) ON DELETE CASCADE,
    link_id     UUID NOT NULL REFERENCES links(id)     ON DELETE CASCADE,
    PRIMARY KEY (campaign_id, link_id)
);

-- ─────────────────────────────────────────────────────────────────────────────
-- 11. PIXELS + LINK_PIXELS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS pixels (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT,
    pixel_type   TEXT        NOT NULL CHECK (pixel_type IN ('meta','google_ads','tiktok','linkedin','custom')),
    pixel_id     TEXT        NOT NULL,
    event_name   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_pixels_workspace ON pixels(workspace_id);

ALTER TABLE pixels
    ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_pixels_deleted_at
    ON pixels(deleted_at) WHERE deleted_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS link_pixels (
    link_id  UUID NOT NULL REFERENCES links(id)  ON DELETE CASCADE,
    pixel_id UUID NOT NULL REFERENCES pixels(id) ON DELETE CASCADE,
    PRIMARY KEY (link_id, pixel_id)
);

-- ─────────────────────────────────────────────────────────────────────────────
-- 12. SESSIONS (auth sessions — distinct from analytics sessions)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS sessions (
    id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id        UUID        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash     TEXT        UNIQUE NOT NULL,
    ip_address     INET,
    user_agent     TEXT,
    last_active_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at     TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '30 days'),
    revoked_at     TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_sessions_user_active
    ON sessions(user_id, expires_at DESC)
    WHERE revoked_at IS NULL;

-- Validate that expires_at is always after created_at
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'sessions_expiry_chk'
    ) THEN
        ALTER TABLE sessions
            ADD CONSTRAINT sessions_expiry_chk
            CHECK (expires_at > created_at);
    END IF;
END $$;

-- ─────────────────────────────────────────────────────────────────────────────
-- 13. AUDIT_LOGS
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS audit_logs (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id       UUID        REFERENCES users(id),
    action        TEXT        NOT NULL,
    resource_type TEXT,
    resource_id   TEXT,
    metadata      JSONB,
    ip_address    INET,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_workspace_created
    ON audit_logs(workspace_id, created_at DESC) WHERE workspace_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_audit_logs_user_created
    ON audit_logs(user_id, created_at DESC) WHERE user_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_audit_logs_resource
    ON audit_logs(resource_type, resource_id) WHERE resource_type IS NOT NULL;

-- ─────────────────────────────────────────────────────────────────────────────
-- 14. INVITATIONS — citext email for case-insensitive deduplication
-- ─────────────────────────────────────────────────────────────────────────────

-- Validate no duplicate emails exist after lowercase normalisation
-- (only relevant if the table already exists from a partial run)
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.tables WHERE table_name = 'invitations') THEN
        IF EXISTS (
            SELECT lower(email::text)
            FROM   invitations
            GROUP  BY lower(email::text)
            HAVING COUNT(*) > 1
        ) THEN
            RAISE EXCEPTION
                'Duplicate invitation emails exist after lowercase normalisation. '
                'Resolve them before re-running this migration.';
        END IF;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS invitations (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    email        CITEXT      NOT NULL,
    role         TEXT        NOT NULL CHECK (role IN ('owner','admin','editor','viewer','client')),
    token        TEXT        UNIQUE NOT NULL,
    invited_by   UUID        REFERENCES users(id),
    accepted_at  TIMESTAMPTZ,
    expires_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_invitations_workspace ON invitations(workspace_id);
CREATE INDEX IF NOT EXISTS idx_invitations_token     ON invitations(token);

-- ─────────────────────────────────────────────────────────────────────────────
-- 15. SUBSCRIPTIONS (workspace-level)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS subscriptions (
    id                     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id           UUID        UNIQUE REFERENCES workspaces(id),
    stripe_customer_id     TEXT,
    stripe_subscription_id TEXT,
    plan                   TEXT        NOT NULL CHECK (plan IN ('free','basic','pro','intermediate','advanced')),
    status                 TEXT        NOT NULL DEFAULT 'active'
                                       CHECK (status IN ('active','trialing','past_due','canceled','expired')),
    current_period_end     TIMESTAMPTZ,
    cancel_at_period_end   BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_subscriptions_workspace ON subscriptions(workspace_id);

-- ─────────────────────────────────────────────────────────────────────────────
-- 16. VISITOR_COHORTS — ensure table exists (analytics jobs may have created it)
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS visitor_cohorts (
    id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code        TEXT        NOT NULL,
    cohort_date       DATE        NOT NULL,
    week_offset       INT         NOT NULL CHECK (week_offset >= 0),
    retained_visitors INT         NOT NULL DEFAULT 0 CHECK (retained_visitors >= 0),
    total_in_cohort   INT         NOT NULL DEFAULT 0 CHECK (total_in_cohort >= 0),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (short_code, cohort_date, week_offset)
);

CREATE INDEX IF NOT EXISTS idx_visitor_cohorts_short_code
    ON visitor_cohorts(short_code, cohort_date DESC);

-- ─────────────────────────────────────────────────────────────────────────────
-- 17. ML_INSIGHTS
--     Persists output of: LinearRegression, DetectAnomalies, Forecast,
--     ComputeDecay, KMeansSegment, ComputePatterns, ClassifyDarkSocialSources.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS ml_insights (
    id          UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code  TEXT        NOT NULL UNIQUE,
    computed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- LinearRegression (TrendResult)
    trend_slope      DOUBLE PRECISION,
    trend_intercept  DOUBLE PRECISION,
    trend_r2         DOUBLE PRECISION,
    trend_p_value    DOUBLE PRECISION,
    trend_direction  TEXT,
    trend_growth_pct DOUBLE PRECISION,

    -- DetectAnomalies (AnomalyResult)
    anomaly_score   DOUBLE PRECISION,
    anomaly_count   INT,
    anomaly_rate    DOUBLE PRECISION,
    anomaly_indices JSONB,           -- []int

    -- Forecast / Holt-Winters (ForecastResult)
    forecast_predicted  JSONB,       -- []float64
    forecast_upper      JSONB,       -- []float64
    forecast_lower      JSONB,       -- []float64
    forecast_confidence DOUBLE PRECISION,

    -- ComputeDecay (DecayResult)
    decay_half_life_days DOUBLE PRECISION,
    decay_rate           DOUBLE PRECISION,
    decay_peak_day       INT,

    -- KMeansSegment (SegmentResult)
    segments JSONB,                  -- []Segment {label, count, pct, centroid}

    -- ComputePatterns (PatternResult)
    peak_hour         INT,
    best_day_of_week  INT,
    worst_day_of_week INT,
    weekend_boost_pct DOUBLE PRECISION,
    hourly_dist       JSONB,         -- [24]float64
    daily_dist        JSONB,         -- [7]float64

    -- ClassifyDarkSocialSources (DarkSocialBreakdown)
    dark_social_total     INT,
    dark_social_breakdown JSONB      -- map[string]int source→count
);

CREATE INDEX IF NOT EXISTS idx_ml_insights_short_code  ON ml_insights(short_code);
CREATE INDEX IF NOT EXISTS idx_ml_insights_computed_at ON ml_insights(computed_at DESC);

-- ─────────────────────────────────────────────────────────────────────────────
-- 18. DAILY_LINK_STATS — Postgres view mirroring the ClickHouse spec
--     workspace_id comes directly from links; NULL is allowed for legacy rows.
--     No random-workspace fallback — that would leak cross-tenant data.
-- ─────────────────────────────────────────────────────────────────────────────

CREATE OR REPLACE VIEW daily_link_stats AS
SELECT
    l.id           AS link_id,
    l.workspace_id AS workspace_id,
    r.day_date     AS date,
    r.total_clicks,
    r.human_clicks AS unique_clicks,
    r.bot_clicks,
    r.human_clicks AS human_clicks
FROM analytics_rollups_daily r
JOIN links l ON l.short_code = r.short_code;

-- ─────────────────────────────────────────────────────────────────────────────
-- 19. UPDATED_AT trigger — one function, attached to every table that needs it
-- ─────────────────────────────────────────────────────────────────────────────

CREATE OR REPLACE FUNCTION set_updated_at()
RETURNS TRIGGER
LANGUAGE plpgsql
SECURITY INVOKER
SET search_path = public
AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$;

DO $$
DECLARE
    tbl TEXT;
BEGIN
    FOREACH tbl IN ARRAY ARRAY[
        'workspaces',
        'workspace_members',
        'domains',
        'folders',
        'campaigns',
        'pixels',
        'subscriptions',
        'ml_insights',
        'visitor_cohorts'
    ] LOOP
        IF NOT EXISTS (
            SELECT 1 FROM pg_trigger
            WHERE tgname  = 'trg_set_updated_at_' || tbl
              AND tgrelid = tbl::regclass
        ) THEN
            EXECUTE format(
                'CREATE TRIGGER trg_set_updated_at_%I
                 BEFORE UPDATE ON %I
                 FOR EACH ROW EXECUTE FUNCTION set_updated_at()',
                tbl, tbl
            );
        END IF;
    END LOOP;
END $$;

-- ─────────────────────────────────────────────────────────────────────────────
-- 20. ANALYZE — update planner statistics for all new/modified tables
--     Runs after all DDL so the query planner has accurate stats immediately.
-- ─────────────────────────────────────────────────────────────────────────────

ANALYZE workspaces;
ANALYZE workspace_members;
ANALYZE domains;
ANALYZE folders;
ANALYZE links;
ANALYZE campaigns;
ANALYZE pixels;
ANALYZE qr_codes;
ANALYZE sessions;
ANALYZE invitations;
ANALYZE subscriptions;
ANALYZE audit_logs;
ANALYZE ml_insights;
ANALYZE visitor_cohorts;
