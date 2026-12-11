-- Platform-wide operator settings: kill switches and the status banner.
--
-- Why a table rather than environment variables: an abuse wave has to be
-- stoppable in seconds, by a person, from the console. An env var needs a deploy
-- (or at least an ssh session and a service restart), and a restart is the one
-- thing you do not want to be doing while under attack.
--
-- Why not Redis-only: these must survive a Redis restart. A pause that silently
-- lifts itself because a cache was flushed is worse than no pause at all, since
-- the operator has already moved on believing the door is shut. The app caches
-- reads in-process for a few seconds, so the steady-state cost is one query per
-- instance per interval.
--
-- Single-row-per-key with a jsonb value, so a flag can gain structure (a reason
-- string, an expiry) without another migration.

CREATE TABLE IF NOT EXISTS platform_settings (
    key         TEXT PRIMARY KEY,
    value       JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Seeded explicitly so the console can render every switch with a known default
-- instead of inferring "absent means off" — the two are the same here, but an
-- absent row cannot carry the audit columns that say who last touched it.
INSERT INTO platform_settings (key, value) VALUES
    ('signups_paused',        '{"enabled": false, "reason": ""}'::jsonb),
    ('link_creation_paused',  '{"enabled": false, "reason": ""}'::jsonb),
    ('anonymous_shorten_off', '{"enabled": false, "reason": ""}'::jsonb),
    ('status_banner',         '{"enabled": false, "message": "", "level": "info"}'::jsonb)
ON CONFLICT (key) DO NOTHING;
