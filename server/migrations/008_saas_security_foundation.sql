CREATE TABLE IF NOT EXISTS plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL UNIQUE,
    max_links_per_day INT NOT NULL CHECK (max_links_per_day > 0),
    custom_domain_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    analytics_level TEXT NOT NULL DEFAULT 'basic' CHECK (analytics_level IN ('basic', 'advanced')),
    api_access BOOLEAN NOT NULL DEFAULT FALSE,
    bulk_shortening BOOLEAN NOT NULL DEFAULT FALSE,
    priority_support BOOLEAN NOT NULL DEFAULT FALSE,
    custom_alias_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    qr_code_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plan_id UUID NOT NULL REFERENCES plans(id) ON DELETE RESTRICT,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'trialing', 'past_due', 'canceled', 'expired')),
    current_period_start TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    current_period_end TIMESTAMPTZ,
    cancel_at_period_end BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_subscriptions_active_lookup
    ON user_subscriptions(user_id, status, current_period_end DESC);

CREATE TABLE IF NOT EXISTS ip_bans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_hash TEXT NOT NULL,
    reason TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_ip_bans_subject_active
    ON ip_bans(subject_hash, expires_at DESC);

CREATE TABLE IF NOT EXISTS abuse_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_hash TEXT NOT NULL,
    fingerprint_hash TEXT,
    event_type TEXT NOT NULL,
    target_value TEXT,
    event_count INT NOT NULL DEFAULT 1 CHECK (event_count > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_abuse_events_subject_created
    ON abuse_events(subject_hash, created_at DESC);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_abuse_events_fingerprint_created
    ON abuse_events(fingerprint_hash, created_at DESC)
    WHERE fingerprint_hash IS NOT NULL;

CREATE TABLE IF NOT EXISTS auth_login_attempts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    subject_hash TEXT NOT NULL,
    attempt_count INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    locked_until TIMESTAMPTZ,
    last_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_auth_login_attempts_subject
    ON auth_login_attempts(subject_hash);

CREATE TABLE IF NOT EXISTS link_password_attempts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    short_code TEXT NOT NULL REFERENCES links(short_code) ON DELETE CASCADE,
    subject_hash TEXT NOT NULL,
    attempt_count INT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    captcha_required BOOLEAN NOT NULL DEFAULT FALSE,
    locked_until TIMESTAMPTZ,
    last_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (short_code, subject_hash)
);

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_link_password_attempts_code_subject
    ON link_password_attempts(short_code, subject_hash);

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email_verified BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email_verification_token TEXT;

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS email_verification_sent_at TIMESTAMPTZ;

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS password_attempt_subject_hash TEXT;

ALTER TABLE links
    ADD COLUMN IF NOT EXISTS password_captcha_required BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_links_password_attempt_subject_hash
    ON links(password_attempt_subject_hash)
    WHERE password_attempt_subject_hash IS NOT NULL;

INSERT INTO plans (name, max_links_per_day, custom_domain_enabled, analytics_level, api_access, bulk_shortening, priority_support, custom_alias_enabled, qr_code_enabled)
VALUES
    ('free', 50, FALSE, 'basic', FALSE, FALSE, FALSE, FALSE, FALSE),
    ('starter', 250, FALSE, 'advanced', FALSE, TRUE, FALSE, TRUE, TRUE),
    ('basic', 1000, TRUE, 'advanced', TRUE, TRUE, FALSE, TRUE, TRUE),
    ('pro', 5000, TRUE, 'advanced', TRUE, TRUE, TRUE, TRUE, TRUE),
    ('advanced', 20000, TRUE, 'advanced', TRUE, TRUE, TRUE, TRUE, TRUE)
ON CONFLICT (name) DO UPDATE SET
    max_links_per_day = EXCLUDED.max_links_per_day,
    custom_domain_enabled = EXCLUDED.custom_domain_enabled,
    analytics_level = EXCLUDED.analytics_level,
    api_access = EXCLUDED.api_access,
    bulk_shortening = EXCLUDED.bulk_shortening,
    priority_support = EXCLUDED.priority_support,
    custom_alias_enabled = EXCLUDED.custom_alias_enabled,
    qr_code_enabled = EXCLUDED.qr_code_enabled,
    updated_at = NOW();

INSERT INTO user_subscriptions (user_id, plan_id, status)
SELECT u.id, p.id, 'active'
FROM users u
JOIN plans p ON p.name = 'free'
WHERE NOT EXISTS (
    SELECT 1 FROM user_subscriptions us WHERE us.user_id = u.id
);

CREATE OR REPLACE FUNCTION enforce_link_insert_quota()
RETURNS TRIGGER AS $$
DECLARE
    allowed_limit INT;
    current_count INT;
    creator_fp TEXT;
    has_creator_fingerprint BOOLEAN;
BEGIN
    IF NEW.deleted_at IS NOT NULL THEN
        RETURN NEW;
    END IF;

    IF NEW.user_id IS NULL THEN
        SELECT EXISTS (
            SELECT 1
            FROM information_schema.columns
            WHERE table_schema = current_schema()
              AND table_name = 'links'
              AND column_name = 'creator_fingerprint'
        ) INTO has_creator_fingerprint;

        IF NOT has_creator_fingerprint THEN
            RAISE EXCEPTION 'creator_fingerprint column is required before enabling anonymous quotas' USING ERRCODE = '42883';
        END IF;

        creator_fp := NULLIF(btrim(COALESCE(to_jsonb(NEW)->>'creator_fingerprint', '')), '');
        IF creator_fp IS NULL THEN
            RAISE EXCEPTION 'anonymous link creation requires creator fingerprint' USING ERRCODE = '22023';
        END IF;
        allowed_limit := 10;
        EXECUTE '
            SELECT COUNT(*)
            FROM links
            WHERE user_id IS NULL
              AND creator_fingerprint = $1
              AND deleted_at IS NULL
              AND created_at >= NOW() - INTERVAL ''24 hours'''
        INTO current_count
        USING creator_fp;
    ELSE
        SELECT COALESCE(p.max_links_per_day, 50)
        INTO allowed_limit
        FROM user_subscriptions us
        JOIN plans p ON p.id = us.plan_id
        WHERE us.user_id = NEW.user_id
          AND us.status = 'active'
          AND (us.current_period_end IS NULL OR us.current_period_end > NOW())
        ORDER BY us.current_period_end DESC NULLS LAST, us.created_at DESC
        LIMIT 1;

        allowed_limit := COALESCE(allowed_limit, 50);

        SELECT COUNT(*) INTO current_count
        FROM links
        WHERE user_id = NEW.user_id
          AND deleted_at IS NULL
          AND created_at >= NOW() - INTERVAL '24 hours';
    END IF;

    IF current_count >= allowed_limit THEN
        RAISE EXCEPTION 'daily link quota exceeded' USING ERRCODE = 'P0001';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_enforce_link_insert_quota ON links;

CREATE TRIGGER trg_enforce_link_insert_quota
BEFORE INSERT ON links
FOR EACH ROW
EXECUTE FUNCTION enforce_link_insert_quota();
