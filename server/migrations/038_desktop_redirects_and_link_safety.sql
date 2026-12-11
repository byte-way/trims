-- 038_desktop_redirects_and_link_safety.sql
--
-- The Create-a-link modal exposes desktop-OS device redirects (macOS / Windows
-- / Linux) and per-link "Malware scan" + "Bot filtering" toggles, but the
-- backing columns never existed — the modal collected the values and dropped
-- them. This adds the columns so those controls actually take effect.
--
--   * macos_redirect / windows_redirect / linux_redirect: per-OS destination
--     overrides, mirroring the existing android_redirect / ios_redirect.
--   * malware_scan_enabled: when false, skip Safe Browsing block at creation
--     and the per-click recheck on redirect for this link.
--   * bot_filter_enabled: when false, bot clicks on this link are counted as
--     normal traffic instead of being excluded from analytics.

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS macos_redirect       TEXT,
    ADD COLUMN IF NOT EXISTS windows_redirect     TEXT,
    ADD COLUMN IF NOT EXISTS linux_redirect       TEXT,
    ADD COLUMN IF NOT EXISTS malware_scan_enabled BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS bot_filter_enabled   BOOLEAN NOT NULL DEFAULT true;
