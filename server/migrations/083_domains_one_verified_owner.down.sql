-- Drops only the index. Rows that 083 set back to unverified stay unverified on
-- purpose: re-verifying a demoted duplicate would reopen the takeover. Their
-- previous state is in domains_083_demoted (kept for review; drop it by hand
-- once nobody needs it).
DROP INDEX IF EXISTS idx_domains_one_verified_host;
