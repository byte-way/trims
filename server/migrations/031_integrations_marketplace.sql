-- ─────────────────────────────────────────────────────────────────────────────
-- 031_integrations_marketplace.sql
--
-- Production-grade integration marketplace foundation:
--   * Global integrations table (shared across all workspaces, Dub-style)
--   * Stripe Connect attribution columns on workspaces + customers
--   * Integration delivery + interest waitlist
--   * Seeds the canonical integrations TRIMS ships with
-- ─────────────────────────────────────────────────────────────────────────────

-- ── 1. Global integration catalogue ──────────────────────────────────────────
--
-- Migration 030 created `integrations` as a per-workspace CRUD table (each
-- workspace can publish its own integration). For the public marketplace we
-- need a workspace-independent version that any user can browse and install.
-- We make `workspace_id` nullable; integrations seeded by TRIMS itself have
-- `workspace_id = NULL` and become visible to everyone.
ALTER TABLE integrations ALTER COLUMN workspace_id DROP NOT NULL;

-- ── 2. Stripe Connect attribution ────────────────────────────────────────────
ALTER TABLE workspaces ADD COLUMN IF NOT EXISTS stripe_connect_id TEXT;
CREATE UNIQUE INDEX IF NOT EXISTS idx_workspaces_stripe_connect_id
    ON workspaces(stripe_connect_id) WHERE stripe_connect_id IS NOT NULL;

ALTER TABLE customers ADD COLUMN IF NOT EXISTS stripe_customer_id TEXT;
ALTER TABLE customers ADD COLUMN IF NOT EXISTS workspace_connect_id TEXT;
ALTER TABLE customers ADD COLUMN IF NOT EXISTS subscription_canceled_at TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS idx_customers_stripe_customer_id
    ON customers(stripe_customer_id) WHERE stripe_customer_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_customers_workspace_connect_id
    ON customers(workspace_connect_id) WHERE workspace_connect_id IS NOT NULL;

-- ── 3. Integration interest / waitlist ──────────────────────────────────────
CREATE TABLE IF NOT EXISTS integration_interest (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    integration_slug TEXT NOT NULL,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    workspace_id    UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    email           TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(integration_slug, user_id, workspace_id)
);
CREATE INDEX IF NOT EXISTS idx_integration_interest_slug
    ON integration_interest(integration_slug);

