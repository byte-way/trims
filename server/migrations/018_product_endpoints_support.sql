CREATE TABLE IF NOT EXISTS team_invitations (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    email        TEXT        NOT NULL,
    role         TEXT        NOT NULL CHECK (role IN ('owner','admin','editor','viewer','client')),
    token_hash   TEXT        UNIQUE NOT NULL,
    invited_by   UUID        REFERENCES users(id),
    status       TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','expired','revoked')),
    expires_at   TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '48 hours'),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, email, status)
);

CREATE INDEX IF NOT EXISTS idx_team_invitations_workspace ON team_invitations(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_team_invitations_token ON team_invitations(token_hash);

CREATE TABLE IF NOT EXISTS reports (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    created_by   UUID        REFERENCES users(id),
    name         TEXT        NOT NULL,
    report_type  TEXT        NOT NULL DEFAULT 'performance' CHECK (report_type IN ('performance','analytics_export','campaign','client','custom')),
    format       TEXT        NOT NULL DEFAULT 'pdf' CHECK (format IN ('pdf','csv','json')),
    status       TEXT        NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','generating','ready','failed')),
    file_url     TEXT,
    file_size    BIGINT,
    parameters   JSONB       NOT NULL DEFAULT '{}'::jsonb,
    generated_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_reports_workspace ON reports(workspace_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_reports_status ON reports(status) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS notifications (
    id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id           UUID        REFERENCES users(id) ON DELETE CASCADE,
    notification_type TEXT        NOT NULL,
    title             TEXT        NOT NULL,
    body              TEXT        NOT NULL DEFAULT '',
    href              TEXT        NOT NULL DEFAULT '',
    read_at           TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at        TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_notifications_user ON notifications(user_id, created_at DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_notifications_workspace ON notifications(workspace_id, created_at DESC) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS activity_events (
    id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    user_id       UUID        REFERENCES users(id) ON DELETE SET NULL,
    activity_type TEXT        NOT NULL,
    label         TEXT        NOT NULL,
    detail        TEXT        NOT NULL DEFAULT '',
    metadata      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_activity_events_workspace ON activity_events(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_activity_events_user ON activity_events(user_id, created_at DESC);

ALTER TABLE qr_codes
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW();

CREATE INDEX IF NOT EXISTS idx_campaign_links_link ON campaign_links(link_id);
