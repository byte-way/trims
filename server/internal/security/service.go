package security

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"

	"github.com/jackc/pgx/v5"
)

// Thresholds

const (
	// subjectHourlyRejectThreshold: reject + ban after this many link-creates
	// from the same subject (IP hash) within 1 hour.
	subjectHourlyRejectThreshold = 20

	// subjectHourlyCaptchaThreshold: require CAPTCHA after this many.
	subjectHourlyCaptchaThreshold = 5

	// domainDailyRejectThreshold: reject after this many creates targeting
	// the same domain from the same fingerprint within 24 hours.
	domainDailyRejectThreshold = 10

	// domainDailyCaptchaThreshold: require CAPTCHA after this many.
	domainDailyCaptchaThreshold = 3

	// passwordLockThreshold is how many failed attempts from one device are allowed
	// before a link password is locked at all. Locking on the first failure would
	// turn one mistyped character into a minute in which even the correct password is
	// refused with 423.
	//
	// The CAPTCHA threshold derives from this constant too, so the two cannot drift
	// apart. Attempts below it are counted, just not punished; the threshold attempt
	// starts the exponential backoff. A brute-forcer gains two guesses, while the
	// backoff still reaches ~17 hours, so the deterrent is intact.
	passwordLockThreshold = 3

	// maxPasswordBackoffShift caps the exponential backoff at 2^10 = 1024 min (~17
	// hours), long enough to deter determined attackers.
	maxPasswordBackoffShift = 10
)

type AbuseAssessment struct {
	CaptchaRequired bool
	Reject          bool
	Reason          string
	BanDuration     time.Duration
}

type PasswordAttemptState struct {
	AttemptCount    int
	CaptchaRequired bool
	LockedUntil     *time.Time
}

// Ban management

func GetActiveBan(ctx context.Context, subjectHash string) (string, time.Time, bool, error) {
	if strings.TrimSpace(subjectHash) == "" {
		return "", time.Time{}, false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var reason string
	var expiresAt time.Time
	err := db.Pool.QueryRow(dbCtx, `
		SELECT reason, expires_at
		FROM ip_bans
		WHERE subject_hash = $1 AND expires_at > NOW()
		ORDER BY expires_at DESC
		LIMIT 1`, subjectHash).Scan(&reason, &expiresAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", time.Time{}, false, nil
		}
		return "", time.Time{}, false, err
	}
	return reason, expiresAt, true, nil
}

// BanSubject inserts or extends a ban for subjectHash. ON CONFLICT DO UPDATE
// keeps concurrent calls from multiple instances from creating duplicate rows.
// The ban is extended to the longer of the existing expiry and the new one, so
// bans never shrink on re-ban.
func BanSubject(ctx context.Context, subjectHash, reason string, duration time.Duration) error {
	if strings.TrimSpace(subjectHash) == "" || duration <= 0 {
		return nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	_, err := db.Pool.Exec(dbCtx, `
		INSERT INTO ip_bans (subject_hash, reason, expires_at)
		VALUES ($1, $2, NOW() + $3::interval)
		ON CONFLICT (subject_hash)
		DO UPDATE SET
			reason     = EXCLUDED.reason,
			expires_at = GREATEST(ip_bans.expires_at, EXCLUDED.expires_at)`,
		subjectHash, reason, fmt.Sprintf("%f seconds", duration.Seconds()))
	return err
}

func RecordLinkCreate(ctx context.Context, subjectHash, fingerprintHash, targetHost string) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	_, err := db.Pool.Exec(dbCtx, `
		INSERT INTO abuse_events (subject_hash, fingerprint_hash, event_type, target_value)
		VALUES ($1, $2, 'link_create', $3),
		       ($1, $2, 'target_domain', $3)`,
		subjectHash, fingerprintHash, targetHost)
	return err
}

// Abuse assessment.
//
// Counters live in Redis (INCR with TTL-based expiry), which is O(1) and keeps
// the abuse check from becoming a DB bottleneck on every anonymous
// link-creation request. The DB is only touched for the ban insert, which is
// rare. Redis counters are shared across all instances, so the rate limits are
// global, not per instance.
//
// If Redis is unavailable (circuit open or nil), it falls back to a single
// consolidated DB query. That keeps the check correct during Redis outages at
// the cost of DB load, which is acceptable because those outages are rare and
// brief.

