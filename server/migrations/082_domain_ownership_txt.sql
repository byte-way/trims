-- A custom domain that another workspace held before must prove ownership with
-- the TXT token. Pointing DNS at TRIMS is not enough for it: a domain removed
-- from TRIMS usually still points here, so "it resolves to us" no longer says
-- who controls it. Set when a removed domain is revived for a different
-- workspace, or an unverified one is taken over; read by the verify endpoint.
ALTER TABLE domains ADD COLUMN IF NOT EXISTS ownership_txt_required BOOLEAN NOT NULL DEFAULT FALSE;
