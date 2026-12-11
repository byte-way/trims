-- Reverses 085. Drops the extra QR design options; the flat design columns are
-- untouched, so every code falls back to the design it had before 085.
ALTER TABLE qr_codes DROP CONSTRAINT IF EXISTS qr_codes_design_extra_size_check;
ALTER TABLE qr_codes DROP CONSTRAINT IF EXISTS qr_codes_design_extra_object_check;
ALTER TABLE qr_codes DROP COLUMN IF EXISTS design_extra;
