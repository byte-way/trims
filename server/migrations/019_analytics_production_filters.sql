ALTER TABLE analytics_events
    ADD COLUMN IF NOT EXISTS language TEXT;

CREATE INDEX IF NOT EXISTS idx_analytics_events_language
    ON analytics_events(language)
    WHERE language IS NOT NULL;

CREATE INDEX IF NOT EXISTS idx_analytics_events_shortcode_language_created
    ON analytics_events(short_code, language, created_at DESC)
    WHERE language IS NOT NULL;
