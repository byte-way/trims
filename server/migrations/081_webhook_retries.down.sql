DROP INDEX IF EXISTS idx_webhook_deliveries_config;
ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS event_id;
ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS config_id;
ALTER TABLE webhook_deliveries DROP COLUMN IF EXISTS attempt;
ALTER TABLE postback_configs DROP COLUMN IF EXISTS secret;
