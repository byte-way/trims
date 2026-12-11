-- ─────────────────────────────────────────────────────────────────────────────
-- 046. QR design settings
--
-- The QR builder collects a gradient, an error-correction level, a quiet-zone
-- width and a logo size, but qr_codes had nowhere to put them. Every save
-- silently dropped those choices, so reopening a saved QR showed builder
-- defaults instead of the design the user had actually created.
--
-- Backward compatibility: every column is either nullable or NOT NULL with a
-- DEFAULT, so the ALTER backfills existing rows in place. An old QR reads back
-- as "no gradient, medium error correction, quiet zone 2, logo 24" — exactly the
-- builder's default state, which is what those rows were already rendered with.
-- ─────────────────────────────────────────────────────────────────────────────

ALTER TABLE qr_codes
    -- Gradient is off for every pre-existing row; the DEFAULT backfills them.
    ADD COLUMN IF NOT EXISTS gradient_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    -- Endpoint colours only mean anything when gradient_enabled is true, so they
    -- stay nullable rather than carrying a fake default.
    ADD COLUMN IF NOT EXISTS gradient_start   TEXT,
    ADD COLUMN IF NOT EXISTS gradient_end     TEXT,
    -- QR error correction: L(~7%) M(~15%) Q(~25%) H(~30%). 'M' matches both the
    -- builder default and the qrcode.Medium used by the PNG renderer.
    ADD COLUMN IF NOT EXISTS error_correction_level TEXT NOT NULL DEFAULT 'M',
    -- Quiet zone in modules. The spec calls for 4; the builder defaults to 2.
    ADD COLUMN IF NOT EXISTS quiet_zone       INTEGER NOT NULL DEFAULT 2,
    -- Logo overlay size in px, relative to the rendered QR.
    ADD COLUMN IF NOT EXISTS logo_size        INTEGER NOT NULL DEFAULT 24;

-- Normalise before constraining. The ALTER above defaults existing rows to valid
-- values, so this is defensive only — but it has to run BEFORE the CHECKs, since
-- a single out-of-range row would make ADD CONSTRAINT fail outright.
UPDATE qr_codes
   SET error_correction_level = 'M'
 WHERE error_correction_level IS NULL
    OR error_correction_level NOT IN ('L', 'M', 'Q', 'H');

UPDATE qr_codes SET quiet_zone = 2  WHERE quiet_zone IS NULL OR quiet_zone < 0  OR quiet_zone > 20;
UPDATE qr_codes SET logo_size  = 24 WHERE logo_size  IS NULL OR logo_size  < 0  OR logo_size  > 512;

-- Guarded so a re-run can't fail on an already-present constraint. (The runner
-- skips applied migrations, but 012 shows this table also gets touched by
-- idempotent ALTERs, so stay consistent with that style.)
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'qr_codes_error_correction_level_check') THEN
        ALTER TABLE qr_codes
            ADD CONSTRAINT qr_codes_error_correction_level_check
            CHECK (error_correction_level IN ('L', 'M', 'Q', 'H'));
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'qr_codes_quiet_zone_check') THEN
        ALTER TABLE qr_codes
            ADD CONSTRAINT qr_codes_quiet_zone_check
            CHECK (quiet_zone BETWEEN 0 AND 20);
    END IF;

    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'qr_codes_logo_size_check') THEN
        ALTER TABLE qr_codes
            ADD CONSTRAINT qr_codes_logo_size_check
            CHECK (logo_size BETWEEN 0 AND 512);
    END IF;
END $$;
