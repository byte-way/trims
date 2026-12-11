-- 071_product_surface.down.sql
--
-- Drops the product-surface preference and onboarding intent.
--
-- Safe to roll back: nothing depends on these columns being present. The resolver treats a
-- missing preference as "infer from what the account has", which is the same behaviour as a
-- NULL, so the application keeps working with the columns gone -- it simply stops
-- remembering which product each user prefers.

BEGIN;

ALTER TABLE users
    DROP COLUMN IF EXISTS product_surface,
    DROP COLUMN IF EXISTS onboarding_intent,
    DROP COLUMN IF EXISTS onboarded_at;

COMMIT;
