-- Add favicon_url to workspaces for white-label branding
ALTER TABLE workspaces
ADD COLUMN IF NOT EXISTS favicon_url TEXT;

-- Create index for fast white-label domain lookup
CREATE INDEX IF NOT EXISTS idx_workspaces_custom_dashboard_domain
ON workspaces(custom_dashboard_domain)
WHERE custom_dashboard_domain IS NOT NULL AND white_label = true;
