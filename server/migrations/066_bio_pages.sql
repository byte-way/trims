-- 066_bio_pages.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Link-in-Bio + AI Landing Page Builder: complete schema.
--
-- Additive only. Nothing existing is altered, and the running binary neither reads
-- nor writes any of it, so this can land ahead of the code (see docs/DEPLOY-058-065.md
-- for why schema-before-code works in this deployment).
--
-- FOUR DEVIATIONS FROM THE SPEC AS WRITTEN, each deliberate:
--
-- 1. TABLE ORDER IS REARRANGED. The spec creates bio_blocks before bio_products but
--    has bio_blocks.product_id REFERENCE bio_products, and creates bio_orders before
--    bio_customers while referencing bio_customers. Both would fail outright. Parents
--    are now created before children.
--
-- 2. EVERYTHING IS `IF NOT EXISTS`, AND THAT IS LOAD-BEARING HERE. This project's
--    migration runner (internal/migrations) executes each statement through
--    db.Pool.Exec, so statements can land on DIFFERENT pooled connections and the
--    BEGIN/COMMIT in a migration file provides NO atomicity -- every DDL statement
--    autocommits alone. A failure halfway leaves a partially applied schema that is
--    not recorded in _migrations, so the next boot re-runs the whole file. Without
--    IF NOT EXISTS that re-run would fail on the objects that already exist and the
--    service would never start.
--
-- 3. bio_page_events IS PARTITIONED, but the spec's claim that this "matches the
--    existing analytics table partition strategy" is not true -- analytics_events is
--    NOT partitioned in this database. Partitioning is still the right call for an
--    append-only event table, so it is kept; it is simply new, not a match.
--
-- 4. NO UNIQUE CONSTRAINT ON bio_pages.slug ALONE. See the note on the slug column:
--    the bio slug namespace and the short-link alias namespace are the SAME
--    namespace, and a UNIQUE index within bio_pages cannot express that. Enforcing it
--    needs a cross-table rule, which is an open decision rather than something to
--    silently half-implement here.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── 1. Pages ────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_pages (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    created_by      UUID NOT NULL REFERENCES users(id),

    -- ⚠ SHARED NAMESPACE WITH SHORT LINKS.
    -- A bio page is served at trims.app/<slug>, which is exactly where a short link
    -- with alias <slug> is served. UNIQUE here only stops two BIO pages sharing a
    -- slug; it cannot stop a slug colliding with an existing links.alias, nor stop a
    -- link being created later at a slug a bio page already owns. Whichever surface
    -- resolves first silently shadows the other.
    --
    -- Left as a plain UNIQUE for now, deliberately. The cross-namespace rule is an
    -- architectural decision (shared reservation vs a /p/ prefix vs subdomain) and is
    -- flagged rather than guessed at.
    slug            TEXT NOT NULL UNIQUE,
    custom_domain   TEXT UNIQUE,
    title           TEXT NOT NULL DEFAULT '',
    internal_name   TEXT NOT NULL DEFAULT '',

    status          TEXT NOT NULL DEFAULT 'draft'
                    CHECK (status IN ('draft', 'published', 'archived')),
    published_at    TIMESTAMPTZ,

    -- FK added after bio_page_versions exists.
    --
    -- TWO POINTERS, NOT ONE, and the distinction is load-bearing.
    --
    --   current_version_id   what the EDITOR is working on. Every save moves it.
    --   published_version_id what the PUBLIC is being served. Only Publish moves it.
    --
    -- With a single pointer the public page is whatever was last saved, so an autosave
    -- mid-sentence is live instantly, "Publish" does nothing but flip a status, and
    -- "unpublished changes" can never be true because the save that created the change
    -- also published it. Editing a live page would mean editing in front of an audience.
    current_version_id UUID,
    published_version_id UUID,

    ai_generated    BOOLEAN NOT NULL DEFAULT false,
    ai_prompt       TEXT,
    archetype       TEXT,

    -- Which provider this page's products are sold through, and the creator's own
    -- account within it. NOT a platform account: Paddle is a merchant of record and
    -- cannot split a payment to a third-party seller, so the creator is the seller and
    -- the money never touches a TRIMS balance. Credentials live encrypted elsewhere,
    -- never in this table.
    payment_provider TEXT NOT NULL DEFAULT 'none'
                    CHECK (payment_provider IN ('paddle', 'none')),
    provider_account_id TEXT,
    currency        TEXT NOT NULL DEFAULT 'usd',

    -- Aggregates maintained by a background job, not by the request path.
    total_views     BIGINT NOT NULL DEFAULT 0,
    total_clicks    BIGINT NOT NULL DEFAULT 0,
    total_revenue   NUMERIC(12,2) NOT NULL DEFAULT 0,

    settings        JSONB NOT NULL DEFAULT '{}',

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_bio_pages_workspace ON bio_pages(workspace_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bio_pages_slug ON bio_pages(slug) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bio_pages_custom_domain ON bio_pages(custom_domain)
    WHERE custom_domain IS NOT NULL AND deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bio_pages_status ON bio_pages(status, workspace_id) WHERE deleted_at IS NULL;

-- ─── 2. Versions (immutable schema snapshots) ────────────────────────────────
--
-- schema_json is the single source of truth for what a page IS. The renderer reads
-- it, the AI generates and edits it, and manual edits mutate it. Versions are never
-- updated in place, so a revert is a pointer move rather than a reconstruction.
CREATE TABLE IF NOT EXISTS bio_page_versions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    page_id         UUID NOT NULL REFERENCES bio_pages(id) ON DELETE CASCADE,

    schema_json     JSONB NOT NULL,

    created_by      UUID REFERENCES users(id),
    -- 'autosave' is a first-class source because the editor saves continuously. It marks
    -- a version that may be COALESCED: a later autosave from the same person, in the same
    -- sitting, on a version nobody is being served, overwrites it instead of adding a new
    -- row. Without that, typing one paragraph produces twenty versions and the history
    -- becomes unreadable -- which defeats the point of keeping history at all.
    --
    -- Immutability still holds where it matters: a published version, and any version
    -- created by a person's explicit action, is never rewritten.
    source          TEXT NOT NULL DEFAULT 'manual'
                    CHECK (source IN ('manual', 'autosave', 'ai_generate', 'ai_edit', 'template', 'duplicate')),
    ai_instruction  TEXT,
    change_summary  TEXT,

    parent_version_id UUID REFERENCES bio_page_versions(id),
    version_number  INTEGER NOT NULL DEFAULT 1,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_versions_page ON bio_page_versions(page_id, version_number DESC);

-- DEFERRABLE so a page and its first version can be written in one transaction:
-- the page needs a version id, and the version needs a page id.
--
-- Guarded by a catalog check because ADD CONSTRAINT has no IF NOT EXISTS, and this
-- file must survive being re-run after a partial failure (see header note 2).
DO $$
BEGIN
    -- conrelid is scoped to THIS schema's bio_pages via regclass, which resolves
    -- through search_path. Checking conname alone searches pg_constraint globally, so
    -- the constraint existing in any other schema would make this skip silently and
    -- leave the table without its foreign key. Caught by
    -- TestBioMigrationApplies once more than one test schema existed at a time.
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conname = 'fk_bio_pages_current_version'
           AND conrelid = 'bio_pages'::regclass
    ) THEN
        ALTER TABLE bio_pages
            ADD CONSTRAINT fk_bio_pages_current_version
            FOREIGN KEY (current_version_id) REFERENCES bio_page_versions(id)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

-- ─── Re-runnable upgrades to the two tables above ────────────────────────────
--
-- CREATE TABLE IF NOT EXISTS does nothing when the table already exists, so a column or
-- constraint added to the definitions above would be missing on any database that
-- applied an earlier copy of this file. These statements make the file converge on the
-- same shape either way, which is the property the header note promises.

ALTER TABLE bio_pages ADD COLUMN IF NOT EXISTS published_version_id UUID;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conname = 'fk_bio_pages_published_version'
           AND conrelid = 'bio_pages'::regclass
    ) THEN
        ALTER TABLE bio_pages
            ADD CONSTRAINT fk_bio_pages_published_version
            FOREIGN KEY (published_version_id) REFERENCES bio_page_versions(id)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