-- ── 4. Integration webhook events ──────────────────────────────────────────
-- Per-event audit log for everything we receive from third-party integrations
-- (Stripe, Shopify, etc.). Useful for debugging conversions and replaying.
CREATE TABLE IF NOT EXISTS integration_webhook_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    integration_slug TEXT NOT NULL,                    -- 'stripe', 'shopify', etc.
    event_type      TEXT NOT NULL,
    event_id        TEXT,                              -- provider event id, used for idempotency
    status_code     INT NOT NULL DEFAULT 200,
    response        TEXT,                              -- our response message
    payload         JSONB,                             -- raw event for replay/debug
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE(integration_slug, event_id)
);
CREATE INDEX IF NOT EXISTS idx_integration_webhook_events_workspace
    ON integration_webhook_events(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_integration_webhook_events_slug
    ON integration_webhook_events(integration_slug, created_at DESC);

-- ── 5. Seed the canonical TRIMS integration catalogue ──────────────────────
-- These rows are workspace-independent (workspace_id IS NULL) so they show up
-- to every workspace on the /integrations marketplace page.
INSERT INTO integrations (workspace_id, name, slug, description, developer, website, category, verified, coming_soon)
VALUES
    (NULL, 'Stripe',          'stripe',          'Attribute revenue to link clicks and automatically track sales as conversions.', 'Stripe',         'https://stripe.com',           'Payments',           TRUE, FALSE),
    (NULL, 'Zapier',          'zapier',          'Automate workflows with 5,000+ apps. Trigger Zaps when links are created or clicked.', 'Zapier',     'https://zapier.com',           'Automations',        TRUE, TRUE),
    (NULL, 'Make',            'make',            'Build visual workflows that react to link events without writing code.',          'Make',           'https://make.com',             'Automations',        TRUE, TRUE),
    (NULL, 'Slack',           'slack',           'Get notifications and create short links with a slash command.',                  'Slack',          'https://slack.com',            'Productivity',       TRUE, TRUE),
    (NULL, 'Shopify',         'shopify',         'Track revenue from your store back to the link clicks that drove the sale.',     'Shopify',        'https://shopify.com',          'Conversion',         TRUE, TRUE),
    (NULL, 'Segment',         'segment',         'Pipe link click and conversion events to your data warehouse.',                  'Twilio',         'https://segment.com',          'Analytics',          TRUE, TRUE),
    (NULL, 'HubSpot',         'hubspot',         'Sync link analytics to your CRM and personalise outreach by source.',            'HubSpot',        'https://hubspot.com',          'Conversion',         TRUE, TRUE),
    (NULL, 'Google Analytics','google-analytics','Forward link click events to GA4 for cross-channel funnel reporting.',           'Google',         'https://analytics.google.com', 'Analytics',          TRUE, TRUE),
    (NULL, 'AppsFlyer',       'appsflyer',       'Mobile attribution and deep linking for iOS and Android.',                       'AppsFlyer',      'https://appsflyer.com',        'Mobile Attribution', TRUE, TRUE),
    (NULL, 'Singular',        'singular',        'Cross-platform mobile attribution analytics.',                                    'Singular',       'https://singular.net',         'Mobile Attribution', TRUE, TRUE),
    (NULL, 'Bitly Importer',  'bitly',           'Import all your Bitly links and historical clicks into TRIMS.',                  'TRIMS',          'https://bitly.com',            'Migration',          TRUE, TRUE),
    (NULL, 'Raycast',         'raycast',         'Shorten links from anywhere with a single keystroke.',                            'Raycast',        'https://raycast.com',          'Automations',        TRUE, TRUE),
    (NULL, 'PostHog',         'posthog',         'Stream click events into your PostHog product analytics.',                        'PostHog',        'https://posthog.com',          'Analytics',          TRUE, TRUE),
    (NULL, 'Mixpanel',        'mixpanel',        'Send link click events as Mixpanel events for funnel analysis.',                  'Mixpanel',       'https://mixpanel.com',         'Analytics',          TRUE, TRUE),
    (NULL, 'Amplitude',       'amplitude',       'Track click and conversion events in Amplitude for product analytics.',           'Amplitude',      'https://amplitude.com',        'Analytics',          TRUE, TRUE),
    (NULL, 'Webflow',         'webflow',         'Auto-shorten outbound links on your Webflow site.',                                'Webflow',        'https://webflow.com',          'CMS',                TRUE, TRUE),
    (NULL, 'Framer',          'framer',          'Embed live link analytics inside your Framer dashboards.',                        'Framer',         'https://framer.com',           'CMS',                TRUE, TRUE),
    (NULL, 'WordPress',       'wordpress',       'WordPress plugin to shorten links and track post-share clicks.',                  'WordPress',      'https://wordpress.org',        'CMS',                TRUE, TRUE),
    (NULL, 'Notion',          'notion',          'Embed live click stats inside any Notion page.',                                  'Notion',         'https://notion.so',            'Productivity',       TRUE, TRUE),
    (NULL, 'Discord',         'discord',         'Post link events to a Discord channel via webhook.',                              'Discord',        'https://discord.com',          'Productivity',       TRUE, TRUE),
    (NULL, 'Telegram',        'telegram',        'Shorten links and get alerts from a Telegram bot.',                                'Telegram',       'https://telegram.org',         'Productivity',       TRUE, TRUE),
    (NULL, 'Cal.com',         'cal',             'Auto-shorten Cal.com booking links and track conversions.',                       'Cal.com',        'https://cal.com',              'Productivity',       TRUE, TRUE),
    (NULL, 'Google SSO',      'google-sso',      'Sign in to TRIMS with your Google Workspace account.',                            'Google',         'https://workspace.google.com', 'Authentication',     TRUE, FALSE),
    (NULL, 'GitHub SSO',      'github',          'Sign in with your GitHub account.',                                                'GitHub',         'https://github.com',           'Authentication',     TRUE, TRUE),
    (NULL, 'Okta SAML',       'okta',            'Enterprise SSO with SAML and SCIM provisioning.',                                  'Okta',           'https://okta.com',             'Authentication',     TRUE, TRUE),
    (NULL, 'Microsoft Entra', 'microsoft',       'Enterprise SSO via Microsoft Entra (formerly Azure AD).',                          'Microsoft',      'https://entra.microsoft.com',  'Authentication',     TRUE, TRUE),
    (NULL, 'X (Twitter)',     'twitter',         'Auto-shorten X post links and pull in click stats.',                               'X',              'https://x.com',                'Social Media',       TRUE, TRUE),
    (NULL, 'Rewardful',       'rewardful',       'Run an affiliate program on top of your TRIMS partner links.',                     'Rewardful',      'https://rewardful.com',        'Conversion',         TRUE, TRUE)
ON CONFLICT (slug) DO NOTHING;
