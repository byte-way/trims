-- ============================================================================
-- Separate "is a bot" from "was filtered out".
--
-- THE PROBLEM: is_bot carries two meanings at once. internal/analytics/ingestion.go
-- classifies the user agent, then throws the answer away when the link has bot
-- filtering switched off:
--
--     isBot := IsBotUA(c.UserAgent)
--     if c.BotFilterDisabled { isBot = false }
--
-- That is correct behaviour for the toggle -- its whole purpose is to keep bot
-- traffic in the numbers -- but it means is_bot records the ACTION taken, not the
-- classification. The detection result is discarded and cannot be recovered.
--
-- WHAT IT BROKE: the analytics traffic-quality panel derives "% human" from is_bot,
-- so on a link with filtering off it reported "100% human traffic, 0 bot clicks
-- filtered" while the Device type donut on the same screen read "bot 99.0%". Both
-- were faithful to their own source. The panel's claim could not be wrong, because
-- nothing it looked at could contradict it.
--
-- The device and browser columns were the only surviving evidence, and only because
-- the user-agent parser writes them independently of the toggle.
--
-- WHY A NEW COLUMN RATHER THAN REDEFINING is_bot: roughly forty queries use
-- `NOT COALESCE(is_bot,false)` as the human-only predicate, and every one of them
-- means "the rows this workspace chose to count". Redefining is_bot as detection
-- would silently change the value of every existing metric -- clicks, sessions,
-- funnels, dark social, geography -- for every link with filtering off. That is a
-- product decision, not a schema fix, so is_bot keeps its current meaning and the
-- lost information gets a home of its own.
--
--   is_bot       -> excluded from analytics (unchanged, every existing query is correct)
--   bot_detected -> the user agent was a bot, regardless of what was done about it
--
-- A filtered bot is both. An unfiltered bot is only the second.
-- ============================================================================

-- Postgres 11+ adds a NOT NULL column with a constant default without rewriting the
-- table, so this is safe on a large analytics_events.
ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS bot_detected BOOLEAN NOT NULL DEFAULT false;

-- ── Backfill ────────────────────────────────────────────────────────────────
--
-- Three sources of evidence, in descending confidence:
--
--   1. is_bot = true. The classifier said bot and the row was filtered. Certain.
--   2. device labelled bot. The user-agent parser's own verdict, written on every
--      row regardless of the toggle. This is the evidence that survived, and it is
--      what the UI had to fall back on reading directly.
--   3. browser = 'Bot'. The same parser, same verdict, different column. Included
--      because the two are written from one parse and a row with either is a bot.
--
-- Case-insensitive and trimmed: these columns are free-form TEXT and 'Bot', 'bot'
-- and 'BOT' have all been written by different parser versions.
--
-- Rows where the UA was a bot but the parser labelled the device something else are
-- not recoverable and stay false. That is an honest gap rather than a guess:
-- re-parsing stored user agents would apply today's bot list to historical traffic
-- and silently reclassify it.
UPDATE analytics_events
   SET bot_detected = true
 WHERE bot_detected = false
   AND (
        COALESCE(is_bot, false) = true
     OR lower(btrim(COALESCE(device, ''))) IN ('bot', 'crawler', 'spider', 'robot')
     OR lower(btrim(COALESCE(browser, ''))) IN ('bot', 'crawler', 'spider', 'robot')
   );

-- Counted per link over a period, exactly like the other quality metrics, so the
-- index leads with short_code and carries created_at for the range scan.
CREATE INDEX IF NOT EXISTS idx_analytics_events_bot_detected
    ON analytics_events (short_code, bot_detected, created_at DESC);
