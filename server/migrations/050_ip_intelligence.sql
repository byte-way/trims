-- 050_ip_intelligence.sql
-- ─────────────────────────────────────────────────────────────────────────────
-- Make IP reputation expressible, and store it once per address.
--
-- Two problems with the previous model:
--
--   1. is_vpn was BOOLEAN NOT NULL DEFAULT FALSE, so "we checked and it's clean"
--      and "we never checked" were the same value. Every unclassified click
--      counted as confidently-not-VPN, which is how the dashboard reported a
--      trustworthy-looking 0%.
--
--   2. Reputation was denormalised onto every event. 5,000 clicks from one
--      address meant 5,000 copies of the same verdict, and no way to record a
--      classification without touching event rows.
--
-- vpn_status fixes (1); the ip_intelligence dimension fixes (2).
-- ─────────────────────────────────────────────────────────────────────────────

-- ── 1. Per-event status ──────────────────────────────────────────────────────
-- Postgres 11+ adds a NOT NULL column with a constant default without rewriting
-- the table, so this is safe on a large analytics_events.
ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS vpn_status TEXT NOT NULL DEFAULT 'unknown';

ALTER TABLE analytics_events
    DROP CONSTRAINT IF EXISTS analytics_events_vpn_status_chk;
ALTER TABLE analytics_events
    ADD CONSTRAINT analytics_events_vpn_status_chk
    CHECK (vpn_status IN ('unknown', 'clean', 'vpn', 'proxy', 'tor', 'hosting'));

-- Historical rows: is_vpn = true was a real positive, so preserve it. Everything
-- else becomes 'unknown' rather than 'clean' -- we genuinely do not know whether
-- those addresses were ever classified, and claiming otherwise would bake the
-- original bug into the data.
UPDATE analytics_events
   SET vpn_status = 'vpn'
 WHERE is_vpn = TRUE AND vpn_status = 'unknown';

-- Coverage and rate queries filter on this constantly.
CREATE INDEX IF NOT EXISTS idx_analytics_events_vpn_status
    ON analytics_events(short_code, vpn_status);

-- ── 2. IP intelligence dimension ─────────────────────────────────────────────
-- Keyed on the SALTED HASH of the address, matching analytics_events.ip. Raw IPs
-- are never stored anywhere, so this preserves the existing privacy posture.
CREATE TABLE IF NOT EXISTS ip_intelligence (
    ip_hash       TEXT        PRIMARY KEY,
    status        TEXT        NOT NULL DEFAULT 'unknown',
    source        TEXT,
    asn           BIGINT      NOT NULL DEFAULT 0,
    asn_org       TEXT,
    is_proxy      BOOLEAN     NOT NULL DEFAULT FALSE,
    is_hosting    BOOLEAN     NOT NULL DEFAULT FALSE,
    classified_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    -- Reputation goes stale: an address that was a VPN exit last quarter may be
    -- residential now. Rows past expires_at should be re-resolved.
    expires_at    TIMESTAMPTZ NOT NULL DEFAULT NOW() + INTERVAL '30 days',
    CONSTRAINT ip_intelligence_status_chk
        CHECK (status IN ('unknown', 'clean', 'vpn', 'proxy', 'tor', 'hosting'))
);

CREATE INDEX IF NOT EXISTS idx_ip_intelligence_expires
    ON ip_intelligence(expires_at);

CREATE INDEX IF NOT EXISTS idx_ip_intelligence_status
    ON ip_intelligence(status) WHERE status <> 'clean';
