-- 059_visitor_identity.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Phase 2: the visitor and identity layer that turns a single click id into
-- "the same person came back and bought something".
--
-- WHAT THIS SOLVES. Phase 1 made a click identifiable and handed the id to the
-- destination as ?tr_id=. That alone only attributes a conversion that happens in
-- the same request chain -- the parameter is gone as soon as the visitor navigates
-- to a second page. Real signups happen minutes, days or weeks later.
--
-- Three layers, which is the standard model and the only shape that answers
-- "did this person return":
--
--   visitor   anonymous, one row per browser (cookie), holds first and last touch
--   identity  a (type, value) pair -- email, external id, stripe id -- many per person
--   customer  the merged person, already exists
--
-- WHY IDENTITY IS ITS OWN TABLE rather than more columns on customers: a person
-- arrives as an anonymous visitor, then as an email, then as your internal user id,
-- then as a Stripe customer id, in any order. Those have to converge on one
-- customer without the first arrival winning permanently. customers has
-- UNIQUE(workspace_id, external_id) and a NON-unique index on email, so today two
-- track/lead calls with the same email and different customerIds create two
-- customers with no way to ever join them.
--
-- ADDITIVE ONLY. No existing table is altered except to add nullable columns.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- ─── 1. Visitors ─────────────────────────────────────────────────────────────
--
-- One row per browser that has been seen, keyed by the id in the first-party
-- cookie the tracking script sets.
--
-- visitor_id is TEXT, not UUID, on purpose: it is generated in the browser and
-- echoed back by an untrusted client. A malformed value must be rejected by
-- application validation with a clean error, not blow up a type cast mid-insert.
CREATE TABLE IF NOT EXISTS visitors (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    visitor_id   TEXT        NOT NULL,
    -- Resolved once the visitor identifies themselves. NULL for the whole
    -- anonymous period, which is most visitors forever.
    customer_id  UUID        REFERENCES customers(id) ON DELETE SET NULL,

    -- FIRST touch is immutable once set; LAST touch is overwritten on every click.
    -- Storing both is what lets the UI toggle attribution models with no recompute:
    -- last-touch is the default, first-touch is one column away, and neither needs
    -- the full touch ledger to be walked.
    first_click_id    UUID,
    first_link_id     UUID REFERENCES links(id) ON DELETE SET NULL,
    first_campaign_id UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    first_seen_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    last_click_id    UUID,
    last_link_id     UUID REFERENCES links(id) ON DELETE SET NULL,
    last_campaign_id UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    last_seen_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- Consent state as reported by the script. FALSE means the visitor is counted
    -- but never identified: no email is accepted, no identity row is written.
    consent_granted BOOLEAN NOT NULL DEFAULT TRUE,

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    -- The cookie value is the natural key. Unique per workspace rather than
    -- globally so two workspaces cannot collide, and so one browser visiting two
    -- TRIMS customers' sites is two independent visitors -- which it must be, or a
    -- workspace could infer a visitor's activity on someone else's site.
    UNIQUE (workspace_id, visitor_id)
);

CREATE INDEX IF NOT EXISTS idx_visitors_customer
    ON visitors(customer_id) WHERE customer_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_visitors_ws_last_seen
    ON visitors(workspace_id, last_seen_at DESC);

-- ─── 2. Identities ───────────────────────────────────────────────────────────
--
-- The join table that makes "the same person" resolvable. One customer, many ways
-- of naming them.
--
-- value is stored NORMALISED (see the app layer): emails lowercased and trimmed,
-- with Gmail dots and +tags stripped, so john.doe+shop@gmail.com and
-- johndoe@gmail.com resolve to one person instead of two.
--
-- UNIQUE (workspace_id, type, value) is the constraint that makes stitching
-- deterministic. Without it the same email could point at two customers and there
-- would be no defined answer to which one owns a conversion.
CREATE TABLE IF NOT EXISTS identities (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    customer_id  UUID        NOT NULL REFERENCES customers(id) ON DELETE CASCADE,
    -- 'email' | 'external_id' | 'stripe_customer_id' | 'shopify_customer_id' | 'visitor'
    type         TEXT        NOT NULL,
    value        TEXT        NOT NULL,
    -- Which pipeline asserted this identity, for auditing a bad merge back to its
    -- source.
    source       TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    UNIQUE (workspace_id, type, value)
);

CREATE INDEX IF NOT EXISTS idx_identities_customer ON identities(customer_id);

