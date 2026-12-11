-- Rollback of 046_qr_design_settings.
--
-- Drops the CHECKs first: dropping a column would take its constraints with it,
-- but being explicit keeps the intent readable and makes a partial apply
-- recoverable.

ALTER TABLE qr_codes DROP CONSTRAINT IF EXISTS qr_codes_error_correction_level_check;
ALTER TABLE qr_codes DROP CONSTRAINT IF EXISTS qr_codes_quiet_zone_check;
ALTER TABLE qr_codes DROP CONSTRAINT IF EXISTS qr_codes_logo_size_check;

ALTER TABLE qr_codes
    DROP COLUMN IF EXISTS gradient_enabled,
    DROP COLUMN IF EXISTS gradient_start,
    DROP COLUMN IF EXISTS gradient_end,
    DROP COLUMN IF EXISTS error_correction_level,
    DROP COLUMN IF EXISTS quiet_zone,
    DROP COLUMN IF EXISTS logo_size;
