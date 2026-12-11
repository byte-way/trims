-- Migration 025: Seed plans table with real plan data
-- This is required for user_subscriptions JOIN plans queries to work.
-- Updated to match existing schema with boolean feature flags.

INSERT INTO plans (name, max_links_per_day, custom_domain_enabled, analytics_level, api_access, bulk_shortening, priority_support, custom_alias_enabled, qr_code_enabled, max_links_total, ab_testing_enabled, geo_routing_enabled, csv_import_enabled, white_label_enabled)
VALUES
  (
    'basic',
    1000,
    TRUE,
    'advanced',
    TRUE,
    TRUE,
    FALSE,
    TRUE,
    TRUE,
    500,
    FALSE,
    TRUE,
    TRUE,
    FALSE
  ),
  (
    'pro',
    5000,
    TRUE,
    'advanced',
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    2000,
    FALSE,
    TRUE,
    TRUE,
    FALSE
  ),
  (
    'intermediate',
    100000,
    TRUE,
    'advanced',
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    0,
    TRUE,
    TRUE,
    TRUE,
    FALSE
  ),
  (
    'advanced',
    20000,
    TRUE,
    'advanced',
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    TRUE,
    0,
    TRUE,
    TRUE,
    TRUE,
    TRUE
  )
ON CONFLICT (name) DO UPDATE SET
    max_links_per_day = EXCLUDED.max_links_per_day,
    custom_domain_enabled = EXCLUDED.custom_domain_enabled,
    analytics_level = EXCLUDED.analytics_level,
    api_access = EXCLUDED.api_access,
    bulk_shortening = EXCLUDED.bulk_shortening,
    priority_support = EXCLUDED.priority_support,
    custom_alias_enabled = EXCLUDED.custom_alias_enabled,
    qr_code_enabled = EXCLUDED.qr_code_enabled,
    max_links_total = EXCLUDED.max_links_total,
    ab_testing_enabled = EXCLUDED.ab_testing_enabled,
    geo_routing_enabled = EXCLUDED.geo_routing_enabled,
    csv_import_enabled = EXCLUDED.csv_import_enabled,
    white_label_enabled = EXCLUDED.white_label_enabled,
    updated_at = NOW();
