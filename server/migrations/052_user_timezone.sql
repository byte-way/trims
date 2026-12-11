-- Give the timezone preference somewhere to live.
--
-- Settings offered a timezone picker whose only effect was
-- localStorage.setItem("pref:timezone", ...) — nothing read it back, so choosing
-- a zone did nothing at all. Storing it on the user is what makes it follow them
-- between browsers and devices, and what will let server-generated output (PDF
-- reports, scheduled emails) render times in the reader's zone rather than UTC.
--
-- NULL means "not chosen": the UI then falls back to the zone the browser
-- reports, which is the correct default and better than pinning everyone to
-- America/New_York the way the old picker's initial state did.
--
-- Deliberately no CHECK constraint on the value. The IANA zone database changes
-- a few times a year — zones are added, and some are renamed with the old name
-- kept as a link. A constraint listing today's zones would reject a legitimate
-- value in two years' time, and Postgres cannot validate against the system tzdb
-- in a CHECK. The API validates instead, where the list can be updated.
ALTER TABLE users
  ADD COLUMN IF NOT EXISTS timezone TEXT;

COMMENT ON COLUMN users.timezone IS
  'IANA time zone name (e.g. Europe/London) for rendering dates to this user. NULL = use the browser''s zone.';
