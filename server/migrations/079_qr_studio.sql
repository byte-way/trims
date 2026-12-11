-- 079: QR Studio — one saved design per link, and workspace design presets.
--
-- Why a table and not a column on links: the redirect hot path reads links, and a
-- design can carry an uploaded logo of up to 2 MB. Keeping it out of the links row
-- keeps every redirect lookup the size it is today.
--
-- Why not qr_codes: that table holds standalone named QR codes from the /qr page,
-- can hold several rows per link, and stores the design as fixed columns. The
-- studio needs exactly one design per link and the full renderer option set,
-- which changes faster than a column-per-option schema can follow.

CREATE TABLE IF NOT EXISTS link_qr_designs (
    link_id      UUID        PRIMARY KEY REFERENCES links(id) ON DELETE CASCADE,
    workspace_id UUID        REFERENCES workspaces(id) ON DELETE CASCADE,
    -- The public render payload (snake_case), WITHOUT the logo bytes.
    design       JSONB       NOT NULL DEFAULT '{}'::jsonb,
    -- An uploaded logo as a data: URI. Separate so the design can be listed and
    -- diffed cheaply and so the size bound below is explicit.
    logo_data    TEXT,
    updated_by   UUID,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT link_qr_designs_design_obj CHECK (jsonb_typeof(design) = 'object'),
    CONSTRAINT link_qr_designs_design_size CHECK (octet_length(design::text) <= 16384),
    -- 2 MB of image is ~2.8 MB as base64.
    CONSTRAINT link_qr_designs_logo_size CHECK (logo_data IS NULL OR octet_length(logo_data) <= 2900000)
);

CREATE INDEX IF NOT EXISTS idx_link_qr_designs_workspace ON link_qr_designs (workspace_id);

CREATE TABLE IF NOT EXISTS qr_design_presets (
    id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID        NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name         TEXT        NOT NULL,
    design       JSONB       NOT NULL,
    logo_data    TEXT,
    created_by   UUID,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT qr_design_presets_name_len CHECK (char_length(name) BETWEEN 1 AND 60),
    CONSTRAINT qr_design_presets_design_obj CHECK (jsonb_typeof(design) = 'object'),
    CONSTRAINT qr_design_presets_design_size CHECK (octet_length(design::text) <= 16384),
    CONSTRAINT qr_design_presets_logo_size CHECK (logo_data IS NULL OR octet_length(logo_data) <= 2900000)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_qr_design_presets_name
    ON qr_design_presets (workspace_id, lower(name));
