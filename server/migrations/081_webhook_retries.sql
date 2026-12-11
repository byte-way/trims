-- 081: webhook delivery attempts (retries 1s/5s/25s) + per-config/event linkage.
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS attempt   INT NOT NULL DEFAULT 1;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS config_id UUID;
ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS event_id  TEXT;
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_config ON webhook_deliveries(config_id, created_at DESC) WHERE config_id IS NOT NULL;

-- Postbacks can be signed with the same Trims-Signature scheme.
ALTER TABLE postback_configs ADD COLUMN IF NOT EXISTS secret TEXT;
