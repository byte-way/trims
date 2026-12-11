-- 041_platform_admin.sql
--
-- Platform operator ("super admin") console, inspired by Dub's internal admin
-- portal. Access is a dedicated identity separate from workspace RBAC:
--   * platform_role = NULL         -> normal user (no admin access; portal is hidden)
--   * platform_role = 'support'    -> read + safety actions (search, view, link takedown)
--   * platform_role = 'superadmin' -> everything, incl. impersonation, ban, plan override
--
-- Every admin API route re-verifies this role (defense in depth); the portal
-- returns 404 to non-admins so its existence isn't revealed.

ALTER TABLE users ADD COLUMN IF NOT EXISTS platform_role TEXT
    CHECK (platform_role IN ('support', 'superadmin'));

-- Dedicated, workspace-independent audit trail for privileged operator actions.
CREATE TABLE IF NOT EXISTS admin_audit_logs (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_user_id  UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_email    TEXT NOT NULL,
    action         TEXT NOT NULL,           -- e.g. 'user.impersonate', 'user.ban', 'plan.override'
    target_type    TEXT NOT NULL,           -- 'user' | 'workspace' | 'link'
    target_id      TEXT,
    target_label   TEXT,                    -- human-readable (email / slug / short_code)
    metadata       JSONB,
    ip_address     TEXT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_admin_audit_logs_created ON admin_audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_admin_audit_logs_actor ON admin_audit_logs(actor_user_id);

-- Email blocklist: banned addresses cannot re-register (Dub-style ban).
CREATE TABLE IF NOT EXISTS banned_emails (
    email      TEXT PRIMARY KEY,
    reason     TEXT,
    banned_by  UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
