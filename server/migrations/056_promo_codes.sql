-- Promo codes: time-boxed plan grants for launch campaigns.
--
-- Why a redeem code rather than a 100%-off Paddle coupon: Paddle still collects a
-- payment method at checkout, and asking a stranger from Reddit for their card to
-- claim something free destroys most of the conversion you were buying. A code
-- redeemed inside the app needs no card, so the only thing standing between a
-- visitor and the product is signing up.
--
-- The grant is written as a subscription row with NO provider subscription id,
-- which is the same shape the operator plan-override already uses. GetUserPlan
-- enforces current_period_end for exactly those rows, so the grant expires on its
-- own -- no cron, nothing to fail silently. The revenue screen already labels
-- them "granted" and excludes them from MRR.

CREATE TABLE IF NOT EXISTS promo_codes (
    -- Stored uppercase; the redeem endpoint upper-cases input so LAUNCH50 and
    -- launch50 are the same code rather than two different failures.
    code             TEXT PRIMARY KEY,
    plan             TEXT NOT NULL,
    duration_days    INTEGER NOT NULL CHECK (duration_days > 0 AND duration_days <= 366),
    max_redemptions  INTEGER NOT NULL CHECK (max_redemptions > 0),
    -- Incremented inside the same transaction as the redemption row, by a
    -- conditional UPDATE, so the cap holds under concurrency. Two people pasting
    -- the last seat at the same instant cannot both win.
    redemptions_used INTEGER NOT NULL DEFAULT 0,
    expires_at       TIMESTAMPTZ,
    active           BOOLEAN NOT NULL DEFAULT TRUE,
    note             TEXT,
    created_by       UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT promo_codes_used_within_cap CHECK (redemptions_used <= max_redemptions)
);

CREATE TABLE IF NOT EXISTS promo_redemptions (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code         TEXT NOT NULL REFERENCES promo_codes(code) ON DELETE CASCADE,
    user_id      UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    workspace_id UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    plan         TEXT NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    ip_address   TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- One redemption of a given code per account, enforced by the database rather
    -- than by a check the handler could race.
    CONSTRAINT promo_redemptions_once_per_user UNIQUE (code, user_id)
);

CREATE INDEX IF NOT EXISTS idx_promo_redemptions_user ON promo_redemptions (user_id);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_workspace ON promo_redemptions (workspace_id);
CREATE INDEX IF NOT EXISTS idx_promo_redemptions_expires ON promo_redemptions (expires_at);

-- The launch cohort. 50 seats, Pro for 30 days, no card.
-- Deactivate with:  UPDATE promo_codes SET active = FALSE WHERE code = 'LAUNCH50';
INSERT INTO promo_codes (code, plan, duration_days, max_redemptions, note)
VALUES ('LAUNCH50', 'pro', 30, 50, 'Launch cohort - Reddit/X, 1 month Pro, no card required')
ON CONFLICT (code) DO NOTHING;
