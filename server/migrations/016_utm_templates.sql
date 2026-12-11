-- migrations/016_utm_templates.sql
-- Add UTM templates table for reusable UTM parameters

CREATE TABLE IF NOT EXISTS utm_templates (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    source       TEXT,
    medium       TEXT,
    campaign     TEXT,
    term         TEXT,
    content      TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, name)
);

CREATE INDEX IF NOT EXISTS idx_utm_templates_workspace ON utm_templates(workspace_id);
