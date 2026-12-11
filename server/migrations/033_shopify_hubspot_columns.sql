-- ─────────────────────────────────────────────────────────────────────────────
-- 033_shopify_hubspot_columns.sql
--
-- Schema additions to support five new integrations:
--
--   * Shopify   — workspace `shopify_store_id` (the shop domain we look up on
--                  webhook receipt), `customers.shopify_customer_id` for
--                  attribution.
--   * HubSpot   — workspace `hubspot_portal_id` (the numeric portal id
--                  HubSpot stamps on every webhook event).
--   * Bitly     — `bitly_imports` table tracking the async migration job,
--                  separate from `installed_integrations` because Bitly
--                  is a one-shot CSV-style import rather than a persistent
--                  integration.
--   * AppsFlyer / Singular — no schema, both store all state inside
--                  `installed_integrations.settings`.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS shopify_store_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_workspaces_shopify_store_id
    ON workspaces(shopify_store_id) WHERE shopify_store_id IS NOT NULL;

ALTER TABLE workspaces
    ADD COLUMN IF NOT EXISTS hubspot_portal_id BIGINT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_workspaces_hubspot_portal_id
    ON workspaces(hubspot_portal_id) WHERE hubspot_portal_id IS NOT NULL;

ALTER TABLE customers
    ADD COLUMN IF NOT EXISTS shopify_customer_id TEXT;
CREATE INDEX IF NOT EXISTS idx_customers_shopify_customer_id
    ON customers(shopify_customer_id) WHERE shopify_customer_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS bitly_imports (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    group_guid      TEXT NOT NULL,
    domains         TEXT[] NOT NULL DEFAULT '{}',
    folder_id       UUID,
    import_tags     BOOLEAN NOT NULL DEFAULT TRUE,
    cursor          TEXT,                          -- Bitly search_after cursor
    status          TEXT NOT NULL DEFAULT 'queued', -- queued, running, complete, failed, rate_limited
    imported_count  INT NOT NULL DEFAULT 0,
    last_error      TEXT,
    started_at      TIMESTAMPTZ,
    finished_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_bitly_imports_workspace
    ON bitly_imports(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bitly_imports_status
    ON bitly_imports(status) WHERE status IN ('queued', 'running', 'rate_limited');
