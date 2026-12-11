-- 066_bio_pages.down.sql
-- Reverses 066.
--
-- ⚠ DESTRUCTIVE: drops the entire Bio Pages product surface — every page, version,
-- product, order, customer, booking, email flow and Instagram connection. There is
-- no derived-data escape hatch here: bio_page_versions.schema_json IS the pages, and
-- bio_orders IS the sales record. Nothing regenerates it.
--
-- PREFER THE BINARY ROLLBACK. All of 066 is additive, so leaving the schema in place
-- costs nothing and breaks nothing on the old code path. Only run this if the schema
-- itself is implicated in a failure.
--
-- Order is reverse-dependency: children before parents. BOTH bio_pages FKs to
-- bio_page_versions are dropped first, because the two tables reference each other and
-- neither can be dropped while either constraint stands.
--
-- Missing the second one is not a silent problem: the DROP TABLE fails outright with
-- SQLSTATE 2BP01, which is how TestBioMigrationApplies caught it the moment
-- published_version_id was added.

BEGIN;

ALTER TABLE IF EXISTS bio_pages DROP CONSTRAINT IF EXISTS fk_bio_pages_current_version;
ALTER TABLE IF EXISTS bio_pages DROP CONSTRAINT IF EXISTS fk_bio_pages_published_version;

-- Partitions go with the parent, so the partitioned table is dropped as one unit.
DROP TABLE IF EXISTS bio_page_events;

DROP TABLE IF EXISTS bio_ai_generations;
DROP TABLE IF EXISTS bio_templates;

DROP TABLE IF EXISTS bio_autdm_events;
DROP TABLE IF EXISTS bio_autdm_rules;
DROP TABLE IF EXISTS bio_autdm_connections;

DROP TABLE IF EXISTS bio_email_broadcasts;
DROP TABLE IF EXISTS bio_email_flows;

DROP TABLE IF EXISTS bio_bookings;
DROP TABLE IF EXISTS bio_blocks;
DROP TABLE IF EXISTS bio_webhook_events;
DROP TABLE IF EXISTS bio_orders;
DROP TABLE IF EXISTS bio_customers;
DROP TABLE IF EXISTS bio_products;
DROP TABLE IF EXISTS bio_assets;
DROP TABLE IF EXISTS bio_page_versions;
DROP TABLE IF EXISTS bio_pages;

COMMIT;
