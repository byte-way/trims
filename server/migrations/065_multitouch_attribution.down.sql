-- 065_multitouch_attribution.down.sql
-- Reverses 065. SAFE: these three tables hold only DERIVED data.
--
-- attribution_touches is rebuilt from conversions by the attribution-builder worker,
-- and attribution_build_state is just its cursor -- dropping both loses no source of
-- truth, only the multi-touch reports until the builder repopulates them.
-- anomalies loses detection history and acknowledgements, which are regenerated for
-- recent days on the next run.
--
-- Indexes go with their tables, so they are not dropped separately.

DROP TABLE IF EXISTS anomalies;
DROP TABLE IF EXISTS attribution_build_state;
DROP TABLE IF EXISTS attribution_touches;
