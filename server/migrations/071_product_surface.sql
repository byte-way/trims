-- 071_product_surface.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Which of TRIMS's two products a user is working in, and what they came here to do.
--
-- ── THE PROBLEM THIS SOLVES ──────────────────────────────────────────────────
-- TRIMS now contains two products with different audiences: link management for
-- businesses, and an AI link-in-bio builder for creators. They share one dashboard whose
-- sidebar has twenty-five entries, and Bio Pages is the fifth item in the first group.
--
-- A creator who signed up to build one page has to read past Links, QR Codes, Campaigns,
-- Attribution, Pixels, Conversions, Webhooks and Audit Logs to find the only screen they
-- want. The feature is built and effectively undiscoverable.
--
-- ── WHY THE PREFERENCE IS ON THE USER, NOT THE WORKSPACE ─────────────────────
-- Two people can share a workspace and use it for different things: an agency's marketer
-- lives in campaigns while the same agency's designer lives in bio pages. A
-- workspace-level setting would make them fight over it, and the loser gets bounced into
-- the wrong product on every login.
--
-- ── WHY INTENT IS STORED AT ALL ──────────────────────────────────────────────
-- Not for analytics. It decides which surface a brand-new account opens in, before there
-- is any usage to infer it from. A first session that opens in the wrong product is the
-- one that decides whether somebody stays.
-- ─────────────────────────────────────────────────────────────────────────────

BEGIN;

-- The surface to open on next login.
--
-- NULL means "not chosen yet", which is meaningfully different from either value: the
-- resolver treats it as "infer from what this account actually has" rather than
-- defaulting a returning user into a product they never asked for. See ResolveSurface.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS product_surface TEXT
        CHECK (product_surface IS NULL OR product_surface IN ('links', 'bio'));

-- What they said they came here to do, from signup onboarding.
--
-- JSONB rather than columns because it is multi-select and the option list will change as
-- the product does. Nothing enforces a schema on it deliberately: it is a hint used to
-- pick a landing screen and to preselect an archetype in the AI builder, and a stale key
-- in it must never be able to break a login.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS onboarding_intent JSONB;

-- When onboarding was answered. Distinguishes "answered and chose nothing" from "never
-- asked", so the questions are not shown again to somebody who skipped them.
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS onboarded_at TIMESTAMPTZ;

COMMIT;
