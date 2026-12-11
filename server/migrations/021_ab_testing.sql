-- Add A/B testing support
ALTER TABLE links
ADD COLUMN IF NOT EXISTS ab_enabled BOOLEAN DEFAULT false;

CREATE TABLE IF NOT EXISTS link_ab_variants (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    link_id UUID NOT NULL REFERENCES links(id) ON DELETE CASCADE,
    destination_url TEXT NOT NULL,
    weight INTEGER NOT NULL DEFAULT 50,  -- percentage weight
    name VARCHAR(100),
    click_count INTEGER DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    CONSTRAINT valid_weight CHECK (weight >= 0 AND weight <= 100)
);

-- Create index for fast lookup
CREATE INDEX IF NOT EXISTS idx_link_ab_variants_link_id ON link_ab_variants(link_id);