func AssessAnonymousLinkCreation(ctx context.Context, subjectHash, fingerprintHash, targetHost string) (AbuseAssessment, error) {
	if strings.TrimSpace(subjectHash) == "" {
		// Empty subject hash means we can't identify the requester.
		// Reject to prevent bypass via missing/empty IP.
		return AbuseAssessment{Reject: true, Reason: "unidentifiable subject"}, nil
	}

	if cache.IsAvailable() {
		return assessViaRedis(ctx, subjectHash, fingerprintHash, targetHost)
	}
	return assessViaDB(ctx, subjectHash, fingerprintHash, targetHost)
}

// assessViaRedis uses Redis INCR counters for O(1) abuse assessment.
// Keys expire automatically so no cleanup is needed.
func assessViaRedis(ctx context.Context, subjectHash, fingerprintHash, targetHost string) (AbuseAssessment, error) {
	subjectKey := fmt.Sprintf("trims:abuse:subject:%s:1h", subjectHash)
	domainKey := fmt.Sprintf("trims:abuse:domain:%s:%s:24h", fingerprintHash, targetHost)

	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	subjectCount, err := incrWithExpiry(rCtx, subjectKey, time.Hour)
	if err != nil {
		// Redis error: fall back to DB assessment.
		return assessViaDB(ctx, subjectHash, fingerprintHash, targetHost)
	}
	domainCount, err := incrWithExpiry(rCtx, domainKey, 24*time.Hour)
	if err != nil {
		return assessViaDB(ctx, subjectHash, fingerprintHash, targetHost)
	}

	return buildAssessment(int(subjectCount), int(domainCount)), nil
}

// incrWithExpiry atomically increments a Redis counter and sets its TTL on
// first creation. Uses a Lua script to make the INCR + EXPIRE atomic.
var incrWithExpiryScript = `
local v = redis.call("INCR", KEYS[1])
if v == 1 then
  redis.call("PEXPIRE", KEYS[1], ARGV[1])
end
return v`

func incrWithExpiry(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	result, err := cache.Client.Eval(ctx, incrWithExpiryScript, []string{key}, int(ttl/time.Millisecond)).Int64()
	return result, err
}

// assessViaDB is the fallback path used when Redis is unavailable.
// Uses a single consolidated query with conditional aggregation.
func assessViaDB(ctx context.Context, subjectHash, fingerprintHash, targetHost string) (AbuseAssessment, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var recentSubjectCount, repeatedDomainCount int
	err := db.Pool.QueryRow(dbCtx, `
		SELECT
			COUNT(*) FILTER (
				WHERE subject_hash = $1
				  AND event_type = 'link_create'
				  AND created_at >= NOW() - INTERVAL '1 hour'
			),
			COUNT(*) FILTER (
				WHERE fingerprint_hash = $2
				  AND event_type = 'target_domain'
				  AND target_value = $3
				  AND created_at >= NOW() - INTERVAL '24 hours'
			)
		FROM abuse_events
		WHERE (
			(subject_hash = $1 AND event_type = 'link_create' AND created_at >= NOW() - INTERVAL '1 hour')
			OR
			(fingerprint_hash = $2 AND event_type = 'target_domain' AND target_value = $3 AND created_at >= NOW() - INTERVAL '24 hours')
		)`,
		subjectHash, fingerprintHash, targetHost,
	).Scan(&recentSubjectCount, &repeatedDomainCount)
	if err != nil {
		// DB also failed: fail open to avoid blocking all link creation.
		// Log this at the call site; here we return a permissive assessment.
		return AbuseAssessment{}, err
	}
	return buildAssessment(recentSubjectCount, repeatedDomainCount), nil
}

func buildAssessment(subjectCount, domainCount int) AbuseAssessment {
	if subjectCount >= subjectHourlyRejectThreshold || domainCount >= domainDailyRejectThreshold {
		return AbuseAssessment{
			Reject:      true,
			Reason:      "suspicious activity detected",
			BanDuration: time.Hour,
		}
	}
	if subjectCount >= subjectHourlyCaptchaThreshold || domainCount >= domainDailyCaptchaThreshold {
		return AbuseAssessment{CaptchaRequired: true}
	}
	return AbuseAssessment{}
}

