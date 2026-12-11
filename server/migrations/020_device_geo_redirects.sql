-- Add device and geo redirect support to links table
ALTER TABLE links
ADD COLUMN IF NOT EXISTS android_redirect TEXT,
ADD COLUMN IF NOT EXISTS ios_redirect TEXT;

-- Create table for geo redirect rules
CREATE TABLE IF NOT EXISTS link_geo_rules (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id UUID NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    country_code VARCHAR(2) NOT NULL, -- ISO 3166-1 alpha-2 country code
    destination_url TEXT NOT NULL,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    CONSTRAINT unique_link_country UNIQUE (link_id, country_code)
);

-- Create index for fast lookup
CREATE INDEX IF NOT EXISTS idx_link_geo_rules_link_id ON link_geo_rules(link_id);
