-- 085. QR design options beyond the flat columns
--
-- The QR builder now offers what QR Studio does: a circular code, its own corner
-- colours and corner-centre shape, gradient type, angle and a middle colour, a
-- transparent or gradient background, and a logo margin and backing plate.
-- qr_codes has a column for none of them, so a standalone code (which has no
-- Studio design to fall back on) lost all of them on save.
--
-- One JSONB object instead of ten columns. The Go handler decodes it into a fixed
-- struct (qrDesignExtra), which is the allow-list: unknown keys are dropped and
-- every value is bounded before it is written. The CHECKs are the backstop.
--
-- Backward compatibility: ADD COLUMN ... NOT NULL DEFAULT with a constant is a
-- metadata-only change on PostgreSQL 11+, so there is no table rewrite. Every
-- existing row reads back as {}, which the builder renders exactly as before, and
-- the previous binary never names the column, so a rollback needs no down step.

ALTER TABLE qr_codes
    ADD COLUMN IF NOT EXISTS design_extra JSONB NOT NULL DEFAULT '{}'::jsonb;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'qr_codes_design_extra_object_check') THEN
        ALTER TABLE qr_codes
            ADD CONSTRAINT qr_codes_design_extra_object_check
            CHECK (jsonb_typeof(design_extra) = 'object');
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'qr_codes_design_extra_size_check') THEN
        ALTER TABLE qr_codes
            ADD CONSTRAINT qr_codes_design_extra_size_check
            CHECK (octet_length(design_extra::text) <= 4096);
    END IF;
END $$;
