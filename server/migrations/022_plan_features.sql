-- Add feature gate columns to plans table
ALTER TABLE plans
ADD COLUMN IF NOT EXISTS max_links_total INT DEFAULT 0,  -- 0 means unlimited
ADD COLUMN IF NOT EXISTS ab_testing_enabled BOOLEAN NOT NULL DEFAULT FALSE,
ADD COLUMN IF NOT EXISTS geo_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE,
ADD COLUMN IF NOT EXISTS csv_import_enabled BOOLEAN NOT NULL DEFAULT FALSE,
ADD COLUMN IF NOT EXISTS white_label_enabled BOOLEAN NOT NULL DEFAULT FALSE;

-- Update existing plans with sensible defaults
UPDATE plans SET
    max_links_total = CASE name
        WHEN 'free' THEN 25
        WHEN 'starter' THEN 100
        WHEN 'basic' THEN 500
        WHEN 'pro' THEN 2000
        WHEN 'advanced' THEN 0  -- unlimited
        ELSE 25
    END,
    ab_testing_enabled = CASE WHEN name IN ('advanced') THEN TRUE ELSE FALSE END,
    geo_routing_enabled = CASE WHEN name IN ('basic', 'pro', 'advanced') THEN TRUE ELSE FALSE END,
    csv_import_enabled = CASE WHEN name IN ('basic', 'pro', 'advanced') THEN TRUE ELSE FALSE END,
    white_label_enabled = CASE WHEN name IN ('advanced') THEN TRUE ELSE FALSE END
WHERE max_links_total IS NULL OR max_links_total = 0;
