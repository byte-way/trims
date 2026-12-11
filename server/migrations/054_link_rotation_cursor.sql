-- Link rotation: make the feature actually rotate.
--
-- POST /api/links/:id/rotation has always stored its configuration correctly --
-- links.rotation_enabled plus the ordered rows in link_rotation_urls -- and the
-- link detail endpoint reads it back, so the dashboard showed rotation as on.
-- But the redirect path never looked at either. It selected ab_enabled and
-- resolved A/B variants, and had no rotation branch at all, so every visitor to a
-- "rotating" link was sent to the link's own original_url. The toggle sold as
-- "Round-robin between multiple URLs" was inert end to end.
--
-- Round-robin needs somewhere to remember whose turn it is. click_count is not
-- usable for this: it is incremented asynchronously through the write queue, so
-- several redirects can read the same value and hand out the same URL.
--
-- rotation_cursor is advanced synchronously with UPDATE ... RETURNING on the
-- redirect path, which is atomic under concurrency and gives exact round-robin
-- rather than an approximation. The extra write only happens for links that have
-- rotation switched on.
ALTER TABLE links
    ADD COLUMN IF NOT EXISTS rotation_cursor BIGINT NOT NULL DEFAULT 0;

-- Partial index: rotation is a per-link opt-in, so the vast majority of rows are
-- irrelevant here and should not pay for the index. Migration 053 cut this table
-- from 21 indexes to 15 precisely because index writes, not reads, were the
-- bottleneck, so this stays as narrow as possible.
CREATE INDEX IF NOT EXISTS idx_links_rotation_enabled
    ON links (id)
    WHERE rotation_enabled = TRUE AND deleted_at IS NULL;

COMMENT ON COLUMN links.rotation_cursor IS
    'Round-robin position for link_rotation_urls. Advanced atomically on each redirect of a rotation-enabled link.';
