CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS workspaces (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),

    owner_id UUID NOT NULL
        REFERENCES users(id)
        ON DELETE CASCADE,

    name TEXT NOT NULL,

    slug TEXT NOT NULL UNIQUE
        CHECK (slug ~ '^[a-z0-9-]+$'),

    plan TEXT NOT NULL DEFAULT 'free'
        CHECK (
            plan IN (
                'free',
                'basic',
                'pro',
                'intermediate',
                'advanced',
                'enterprise'
            )
        ),

    description TEXT,

    logo_url TEXT,

    brand_color TEXT NOT NULL DEFAULT '#0A0A0A',

    white_label BOOLEAN NOT NULL DEFAULT FALSE,

    custom_dashboard_domain TEXT,

    custom_email_domain TEXT,

    parent_workspace_id UUID
        REFERENCES workspaces(id),

    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    deleted_at TIMESTAMPTZ
);

-- Active workspaces lookup
CREATE INDEX IF NOT EXISTS idx_workspaces_owner_active
    ON workspaces(owner_id, created_at DESC)
    WHERE deleted_at IS NULL;

-- Soft-delete cleanup/query support
CREATE INDEX IF NOT EXISTS idx_workspaces_deleted_at
    ON workspaces(deleted_at)
    WHERE deleted_at IS NOT NULL;

-- Slug lookup optimization
CREATE INDEX IF NOT EXISTS idx_workspaces_slug
    ON workspaces(slug);

-- Parent-child hierarchy optimization
CREATE INDEX IF NOT EXISTS idx_workspaces_parent
    ON workspaces(parent_workspace_id)
    WHERE parent_workspace_id IS NOT NULL;