-- Serves the public read, which looks up a published page by slug and joins its
-- published version. Partial, because a draft is never fetched this way.
CREATE INDEX IF NOT EXISTS idx_bio_pages_published
    ON bio_pages(published_version_id)
    WHERE published_version_id IS NOT NULL AND deleted_at IS NULL;

-- Widen the version source CHECK to admit 'autosave'. Dropped and recreated rather than
-- altered, because Postgres has no ALTER CONSTRAINT for a CHECK expression.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_constraint
         WHERE conname = 'bio_page_versions_source_check'
           AND conrelid = 'bio_page_versions'::regclass
    ) THEN
        ALTER TABLE bio_page_versions DROP CONSTRAINT bio_page_versions_source_check;
    END IF;
    ALTER TABLE bio_page_versions
        ADD CONSTRAINT bio_page_versions_source_check
        CHECK (source IN ('manual', 'autosave', 'ai_generate', 'ai_edit', 'template', 'duplicate'));
END $$;

-- ─── 3. Assets ───────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_assets (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    uploaded_by     UUID NOT NULL REFERENCES users(id),

    storage_key     TEXT NOT NULL UNIQUE,
    public_url      TEXT NOT NULL,
    cdn_url         TEXT,
    thumbnail_url   TEXT,

    file_name       TEXT NOT NULL,
    file_size       BIGINT NOT NULL,
    mime_type       TEXT NOT NULL,
    asset_type      TEXT NOT NULL CHECK (asset_type IN ('image', 'video', 'file', 'audio')),

    width           INTEGER,
    height          INTEGER,
    dominant_color  TEXT,
    palette         JSONB,

    duration_seconds FLOAT,
    aspect_ratio    TEXT,

    -- Filled by the vision pass, which runs in a background goroutine after upload
    -- confirmation so it never blocks the HTTP response.
    ai_purpose      TEXT,
    ai_description  TEXT,

    processing_status TEXT NOT NULL DEFAULT 'pending'
                    CHECK (processing_status IN ('pending', 'processing', 'ready', 'failed')),

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at      TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_bio_assets_workspace ON bio_assets(workspace_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_bio_assets_type ON bio_assets(workspace_id, asset_type) WHERE deleted_at IS NULL;

-- ─── 4. Products ─────────────────────────────────────────────────────────────
-- Created BEFORE bio_blocks and bio_orders, both of which reference it.
CREATE TABLE IF NOT EXISTS bio_products (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id         UUID REFERENCES bio_pages(id),

    product_type    TEXT NOT NULL CHECK (product_type IN (
                        'digital_download', 'course', 'coaching_call', 'membership',
                        'webinar', 'lead_magnet', 'custom', 'tip_jar', 'community_access')),

    name            TEXT NOT NULL,
    description     TEXT,
    cover_asset_id  UUID REFERENCES bio_assets(id),

    price_type      TEXT NOT NULL DEFAULT 'fixed'
                    CHECK (price_type IN ('fixed', 'free', 'pwyw', 'subscription')),
    -- LOWEST DENOMINATION of the currency, not cents.
    --
    -- Named _minor rather than _cents deliberately. A third of the currencies a
    -- creator might sell in have no minor unit at all -- JPY, KRW, CLP -- so ¥1000
    -- is stored as 1000 and means ¥1000. A column called price_cents invites the
    -- divide-by-100 that turns that into ¥10.00, and that bug is invisible until
    -- somebody sells in Tokyo. Formatting divides by the currency's real exponent.
    --
    -- Integer, never a float: money in a float is how totals stop reconciling.
    unit_price_minor INTEGER NOT NULL DEFAULT 0,
    currency        TEXT NOT NULL DEFAULT 'usd',
    -- PROVIDER-AGNOSTIC, not stripe_*.
    --
    -- The platform bills on Paddle (internal/billing/paddle.go), and Paddle is a
    -- merchant of record with no Stripe-Connect equivalent -- it cannot split a
    -- payment out to a third-party seller. So creator products are sold through the
    -- CREATOR's own provider account, and which provider that is has to be a column
    -- rather than a naming convention. See internal/bio/payments.go.
    payment_provider TEXT NOT NULL DEFAULT 'paddle'
                    CHECK (payment_provider IN ('paddle', 'none')),
    provider_product_id TEXT,
    provider_price_id TEXT,

    billing_interval TEXT CHECK (billing_interval IN ('week', 'month', 'year')),

    delivery_type   TEXT NOT NULL DEFAULT 'none'
                    CHECK (delivery_type IN ('none', 'file', 'url', 'email', 'manual')),
    delivery_file_asset_id UUID REFERENCES bio_assets(id),
    delivery_url    TEXT,
    delivery_email_template TEXT,

    booking_config  JSONB,
    course_config   JSONB,

    sales_count     INTEGER NOT NULL DEFAULT 0,
    revenue_minor   BIGINT NOT NULL DEFAULT 0,
    lead_count      INTEGER NOT NULL DEFAULT 0,

    status          TEXT NOT NULL DEFAULT 'active'
                    CHECK (status IN ('active', 'archived', 'draft')),

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_products_workspace ON bio_products(workspace_id) WHERE status <> 'archived';
CREATE INDEX IF NOT EXISTS idx_bio_products_page ON bio_products(page_id) WHERE status <> 'archived';

-- ─── 5. Customers ────────────────────────────────────────────────────────────
-- Created BEFORE bio_orders, which references it.
CREATE TABLE IF NOT EXISTS bio_customers (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,

    email           TEXT NOT NULL,
    name            TEXT,
    avatar_url      TEXT,

    subscribed      BOOLEAN NOT NULL DEFAULT true,
    unsubscribed_at TIMESTAMPTZ,
    -- A random token, NOT the customer id: an unsubscribe link built from a
    -- guessable id lets anyone unsubscribe anyone.
    unsubscribe_token TEXT UNIQUE DEFAULT gen_random_uuid()::TEXT,

    first_page_id   UUID REFERENCES bio_pages(id),
    first_source    TEXT,
    source_type     TEXT,

    total_orders    INTEGER NOT NULL DEFAULT 0,
    total_spent_minor BIGINT NOT NULL DEFAULT 0,
    last_seen_at    TIMESTAMPTZ,

    tags            TEXT[] NOT NULL DEFAULT '{}',

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE (workspace_id, email)
);

CREATE INDEX IF NOT EXISTS idx_bio_customers_workspace ON bio_customers(workspace_id);
CREATE INDEX IF NOT EXISTS idx_bio_customers_email ON bio_customers(workspace_id, email);
CREATE INDEX IF NOT EXISTS idx_bio_customers_tags ON bio_customers USING GIN(tags);

-- ─── 6. Orders ───────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_orders (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id         UUID NOT NULL REFERENCES bio_pages(id),
    product_id      UUID NOT NULL REFERENCES bio_products(id),

    customer_email  TEXT NOT NULL,
    customer_name   TEXT,
    customer_id     UUID REFERENCES bio_customers(id),

    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'paid', 'refunded', 'failed', 'free')),
    -- Lowest denomination. See bio_products.unit_price_minor for why not _cents.
    amount_minor    INTEGER NOT NULL DEFAULT 0,
    currency        TEXT NOT NULL DEFAULT 'usd',

    payment_provider TEXT NOT NULL DEFAULT 'paddle',
    -- The checkout the buyer was sent to. Paddle calls this a transaction and creates
    -- it BEFORE payment, so it exists on a pending order too.
    provider_checkout_id TEXT,
    -- The settled transaction. For Paddle these are the same id at different stages of
    -- its lifecycle, which is exactly why the dedup key below is this one: it is the
    -- resource id Paddle re-sends unchanged on every webhook retry.
    provider_transaction_id TEXT,

    -- The moat: every sale traces back to the TRIMS link and the block that produced
    -- it, so bio revenue lands in the same attribution model as everything else.
    referring_trims_link_id UUID REFERENCES links(id),
    referring_block_id UUID,
    utm_source      TEXT,
    utm_medium      TEXT,
    utm_campaign    TEXT,
    visitor_geo     TEXT,
    visitor_device  TEXT,

    delivered_at    TIMESTAMPTZ,
    delivery_url    TEXT,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_orders_workspace ON bio_orders(workspace_id);
CREATE INDEX IF NOT EXISTS idx_bio_orders_page ON bio_orders(page_id);
CREATE INDEX IF NOT EXISTS idx_bio_orders_product ON bio_orders(product_id);
CREATE INDEX IF NOT EXISTS idx_bio_orders_customer_email ON bio_orders(customer_email);
-- ONE ORDER PER PROVIDER TRANSACTION, enforced by the database.
--
-- Paddle delivers at-least-once: a live delivery is retried up to 60 times over ~3
-- days, and every retry carries the SAME transaction id. Anything other than a 2xx
-- inside 5 seconds counts as a failed delivery, so a handler that is slow, or that
-- crashes after inserting, will legitimately see the same event again.
--
-- A partial unique index makes "one order per transaction" a guarantee rather than a
-- convention the handler is trusted to remember. The handler upserts against it, so a
-- duplicate delivery converges instead of double-counting revenue.
CREATE UNIQUE INDEX IF NOT EXISTS idx_bio_orders_provider_txn
    ON bio_orders(provider_transaction_id) WHERE provider_transaction_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS idx_bio_orders_provider_checkout
    ON bio_orders(provider_checkout_id) WHERE provider_checkout_id IS NOT NULL;

-- ─── 6b. Webhook dedup ledger ────────────────────────────────────────────────
--
-- WHY THIS EXISTS ALONGSIDE THE UNIQUE INDEX ABOVE. Upserting the order keyed on the
-- transaction id makes the DATABASE writes idempotent, and that is enough for state.
-- It is not enough for side effects: sending the delivery email, granting course
-- access, notifying the creator. Those are not naturally idempotent, and a retried
-- delivery would send a second copy of a download link to a paying customer.
--
-- So non-idempotent work is gated on first-sight of the provider's event id, which
-- Paddle re-sends unchanged on every retry. Recorded in the same transaction as the
-- work it guards, so a crash between the two cannot mark an unsent email as sent.
CREATE TABLE IF NOT EXISTS bio_webhook_events (
    -- The provider's own event id. Primary key, so a concurrent duplicate delivery
    -- loses the insert race rather than both proceeding.
    event_id        TEXT PRIMARY KEY,
    provider        TEXT NOT NULL DEFAULT 'paddle',
    event_type      TEXT NOT NULL,
    -- Nullable: an event can arrive for a workspace we cannot resolve, and recording
    -- it is still better than reprocessing it forever.
    workspace_id    UUID REFERENCES workspaces(id) ON DELETE CASCADE,
    processed_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_webhook_events_processed
    ON bio_webhook_events(processed_at DESC);

-- ─── 7. Blocks (queryable index; schema_json remains the source of truth) ────
CREATE TABLE IF NOT EXISTS bio_blocks (
    id              UUID PRIMARY KEY,
    version_id      UUID NOT NULL REFERENCES bio_page_versions(id) ON DELETE CASCADE,
    page_id         UUID NOT NULL REFERENCES bio_pages(id) ON DELETE CASCADE,
    block_type      TEXT NOT NULL,
    position        INTEGER NOT NULL,

    trims_link_id   UUID REFERENCES links(id),
    trims_short_url TEXT,

    product_id      UUID REFERENCES bio_products(id),

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_blocks_page ON bio_blocks(page_id);
CREATE INDEX IF NOT EXISTS idx_bio_blocks_version ON bio_blocks(version_id);
CREATE INDEX IF NOT EXISTS idx_bio_blocks_link ON bio_blocks(trims_link_id) WHERE trims_link_id IS NOT NULL;

COMMIT;

-- ─── 8. Bookings ─────────────────────────────────────────────────────────────
BEGIN;

CREATE TABLE IF NOT EXISTS bio_bookings (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    product_id      UUID NOT NULL REFERENCES bio_products(id),
    order_id        UUID REFERENCES bio_orders(id),

    customer_email  TEXT NOT NULL,
    customer_name   TEXT NOT NULL,
    customer_id     UUID REFERENCES bio_customers(id),

    scheduled_at    TIMESTAMPTZ NOT NULL,
    duration_minutes INTEGER NOT NULL,
    timezone        TEXT NOT NULL,

    zoom_meeting_id TEXT,
    zoom_join_url   TEXT,
    zoom_host_url   TEXT,
    google_meet_url TEXT,
    calendar_event_id TEXT,

    status          TEXT NOT NULL DEFAULT 'confirmed'
                    CHECK (status IN ('confirmed', 'cancelled', 'completed', 'no_show', 'rescheduled')),
    cancellation_reason TEXT,
    cancelled_at    TIMESTAMPTZ,

    reminder_24h_sent BOOLEAN NOT NULL DEFAULT false,
    reminder_1h_sent  BOOLEAN NOT NULL DEFAULT false,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_bookings_product ON bio_bookings(product_id, scheduled_at);
CREATE INDEX IF NOT EXISTS idx_bio_bookings_workspace ON bio_bookings(workspace_id, scheduled_at);
-- The reminder worker's query: due bookings that have not been reminded yet.
-- Partial, so it stays small as completed bookings accumulate.
CREATE INDEX IF NOT EXISTS idx_bio_bookings_reminders ON bio_bookings(scheduled_at)
    WHERE status = 'confirmed' AND (reminder_24h_sent = false OR reminder_1h_sent = false);

-- ─── 9. Email ────────────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_email_flows (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id         UUID REFERENCES bio_pages(id),

    name            TEXT NOT NULL,
    trigger_type    TEXT NOT NULL CHECK (trigger_type IN (
                        'post_purchase', 'lead_magnet_download', 'booking_confirmed',
                        'new_subscriber', 'abandoned_checkout', 'specific_date')),
    trigger_config  JSONB NOT NULL DEFAULT '{}',
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'draft')),
    steps           JSONB NOT NULL DEFAULT '[]',

    sent_count      INTEGER NOT NULL DEFAULT 0,
    open_rate       NUMERIC(5,2),
    click_rate      NUMERIC(5,2),

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_flows_workspace ON bio_email_flows(workspace_id) WHERE status <> 'draft';

CREATE TABLE IF NOT EXISTS bio_email_broadcasts (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,

    subject         TEXT NOT NULL,
    preview_text    TEXT,
    body_html       TEXT NOT NULL,
    body_text       TEXT,

    segment_filter  JSONB NOT NULL DEFAULT '{}',
    estimated_recipients INTEGER,

    status          TEXT NOT NULL DEFAULT 'draft'
                    CHECK (status IN ('draft', 'scheduled', 'sending', 'sent', 'cancelled')),
    scheduled_at    TIMESTAMPTZ,
    sent_at         TIMESTAMPTZ,

    sent_count      INTEGER NOT NULL DEFAULT 0,
    open_count      INTEGER NOT NULL DEFAULT 0,
    click_count     INTEGER NOT NULL DEFAULT 0,
    unsubscribe_count INTEGER NOT NULL DEFAULT 0,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_broadcasts_due ON bio_email_broadcasts(scheduled_at)
    WHERE status = 'scheduled';

-- ─── 10. AutoDM (Instagram) ──────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_autdm_connections (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id         UUID REFERENCES bio_pages(id),

    ig_user_id      TEXT NOT NULL UNIQUE,
    ig_username     TEXT NOT NULL,
    -- ENCRYPTED AT REST via internal/cryptobox before it reaches this column, same as
    -- ad_destinations.access_token. A database dump must never yield a usable token.
    ig_access_token TEXT NOT NULL,
    ig_token_expires_at TIMESTAMPTZ,
    ig_page_id      TEXT,

    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'expired', 'revoked')),
    connected_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_refreshed_at TIMESTAMPTZ
);

-- The refresh worker's query: tokens nearing their 60-day expiry.
CREATE INDEX IF NOT EXISTS idx_autdm_conn_expiry ON bio_autdm_connections(ig_token_expires_at)
    WHERE status = 'active';
-- Webhook lookup path: match an inbound event to a connection by IG page.
CREATE INDEX IF NOT EXISTS idx_autdm_conn_page ON bio_autdm_connections(ig_page_id)
    WHERE ig_page_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS bio_autdm_rules (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    connection_id   UUID NOT NULL REFERENCES bio_autdm_connections(id) ON DELETE CASCADE,

    trigger_type    TEXT NOT NULL CHECK (trigger_type IN ('comment_keyword', 'dm_keyword', 'story_reply')),
    keywords        TEXT[] NOT NULL DEFAULT '{}',
    match_mode      TEXT NOT NULL DEFAULT 'any' CHECK (match_mode IN ('any', 'exact', 'contains')),

    dm_message      TEXT NOT NULL,
    -- Deliberately ANY url, not restricted to a TRIMS page. Stan locks this to its own
    -- pages; allowing Shopify/YouTube/Calendly is the competitive difference.
    dm_link         TEXT,
    public_reply    TEXT,

    cooldown_hours  INTEGER NOT NULL DEFAULT 12,

    trigger_count   INTEGER NOT NULL DEFAULT 0,
    dm_sent_count   INTEGER NOT NULL DEFAULT 0,

    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_autdm_rules_conn ON bio_autdm_rules(connection_id) WHERE status = 'active';

CREATE TABLE IF NOT EXISTS bio_autdm_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    rule_id         UUID NOT NULL REFERENCES bio_autdm_rules(id) ON DELETE CASCADE,
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,

    ig_sender_id    TEXT NOT NULL,
    ig_sender_username TEXT,
    trigger_type    TEXT NOT NULL,
    trigger_text    TEXT,

    dm_sent         BOOLEAN NOT NULL DEFAULT false,
    dm_sent_at      TIMESTAMPTZ,
    error_message   TEXT,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_autdm_events_rule ON bio_autdm_events(rule_id, created_at DESC);
-- Cooldown fallback. Redis holds the hot path, but Redis is a cache: after a restart
-- or eviction this is what stops the same person being DMed twice.
CREATE INDEX IF NOT EXISTS idx_autdm_events_cooldown ON bio_autdm_events(rule_id, ig_sender_id, created_at DESC);

-- ─── 11. Page events (partitioned) ───────────────────────────────────────────
--
-- Partitioned by month rather than by year: retention and detach/drop are the reason
-- to partition at all, and a yearly partition means the smallest thing you can drop
-- is a year of data.
CREATE TABLE IF NOT EXISTS bio_page_events (
    id              UUID NOT NULL DEFAULT gen_random_uuid(),
    page_id         UUID NOT NULL,
    workspace_id    UUID NOT NULL,

    event_type      TEXT NOT NULL CHECK (event_type IN (
                        'page_view', 'block_click', 'product_view', 'checkout_start',
                        'checkout_complete', 'email_capture', 'video_play',
                        'video_complete', 'scroll_50', 'scroll_100')),

    block_id        UUID,
    block_type      TEXT,
    trims_link_id   UUID,

    -- Hashed, matching the existing analytics convention: raw IPs are never stored.
    visitor_hash    TEXT,
    session_id      TEXT,

    -- Which A/B bucket this visitor fell into, 0-9. NULL for events recorded before the
    -- bucket existed or where the visitor could not be identified.
    --
    -- ── WHY THE BUCKET AND NOT THE VARIANT ───────────────────────────────────
    -- A page can carry more than one split test, each with its own share, so "variant A"
    -- is not a property of the visitor -- it is a property of the visitor AND the block.
    -- Storing the bucket keeps one column meaningful for every test on the page, and lets
    -- the variant be computed at query time from whatever split that block is running.
    --
    -- It is also what makes IMPRESSIONS per variant computable at all. Clicks per variant
    -- come free, because each variant has its own short link -- but click-through rate
    -- needs a denominator, and the only row that knows a visitor SAW the page is the
    -- page_view. Recording the bucket there means every page_view can be attributed to a
    -- side of every test on that page.
    --
    -- Caveat, and it is a real one: changing a test's split retroactively re-attributes
    -- historical impressions, because the mapping is applied at read time. A test whose
    -- split changed mid-flight is not a valid test anyway, so the alternative -- freezing
    -- the variant per row and being unable to add a second test to a page -- is worse.
    ab_bucket       SMALLINT CHECK (ab_bucket IS NULL OR (ab_bucket >= 0 AND ab_bucket < 10)),

    geo_country     TEXT,
    geo_city        TEXT,
    device_type     TEXT,
    browser         TEXT,
    referrer        TEXT,
    utm_source      TEXT,
    utm_medium      TEXT,
    utm_campaign    TEXT,

    -- Lowest denomination. See bio_products.unit_price_minor.
    --
    -- Written ONLY by the server when a provider webhook confirms a settled payment.
    -- The public event endpoint must never accept it from the client: revenue that a
    -- visitor can post is revenue an attacker can invent.
    revenue_minor   INTEGER,
    currency        TEXT,
    product_id      UUID,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- The partition key must be part of the primary key.
    PRIMARY KEY (id, created_at)
) PARTITION BY RANGE (created_at);

-- NOTE: no foreign keys on this table. A partitioned, high-volume append-only event
-- table pays an FK check on every insert, and the columns are already only ever
-- written by our own code. This mirrors how analytics_events is treated.

CREATE TABLE IF NOT EXISTS bio_page_events_2026_08 PARTITION OF bio_page_events
    FOR VALUES FROM ('2026-08-01') TO ('2026-09-01');
CREATE TABLE IF NOT EXISTS bio_page_events_2026_09 PARTITION OF bio_page_events
    FOR VALUES FROM ('2026-09-01') TO ('2026-10-01');
CREATE TABLE IF NOT EXISTS bio_page_events_2026_10 PARTITION OF bio_page_events
    FOR VALUES FROM ('2026-10-01') TO ('2026-11-01');
CREATE TABLE IF NOT EXISTS bio_page_events_2026_11 PARTITION OF bio_page_events
    FOR VALUES FROM ('2026-11-01') TO ('2026-12-01');
CREATE TABLE IF NOT EXISTS bio_page_events_2026_12 PARTITION OF bio_page_events
    FOR VALUES FROM ('2026-12-01') TO ('2027-01-01');
-- A DEFAULT partition means an insert can never fail because nobody created next
-- month's partition. A background job should still create real partitions ahead of
-- time and this should stay empty; if it is not empty, partition creation has lapsed.
CREATE TABLE IF NOT EXISTS bio_page_events_default PARTITION OF bio_page_events DEFAULT;

CREATE INDEX IF NOT EXISTS idx_bio_events_page_time ON bio_page_events(page_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bio_events_workspace_time ON bio_page_events(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_bio_events_type ON bio_page_events(event_type, page_id, created_at DESC);

-- ─── 12. Templates ───────────────────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS bio_templates (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name            TEXT NOT NULL,
    archetype       TEXT NOT NULL,
    description     TEXT,
    preview_image_url TEXT,
    schema_json     JSONB NOT NULL,
    is_featured     BOOLEAN NOT NULL DEFAULT false,
    sort_order      INTEGER NOT NULL DEFAULT 0,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_bio_templates_archetype ON bio_templates(archetype, sort_order);

-- ─── 13. AI generation log ───────────────────────────────────────────────────
--
-- Every generation is logged whether it succeeded or not. A failed generation with
-- its raw output is the only way to debug a model that returned unparseable schema,
-- and the token counts are what make per-workspace AI cost attributable.
CREATE TABLE IF NOT EXISTS bio_ai_generations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    page_id         UUID REFERENCES bio_pages(id) ON DELETE SET NULL,
    version_id      UUID REFERENCES bio_page_versions(id) ON DELETE SET NULL,

    user_prompt     TEXT NOT NULL,
    archetype       TEXT,
    asset_ids       UUID[] NOT NULL DEFAULT '{}',
    generation_type TEXT NOT NULL DEFAULT 'full'
                    CHECK (generation_type IN ('full', 'edit', 'theme', 'copy_only')),

    model           TEXT NOT NULL,
    input_tokens    INTEGER,
    output_tokens   INTEGER,

    -- Cache reads are billed at a fraction of the input rate, so without this column the
    -- cost attribution above is simply wrong: it would price a cached prefix at full rate
    -- and overstate the cost of every request.
    --
    -- It is also the health check on the prompt cache. SystemPrompt is built to be
    -- byte-stable precisely so this number is large; a run of rows where it is zero means
    -- the cacheable prefix has started varying and the whole several-thousand-token prompt
    -- is being charged in full on every call. Nothing else would report that.
    cached_input_tokens INTEGER,

    latency_ms      INTEGER,

    -- The prompt fingerprint (bio.PromptFingerprint). Stored so a change in output quality
    -- can be traced to a prompt change rather than guessed at -- which is the entire reason
    -- the fingerprint is computed, and it was being discarded.
    prompt_id       TEXT,

    -- The first reply failed validation and a repair attempt succeeded.
    --
    -- A rising repair rate is the earliest signal that a prompt or model change has degraded
    -- output. It shows up here before it shows up in latency, in error rates, or in anything
    -- a customer would think to report.
    repaired        BOOLEAN NOT NULL DEFAULT false,

    success         BOOLEAN NOT NULL DEFAULT false,
    error_message   TEXT,
    schema_json     JSONB,

    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Backs the daily per-workspace generation quota.
--
-- The quota counts rows here rather than AI-sourced page versions, and the difference
-- matters: a generation the model billed us for but which failed validation writes a row
-- here and no version. Counting versions would let a customer with a brief the model keeps
-- mishandling spend tokens without limit, because they never "received" anything.
CREATE INDEX IF NOT EXISTS idx_bio_ai_gen_quota ON bio_ai_generations(workspace_id, created_at DESC);

COMMIT;
