-- Link health monitoring columns
ALTER TABLE links
  ADD COLUMN IF NOT EXISTS health_status TEXT DEFAULT 'unknown',
  ADD COLUMN IF NOT EXISTS health_status_code INT,
  ADD COLUMN IF NOT EXISTS last_health_check TIMESTAMPTZ;

CREATE INDEX idx_links_health_check ON links(last_health_check) WHERE health_status = 'broken';
