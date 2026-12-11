-- ============================================================================
-- Separate QR scans from link clicks.
--
-- THE PROBLEM: a QR code and its short link were the same URL, so every scan was
-- indistinguishable from a click. The QR list compensated by counting ALL
-- analytics_events for the link and calling the total "scans" -- meaning a link
-- with 1,000 clicks from social and a QR nobody had ever scanned reported 1,000
-- scans. A confidently wrong number, not a missing one.
--
-- WHY IT CANNOT BE DETECTED: there is no way to tell from an HTTP request that the
-- URL came off a QR code. There is no referrer, and most scanner apps hand the URL
-- to the system browser, so the request is identical to someone typing it. The
-- "from" simply does not exist in the protocol.
--
-- WHAT THE INDUSTRY DOES INSTEAD: encode a DIFFERENT URL in the QR, so the scan
-- becomes its own HTTP request on its own route and is countable with certainty.
-- BL.INK documents exactly this -- their QR URLs carry /q/ in the path to
-- distinguish them from the plain short link. The distinction is created at ENCODE
-- time rather than inferred at REQUEST time.
--
-- This column is what the /q/ route tags its events with.
--
-- ADDITIVE BY DESIGN. Existing printed QR codes encode the bare short link and
-- will keep resolving through the normal redirect forever; nothing can reach a
-- sticker already on a wall. Those scans stay counted as clicks, which is what
-- they are indistinguishable from. Scan data therefore begins at deploy, and that
-- is a property of physical media rather than a shortcoming of the schema.
-- ============================================================================

-- Postgres 11+ adds a NOT NULL column with a constant default without rewriting
-- the table, so this is safe on a large analytics_events. 'link' for every existing
-- row is the honest backfill: those events were requests to the short link, and
-- whether any of them originated from a scan is unknowable.
ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS channel TEXT NOT NULL DEFAULT 'link';

ALTER TABLE analytics_events
    DROP CONSTRAINT IF EXISTS analytics_events_channel_chk;

ALTER TABLE analytics_events
    ADD CONSTRAINT analytics_events_channel_chk
    CHECK (channel IN ('link', 'qr'));

-- Scan counts are always filtered by short_code AND channel, so the index leads
-- with short_code to stay useful for the existing per-link queries too.
CREATE INDEX IF NOT EXISTS idx_analytics_events_channel
    ON analytics_events (short_code, channel, created_at DESC);
