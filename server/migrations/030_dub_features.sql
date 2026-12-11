-- ============================================================================
-- Migration 030: Dub-inspired feature parity
-- Adds: Customers, Leads, Sales, Dashboards, Audit logs, Scoped API tokens,
--        OAuth apps, Integrations, Folder permissions, Link enhancements,
--        Webhooks upgrade, Embed tokens, Notification preferences
-- ============================================================================

BEGIN;

-- ─── 1. Customers (conversion tracking) ─────────────────────────────────────
CREATE TABLE IF NOT EXISTS customers (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT,
    email           TEXT,
    avatar          TEXT,
    external_id     TEXT,
    -- Attribution
    link_id         UUID REFERENCES links(id) ON DELETE SET NULL,
    click_id        TEXT,
    clicked_at      TIMESTAMPTZ,
    country         TEXT,
    -- Aggregates
    leads           INT NOT NULL DEFAULT 0,
    sales           INT NOT NULL DEFAULT 0,
    sale_amount     BIGINT NOT NULL DEFAULT 0,   -- cents
    first_sale_at   TIMESTAMPTZ,
    -- Timestamps
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(workspace_id, external_id)
);
CREATE INDEX IF NOT EXISTS idx_customers_workspace_email ON customers(workspace_id, email);
CREATE INDEX IF NOT EXISTS idx_customers_workspace_created ON customers(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_customers_link ON customers(link_id);
CREATE INDEX IF NOT EXISTS idx_customers_workspace_sale ON customers(workspace_id, sale_amount DESC);

-- ─── 2. Lead events ─────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS lead_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    customer_id     UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    link_id         UUID REFERENCES links(id) ON DELETE SET NULL,
    click_id        TEXT,
    event_name      TEXT NOT NULL DEFAULT 'signup',
    metadata        JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_lead_events_workspace ON lead_events(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_lead_events_customer ON lead_events(customer_id);
CREATE INDEX IF NOT EXISTS idx_lead_events_link ON lead_events(link_id);

-- ─── 3. Sale events ─────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS sale_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    customer_id     UUID NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    link_id         UUID REFERENCES links(id) ON DELETE SET NULL,
    click_id        TEXT,
    event_name      TEXT NOT NULL DEFAULT 'purchase',
    amount          BIGINT NOT NULL DEFAULT 0,      -- cents
    currency        TEXT NOT NULL DEFAULT 'usd',
    payment_processor TEXT,                          -- stripe, paypal, etc
    invoice_id      TEXT,
    recurring       BOOLEAN NOT NULL DEFAULT FALSE,
    metadata        JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_sale_events_workspace ON sale_events(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_sale_events_customer ON sale_events(customer_id);
CREATE INDEX IF NOT EXISTS idx_sale_events_link ON sale_events(link_id);

-- ─── 4. Link enhancements (Dub parity) ──────────────────────────────────────
ALTER TABLE links ADD COLUMN IF NOT EXISTS archived       BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE links ADD COLUMN IF NOT EXISTS expired_url    TEXT;          -- redirect when expired
ALTER TABLE links ADD COLUMN IF NOT EXISTS proxy          BOOLEAN NOT NULL DEFAULT FALSE;  -- OG proxy
ALTER TABLE links ADD COLUMN IF NOT EXISTS description    TEXT;          -- OG description
ALTER TABLE links ADD COLUMN IF NOT EXISTS image          TEXT;          -- OG image URL
ALTER TABLE links ADD COLUMN IF NOT EXISTS video          TEXT;          -- OG video URL
ALTER TABLE links ADD COLUMN IF NOT EXISTS rewrite        BOOLEAN NOT NULL DEFAULT FALSE;  -- link cloaking
ALTER TABLE links ADD COLUMN IF NOT EXISTS do_index       BOOLEAN NOT NULL DEFAULT FALSE;  -- SEO indexing
ALTER TABLE links ADD COLUMN IF NOT EXISTS public_stats   BOOLEAN NOT NULL DEFAULT FALSE;  -- public analytics
ALTER TABLE links ADD COLUMN IF NOT EXISTS track_conversion BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE links ADD COLUMN IF NOT EXISTS comments       TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS external_id    TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS tenant_id      TEXT;

-- Per-link UTM fields
ALTER TABLE links ADD COLUMN IF NOT EXISTS utm_source     TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS utm_medium     TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS utm_campaign   TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS utm_term       TEXT;
ALTER TABLE links ADD COLUMN IF NOT EXISTS utm_content    TEXT;

-- Conversion counters on links (like Dub)
ALTER TABLE links ADD COLUMN IF NOT EXISTS leads          INT NOT NULL DEFAULT 0;
ALTER TABLE links ADD COLUMN IF NOT EXISTS sales          INT NOT NULL DEFAULT 0;
ALTER TABLE links ADD COLUMN IF NOT EXISTS sale_amount    BIGINT NOT NULL DEFAULT 0;
ALTER TABLE links ADD COLUMN IF NOT EXISTS last_clicked   TIMESTAMPTZ;
ALTER TABLE links ADD COLUMN IF NOT EXISTS last_lead_at   TIMESTAMPTZ;

-- Indexes for new link fields
CREATE INDEX IF NOT EXISTS idx_links_workspace_archived ON links(workspace_id, archived, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_links_workspace_external ON links(workspace_id, external_id) WHERE external_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_links_workspace_tenant ON links(workspace_id, tenant_id) WHERE tenant_id IS NOT NULL;

-- ─── 6. Dashboards (shareable analytics) ─────────────────────────────────────
CREATE TABLE IF NOT EXISTS dashboards (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    link_id         UUID UNIQUE REFERENCES links(id) ON DELETE CASCADE,
    folder_id       UUID UNIQUE REFERENCES folders(id) ON DELETE CASCADE,
    -- Config
    do_index        BOOLEAN NOT NULL DEFAULT FALSE,
    password        TEXT,
    show_conversions BOOLEAN NOT NULL DEFAULT FALSE,
    -- Timestamps
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_dashboards_workspace ON dashboards(workspace_id);

-- ─── 7. Audit logs ──────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS audit_logs (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    action          TEXT NOT NULL,                       -- e.g. 'link.created', 'member.invited'
    resource_type   TEXT NOT NULL,                       -- e.g. 'link', 'domain', 'member'
    resource_id     TEXT,
    description     TEXT,
    ip_address      TEXT,
    user_agent      TEXT,
    change_set      JSONB,                               -- before/after diff
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_workspace ON audit_logs(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_resource ON audit_logs(resource_type, resource_id);
CREATE INDEX IF NOT EXISTS idx_audit_logs_user ON audit_logs(user_id);

-- ─── 8. Scoped API tokens (developer API) ───────────────────────────────────
CREATE TABLE IF NOT EXISTS api_tokens (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    hashed_key      TEXT NOT NULL UNIQUE,
    partial_key     TEXT NOT NULL,                       -- last 8 chars for display
    scopes          TEXT,                                -- space-separated: 'links.write domains.read'
    expires_at      TIMESTAMPTZ,
    last_used_at    TIMESTAMPTZ,
    installation_id TEXT,                                -- if created by OAuth integration
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_api_tokens_workspace ON api_tokens(workspace_id);
CREATE INDEX IF NOT EXISTS idx_api_tokens_user ON api_tokens(user_id);

-- ─── 9. API request logs ─────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS api_logs (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    api_token_id    UUID REFERENCES api_tokens(id) ON DELETE SET NULL,
    method          TEXT NOT NULL,
    path            TEXT NOT NULL,
    status_code     INT NOT NULL,
    request_body    JSONB,
    response_body   JSONB,
    ip_address      TEXT,
    user_agent      TEXT,
    duration_ms     INT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_api_logs_workspace ON api_logs(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_api_logs_token ON api_logs(api_token_id);

-- ─── 10. OAuth apps (OAuth 2.0 provider) ─────────────────────────────────────
CREATE TABLE IF NOT EXISTS oauth_apps (
    id                  TEXT PRIMARY KEY DEFAULT gen_random_uuid()::TEXT,
    integration_id      TEXT NOT NULL UNIQUE,
    client_id           TEXT NOT NULL UNIQUE,
    hashed_client_secret TEXT NOT NULL,
    partial_client_secret TEXT NOT NULL,
    redirect_uris       JSONB NOT NULL DEFAULT '[]',
    pkce                BOOLEAN NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS oauth_codes (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    client_id           TEXT NOT NULL REFERENCES oauth_apps(client_id) ON DELETE CASCADE,
    user_id             UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id        UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    code                TEXT NOT NULL UNIQUE,
    scopes              TEXT,
    redirect_uri        TEXT NOT NULL,
    code_challenge      TEXT,
    code_challenge_method TEXT,
    expires_at          TIMESTAMPTZ NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_oauth_codes_client ON oauth_codes(client_id);

-- ─── 11. Integrations marketplace ────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS integrations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    name            TEXT NOT NULL,
    slug            TEXT NOT NULL UNIQUE,
    description     TEXT,
    readme          TEXT,
    developer       TEXT NOT NULL,
    website         TEXT NOT NULL,
    logo            TEXT,
    screenshots     JSONB,
    verified        BOOLEAN NOT NULL DEFAULT FALSE,
    install_url     TEXT,
    guide_url       TEXT,
    category        TEXT,
    coming_soon     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_integrations_workspace ON integrations(workspace_id);
CREATE INDEX IF NOT EXISTS idx_integrations_category ON integrations(category);

CREATE TABLE IF NOT EXISTS installed_integrations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    integration_id  UUID NOT NULL REFERENCES integrations(id) ON DELETE CASCADE,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    credentials     JSONB,
    settings        JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(user_id, integration_id, workspace_id)
);
CREATE INDEX IF NOT EXISTS idx_installed_integrations_workspace ON installed_integrations(workspace_id);

-- ─── 12. Folder users & permissions (Dub folder roles) ──────────────────────
ALTER TABLE folders ADD COLUMN IF NOT EXISTS type          TEXT NOT NULL DEFAULT 'default'; -- default, mega
ALTER TABLE folders ADD COLUMN IF NOT EXISTS access_level  TEXT;                            -- read, write
ALTER TABLE folders ADD COLUMN IF NOT EXISTS description   TEXT;

CREATE TABLE IF NOT EXISTS folder_users (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    folder_id   UUID NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role        TEXT,                                   -- owner, editor, viewer
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(folder_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_folder_users_user ON folder_users(user_id);

CREATE TABLE IF NOT EXISTS folder_access_requests (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    folder_id   UUID NOT NULL REFERENCES folders(id) ON DELETE CASCADE,
    user_id     UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status      TEXT NOT NULL DEFAULT 'pending',    -- pending, approved, denied
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(folder_id, user_id)
);

-- ─── 13. Domain enhancements ─────────────────────────────────────────────────
ALTER TABLE domains ADD COLUMN IF NOT EXISTS logo               TEXT;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS link_retention_days INT;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS apple_app_site_association JSONB;
ALTER TABLE domains ADD COLUMN IF NOT EXISTS asset_links        JSONB;

-- ─── 14. Embed tokens ───────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS embed_tokens (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    hashed_token    TEXT NOT NULL UNIQUE,
    partial_token   TEXT NOT NULL,
    scopes          TEXT,                                -- what the embed can show
    expires_at      TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_embed_tokens_workspace ON embed_tokens(workspace_id);

-- ─── 15. Workspace enhancements ─────────────────────────────────────────────
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS store                 JSONB;

-- Granular usage limits
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS domains_limit         INT NOT NULL DEFAULT 3;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS tags_limit            INT NOT NULL DEFAULT 25;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS folders_limit         INT NOT NULL DEFAULT 10;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS users_limit           INT NOT NULL DEFAULT 5;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS ai_usage              INT NOT NULL DEFAULT 0;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS ai_limit              INT NOT NULL DEFAULT 50;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS total_links           INT NOT NULL DEFAULT 0;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS total_clicks          INT NOT NULL DEFAULT 0;

-- ─── 16. Workspace member preferences ────────────────────────────────────────
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS notification_preferences JSONB;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS workspace_preferences    JSONB;
ALTER TABLE workspace_members ADD COLUMN IF NOT EXISTS default_folder_id        TEXT;

-- ─── 17. Notification preferences ────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS notification_preferences (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    -- Channels
    link_created    BOOLEAN NOT NULL DEFAULT TRUE,
    link_clicked    BOOLEAN NOT NULL DEFAULT FALSE,
    lead_created    BOOLEAN NOT NULL DEFAULT TRUE,
    sale_created    BOOLEAN NOT NULL DEFAULT TRUE,
    domain_verified BOOLEAN NOT NULL DEFAULT TRUE,
    member_invited  BOOLEAN NOT NULL DEFAULT TRUE,
    weekly_summary  BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(user_id, workspace_id)
);

-- ─── 18. ClickHouse tables for conversion events ────────────────────────────
-- NOTE: These would be run on ClickHouse, not PostgreSQL.
-- Included here as comments for reference; the Go backend will CREATE them at startup.

-- CREATE TABLE IF NOT EXISTS trims.lead_events_ch (
--     event_id    String,
--     workspace_id String,
--     customer_id String,
--     link_id     String,
--     click_id    String,
--     event_name  String,
--     country     String,
--     timestamp   DateTime64(3, 'UTC')
-- ) ENGINE = MergeTree()
-- PARTITION BY toYYYYMM(timestamp)
-- ORDER BY (workspace_id, timestamp);

-- CREATE TABLE IF NOT EXISTS trims.sale_events_ch (
--     event_id    String,
--     workspace_id String,
--     customer_id String,
--     link_id     String,
--     click_id    String,
--     event_name  String,
--     amount      Int64,
--     currency    String,
--     country     String,
--     timestamp   DateTime64(3, 'UTC')
-- ) ENGINE = MergeTree()
-- PARTITION BY toYYYYMM(timestamp)
-- ORDER BY (workspace_id, timestamp);

-- ─── 19. Workflows (event-driven automation) ─────────────────────────────────
CREATE TABLE IF NOT EXISTS workflows (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    description     TEXT,
    trigger         TEXT NOT NULL,        -- e.g. link.created, sale.created
    action          TEXT NOT NULL,         -- e.g. send_webhook, archive_link
    conditions      JSONB,                -- optional filter conditions
    action_data     JSONB,                -- action-specific config (URL, channel, etc.)
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_workflows_workspace ON workflows(workspace_id);
CREATE INDEX IF NOT EXISTS idx_workflows_trigger ON workflows(workspace_id, trigger) WHERE enabled = TRUE;

-- ─── 19a. Domain-level expired URL and custom 404 (Dub-inspired) ───────────
ALTER TABLE domains ADD COLUMN IF NOT EXISTS expired_url      TEXT;  -- redirect when any link on this domain expires
ALTER TABLE domains ADD COLUMN IF NOT EXISTS not_found_url    TEXT;  -- redirect for unknown short codes (custom 404)
ALTER TABLE domains ADD COLUMN IF NOT EXISTS placeholder      BOOLEAN NOT NULL DEFAULT FALSE;  -- true = domain is a placeholder, links not shown
ALTER TABLE domains ADD COLUMN IF NOT EXISTS archived         BOOLEAN NOT NULL DEFAULT FALSE;

-- ─── 19b. Postback configurations (server-to-server callbacks) ─────────────
CREATE TABLE IF NOT EXISTS postback_configs (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    url           TEXT NOT NULL,
    event_type    TEXT NOT NULL,            -- lead, sale, click
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_postback_configs_ws ON postback_configs(workspace_id, event_type) WHERE enabled = TRUE;

CREATE TABLE IF NOT EXISTS postback_events (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID NOT NULL,
    config_id     UUID REFERENCES postback_configs(id) ON DELETE SET NULL,
    event_type    TEXT NOT NULL,
    payload       JSONB,
    status_code   INT NOT NULL DEFAULT 0,
    error_message TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_postback_events_ws ON postback_events(workspace_id, created_at DESC);

-- ─── 20a. Workspace settings enhancements (Dub-inspired) ────────────────────
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS invite_code       TEXT UNIQUE;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS publishable_key   TEXT UNIQUE;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS allowed_hostnames TEXT[];       -- array of allowed referrer hostnames
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS conversion_enabled BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS webhooks_enabled  BOOLEAN NOT NULL DEFAULT FALSE;

-- ─── 20b. Webhook configs & delivery log ────────────────────────────────────
-- NOTE: webhook_configs is created by migration 003 with the legacy
-- (user_id, endpoint_url, active) shape. Evolve it additively so the new
-- Dub-style (workspace_id, url, enabled) code path works while keeping the
-- legacy code path functional. This block is idempotent and safe to re-run.
CREATE TABLE IF NOT EXISTS webhook_configs (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    url           TEXT,
    secret        TEXT NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    events        TEXT[] NOT NULL DEFAULT '{}',
    failure_count INT NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Backfill the new columns when the table was created by an earlier migration.
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS workspace_id  UUID REFERENCES workspaces(id) ON DELETE CASCADE;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS url           TEXT;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS enabled       BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS failure_count INT NOT NULL DEFAULT 0;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Relax legacy NOT NULL constraints so new inserts (which only set
-- workspace_id/url, not user_id/endpoint_url) succeed.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_configs' AND column_name = 'user_id' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_configs ALTER COLUMN user_id DROP NOT NULL';
    END IF;
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_configs' AND column_name = 'endpoint_url' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_configs ALTER COLUMN endpoint_url DROP NOT NULL';
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS idx_webhook_configs_ws ON webhook_configs(workspace_id);

-- Enhance webhook_configs with Dub-like fields
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS receiver           TEXT NOT NULL DEFAULT 'user';
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS consecutive_failures INT NOT NULL DEFAULT 0;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS last_failed_at     TIMESTAMPTZ;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS disabled_at        TIMESTAMPTZ;
ALTER TABLE webhook_configs ADD COLUMN IF NOT EXISTS installation_id    TEXT;

CREATE TABLE IF NOT EXISTS webhook_deliveries (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID,
    url           TEXT,
    event_type    TEXT,
    status_code   INT NOT NULL DEFAULT 0,
    error_message TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Backfill new columns when the table was created by an earlier migration
-- with the legacy (short_code, user_id, endpoint_url, payload) shape.
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS workspace_id  UUID;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS url           TEXT;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS event_type    TEXT;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS error_message TEXT;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW();

-- Relax legacy NOT NULL constraints so new inserts (workspace_id/url/event_type)
-- succeed without populating the legacy columns.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_deliveries' AND column_name = 'short_code' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_deliveries ALTER COLUMN short_code DROP NOT NULL';
    END IF;
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_deliveries' AND column_name = 'user_id' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_deliveries ALTER COLUMN user_id DROP NOT NULL';
    END IF;
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_deliveries' AND column_name = 'endpoint_url' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_deliveries ALTER COLUMN endpoint_url DROP NOT NULL';
    END IF;
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_name = 'webhook_deliveries' AND column_name = 'payload' AND is_nullable = 'NO'
    ) THEN
        EXECUTE 'ALTER TABLE webhook_deliveries ALTER COLUMN payload DROP NOT NULL';
    END IF;
END
$$;

CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_ws ON webhook_deliveries(workspace_id, created_at DESC);

-- ─── 20c. Link-webhook binding (per-link webhooks) ────────────────────────────
CREATE TABLE IF NOT EXISTS link_webhooks (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id     UUID NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    webhook_id  UUID NOT NULL REFERENCES webhook_configs(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE(link_id, webhook_id)
);
CREATE INDEX IF NOT EXISTS idx_link_webhooks_webhook ON link_webhooks(webhook_id);

-- ─── 20d. Updated_at triggers for new tables ──────────────────────────────────
CREATE OR REPLACE FUNCTION trims_set_updated_at()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at = NOW();
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
DECLARE
    t TEXT;
    trg_name TEXT;
    trg_exists BOOLEAN;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'customers', 'dashboards', 'api_tokens', 'oauth_apps',
        'integrations', 'installed_integrations', 'folder_users',
        'notification_preferences', 'workflows', 'webhook_configs', 'postback_configs'
    ] LOOP
        trg_name := format('trg_%s_updated_at', t);
        SELECT EXISTS(
            SELECT 1 FROM pg_trigger WHERE tgname = trg_name AND tgrelid = t::regclass
        ) INTO trg_exists;
        
        IF NOT trg_exists THEN
            EXECUTE format(
                'CREATE TRIGGER %I BEFORE UPDATE ON %I
                 FOR EACH ROW EXECUTE FUNCTION trims_set_updated_at()',
                trg_name, t
            );
        END IF;
    END LOOP;
END $$;

COMMIT;