// Password attempt tracking

func GetPasswordAttemptState(ctx context.Context, shortCode, subjectHash string) (PasswordAttemptState, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	state := PasswordAttemptState{}
	var lockedUntil *time.Time
	err := db.Pool.QueryRow(dbCtx, `
		SELECT attempt_count, captcha_required, locked_until
		FROM link_password_attempts
		WHERE short_code = $1 AND subject_hash = $2`, shortCode, subjectHash).Scan(
		&state.AttemptCount, &state.CaptchaRequired, &lockedUntil)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return PasswordAttemptState{}, nil
		}
		return PasswordAttemptState{}, err
	}
	state.LockedUntil = lockedUntil
	return state, nil
}

// passwordAttemptUpsertSQL records one failed password attempt from one device and
// computes the next lockout deadline. The increment happens in SQL (attempt_count + 1
// under ON CONFLICT DO UPDATE), so two concurrent wrong guesses cannot both read the
// same count and lose one.
//
// It is a constant so its shape can be asserted without a database, like
// linkPasswordFailureSQL.
//
// Every placeholder is explicitly cast. Postgres infers parameter types from context,
// and a parameter appearing only inside a CASE or a comparison can be ambiguous,
// which fails every execution with "could not determine data type of parameter"
// (SQLSTATE 42P18).
//
// Parameters: $1 short_code, $2 subject hash, $3 max backoff shift, $4 attempts
// allowed before any lock.
const passwordAttemptUpsertSQL = `
INSERT INTO link_password_attempts
	(short_code, subject_hash, attempt_count, captcha_required, locked_until, last_attempt_at, updated_at)
VALUES (
	$1::text, $2::text, 1,
	(1 >= $4::int),
	CASE WHEN 1 >= $4::int THEN NOW() + INTERVAL '1 minute' ELSE NULL END,
	NOW(), NOW()
)
ON CONFLICT (short_code, subject_hash) DO UPDATE
SET attempt_count    = link_password_attempts.attempt_count + 1,
    captcha_required = (link_password_attempts.attempt_count + 1) >= $4::int,
    -- No lock below the threshold: a typo should cost the visitor nothing. From the
    -- threshold attempt onward, 2^(attempts - threshold) minutes, capped at
    -- 2^10 = 1024. The CASE guard also keeps the exponent non-negative, because a
    -- non-matching branch is never evaluated.
    locked_until     = CASE
        WHEN (link_password_attempts.attempt_count + 1) >= $4::int
        THEN NOW() + (
            LEAST(
                POWER(2, LEAST(link_password_attempts.attempt_count + 1 - $4::int, $3::int))::int,
                1024
            ) || ' minutes'
        )::interval
        ELSE NULL
    END,
    last_attempt_at  = NOW(),
    updated_at       = NOW()
RETURNING attempt_count, captcha_required, locked_until`

func RecordPasswordFailure(ctx context.Context, shortCode, subjectHash string) (PasswordAttemptState, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// Compute the new state entirely in SQL to avoid the read-increment-write
	// race. The RETURNING clause gives us the committed values.
	var nextAttempts int
	var captchaRequired bool
	// A pointer, because locked_until is NULL for attempts below the threshold:
	// scanning NULL into a bare time.Time fails, and callers check LockedUntil for
	// nil.
	var lockedUntil *time.Time

	err := db.Pool.QueryRow(dbCtx, passwordAttemptUpsertSQL,
		shortCode, subjectHash, maxPasswordBackoffShift, passwordLockThreshold,
	).Scan(&nextAttempts, &captchaRequired, &lockedUntil)
	if err != nil {
		return PasswordAttemptState{}, err
	}

	state := PasswordAttemptState{
		AttemptCount:    nextAttempts,
		CaptchaRequired: captchaRequired,
		LockedUntil:     lockedUntil,
	}
	return state, nil
}

func ClearPasswordAttempts(ctx context.Context, shortCode, subjectHash string) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	_, err := db.Pool.Exec(dbCtx,
		`DELETE FROM link_password_attempts WHERE short_code = $1 AND subject_hash = $2`,
		shortCode, subjectHash)
	return err
}