-- Backfill from what customers already carries, so existing customers are
-- immediately resolvable by the identifiers they were created with and the first
-- identify() call does not create a second person for someone already known.
--
-- ON CONFLICT DO NOTHING because customers.email is NOT unique today: where two
-- customers share an email, the oldest claims the identity and the collision is
-- reported by Attribution Health rather than resolved by guessing.
INSERT INTO identities (workspace_id, customer_id, type, value, source)
SELECT c.workspace_id, c.id, 'external_id', c.external_id, 'backfill'
  FROM customers c
 WHERE c.external_id IS NOT NULL AND c.external_id <> ''
ON CONFLICT (workspace_id, type, value) DO NOTHING;

INSERT INTO identities (workspace_id, customer_id, type, value, source)
SELECT c.workspace_id, c.id, 'email', lower(trim(c.email)), 'backfill'
  FROM customers c
 WHERE c.email IS NOT NULL AND trim(c.email) <> ''
 ORDER BY c.created_at ASC
ON CONFLICT (workspace_id, type, value) DO NOTHING;

INSERT INTO identities (workspace_id, customer_id, type, value, source)
SELECT c.workspace_id, c.id, 'stripe_customer_id', c.stripe_customer_id, 'backfill'
  FROM customers c
 WHERE c.stripe_customer_id IS NOT NULL AND c.stripe_customer_id <> ''
ON CONFLICT (workspace_id, type, value) DO NOTHING;

-- ─── 3. Merge audit ──────────────────────────────────────────────────────────
--
-- Merging is DESTRUCTIVE: events are re-pointed and one customer row stops being
-- the owner of its history. Two people sharing a device, or a shared team inbox,
-- can merge two real customers into one. That has to be reversible, and reversing
-- it requires knowing exactly what moved.
--
-- This is also why customer aggregates must become DERIVED rather than incremented:
-- an un-merge cannot correctly unwind `sale_amount = sale_amount + x` counters, only
-- recompute them from the event ledger.
CREATE TABLE IF NOT EXISTS customer_merges (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    -- The surviving customer.
    winner_id     UUID        NOT NULL,
    -- The absorbed customer. Deliberately NOT a foreign key: the row it points at
    -- may be deleted later, and losing the audit trail because the loser was
    -- cleaned up would defeat the purpose of having it.
    loser_id      UUID        NOT NULL,
    -- What triggered it: the identity type and value that matched.
    matched_type  TEXT,
    matched_value TEXT,
    -- Counts moved, so an un-merge knows the expected shape.
    leads_moved   INT NOT NULL DEFAULT 0,
    sales_moved   INT NOT NULL DEFAULT 0,
    reverted_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_customer_merges_ws ON customer_merges(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_customer_merges_winner ON customer_merges(winner_id);

-- ─── 4. Customers: the touch snapshot ────────────────────────────────────────
--
-- Denormalised onto the customer so a list of 100 customers does not need 100
-- visitor lookups to render "which link brought them in".
ALTER TABLE customers
    ADD COLUMN IF NOT EXISTS first_touch_link_id     UUID REFERENCES links(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS first_touch_campaign_id UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS first_touch_at          TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_touch_link_id      UUID REFERENCES links(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS last_touch_campaign_id  UUID REFERENCES campaigns(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS last_touch_at           TIMESTAMPTZ,
    -- The anonymous visitor this customer was before they identified themselves.
    ADD COLUMN IF NOT EXISTS visitor_id              TEXT;

-- clicked_at has existed since migration 030 and has never been written or read.
-- It is exactly the right column for "when the attributed click happened", so
-- seed it from the first touch rather than adding a duplicate.
UPDATE customers SET clicked_at = first_touch_at WHERE clicked_at IS NULL AND first_touch_at IS NOT NULL;

-- ─── 5. Publishable keys get their purpose ───────────────────────────────────
--
-- workspaces.publishable_key and allowed_hostnames were added in migration 030
-- with a settings endpoint to manage them, and NOTHING has ever consumed either.
-- They are exactly the right primitives for the tracking script: a key that is
-- public by definition (it sits in the page source) paired with an origin
-- allowlist that bounds what a leaked key can do.
--
-- Backfilled for every workspace with conversion tracking on, so the script works
-- without the user first hunting for a "generate key" button.
UPDATE workspaces
   SET publishable_key = 'pk_' || replace(gen_random_uuid()::text, '-', ''),
       updated_at = NOW()
 WHERE publishable_key IS NULL
   AND deleted_at IS NULL;

-- The tracking endpoints look a workspace up by this key on every request, so it
-- needs an index. The UNIQUE from 030 provides one; this makes the lookup partial
-- and skips soft-deleted rows.
CREATE INDEX IF NOT EXISTS idx_workspaces_publishable_active
    ON workspaces(publishable_key) WHERE deleted_at IS NULL AND publishable_key IS NOT NULL;

COMMIT;
