-- 078: mark operator impersonation links.
--
-- Operator "sign in as" links are minted into magic_link_tokens. Without a
-- marker they produced an ordinary 30-day session indistinguishable from the
-- user's own. impersonated_by lets verify issue a short, non-refreshable,
-- restricted session that carries the operator's id.
--
-- Additive and nullable: existing rows and normal magic links are unaffected.
ALTER TABLE magic_link_tokens
    ADD COLUMN IF NOT EXISTS impersonated_by UUID REFERENCES users(id) ON DELETE SET NULL;
