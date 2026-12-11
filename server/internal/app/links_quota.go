package app

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"
)

func isDailyQuotaExceededError(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "P0001"
}

// linkQuotaStatus describes how much of a link-creation allowance is left.
//
// ResetAt is the moment the oldest creation in the window ages out, i.e. when one
// slot frees up. The window is rolling, so this is the only accurate answer to
// "when can I shorten again?", and it lets the UI give a time rather than "try
// again in some hours".
type linkQuotaStatus struct {
	Limit    int // -1 = unlimited
	Used     int
	Window   string     // "hour" | "day"
	ResetAt  *time.Time // nil when nothing is queued to expire
	Exceeded bool
}

// Remaining never goes negative, so the UI can print "2 left" safely.
func (q linkQuotaStatus) Remaining() int {
	if q.Limit < 0 {
		return -1
	}
	if q.Used >= q.Limit {
		return 0
	}
	return q.Limit - q.Used
}

// countLinksSince returns how many live links a subject created inside a rolling
// window, plus when the oldest of them leaves it.
func countLinksSince(ctx context.Context, userID, fingerprint string, window time.Duration) (int, *time.Time, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var used int
	var oldest *time.Time
	var err error

	if userID != "" {
		err = db.Pool.QueryRow(dbCtx,
			`SELECT COUNT(*), MIN(created_at) FROM links
			 WHERE user_id = $1 AND deleted_at IS NULL
			   AND created_at >= NOW() - $2::interval`,
			userID, window.String()).Scan(&used, &oldest)
	} else {
		err = db.Pool.QueryRow(dbCtx,
			`SELECT COUNT(*), MIN(created_at) FROM links
			 WHERE user_id IS NULL AND creator_fingerprint = $1 AND deleted_at IS NULL
			   AND created_at >= NOW() - $2::interval`,
			fingerprint, window.String()).Scan(&used, &oldest)
	}
	if err != nil {
		return 0, nil, err
	}
	var resetAt *time.Time
	if oldest != nil {
		t := oldest.Add(window)
		resetAt = &t
	}
	return used, resetAt, nil
}

// linkQuotaFor reports the binding link-creation allowance for a caller.
//
// Anonymous callers get the small signup-nudging daily allowance. Authenticated
// callers get their plan's burst ceilings (hourly first, then daily), which
// exist to stop scripted abuse, not to cap product usage. AUTH_DAILY_LINK_QUOTA
// defaults to 0, so without them one account could mint links without bound.
func linkQuotaFor(ctx context.Context, userID, creatorFingerprint string) (linkQuotaStatus, error) {
	if userID == "" {
		limit := 10
		if cfg.AnonymousDailyQuota > 0 {
			limit = cfg.AnonymousDailyQuota
		}
		status := linkQuotaStatus{Limit: limit, Window: "day"}
		if creatorFingerprint == "" {
			// No fingerprint cookie yet: nothing has been created by this browser.
			return status, nil
		}
		used, resetAt, err := countLinksSince(ctx, "", creatorFingerprint, 24*time.Hour)
		if err != nil {
			return status, err
		}
		status.Used, status.ResetAt = used, resetAt
		status.Exceeded = used >= limit
		return status, nil
	}

	// An explicit operator override still wins, for incident response.
	if cfg.AuthenticatedDailyQuota > 0 {
		used, resetAt, err := countLinksSince(ctx, userID, "", 24*time.Hour)
		status := linkQuotaStatus{Limit: cfg.AuthenticatedDailyQuota, Used: used, Window: "day", ResetAt: resetAt}
		status.Exceeded = used >= status.Limit
		return status, err
	}

	plan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		// Fail open on plan lookup: a billing hiccup must not block link creation.
		logger.Warn("link quota: plan lookup failed, allowing", zap.Error(err))
		return linkQuotaStatus{Limit: -1, Window: "day"}, nil
	}

	// Hourly is checked first because it is the tighter, faster-moving ceiling.
	if plan.MaxLinksPerHour > 0 {
		used, resetAt, err := countLinksSince(ctx, userID, "", time.Hour)
		if err != nil {
			return linkQuotaStatus{Limit: plan.MaxLinksPerHour, Window: "hour"}, err
		}
		if used >= plan.MaxLinksPerHour {
			return linkQuotaStatus{
				Limit: plan.MaxLinksPerHour, Used: used, Window: "hour",
				ResetAt: resetAt, Exceeded: true,
			}, nil
		}
	}
	if plan.MaxLinksPerDay > 0 {
		used, resetAt, err := countLinksSince(ctx, userID, "", 24*time.Hour)
		if err != nil {
			return linkQuotaStatus{Limit: plan.MaxLinksPerDay, Window: "day"}, err
		}
		return linkQuotaStatus{
			Limit: plan.MaxLinksPerDay, Used: used, Window: "day",
			ResetAt: resetAt, Exceeded: used >= plan.MaxLinksPerDay,
		}, nil
	}
	return linkQuotaStatus{Limit: -1, Window: "day"}, nil
}

func linkQuotaExceededMessage(userID string) string {
	if userID == "" {
		return "Your daily limit has been reached. Sign up for more usage."
	}
	return "Today's limit has been reached."
}

// linkQuotaHandler implements GET /api/shorten/quota.
//
// Lets the public shortener show "3 of 10 used" before someone hits the wall,
// which is both kinder and the highest-intent upsell moment in the product: a
// visitor on their eighth anonymous link is already getting value from it.
//
// Side-effect free except for issuing the anonymous fingerprint
// cookie, which must be the same cookie the quota is counted against or the
// number shown would not be the number enforced.
func linkQuotaHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !requireDB(w) {
		return
	}
	// Never cached: a stale counter would show the wrong number of links left.
	w.Header().Set("Cache-Control", "no-store")

	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)

	fingerprint := ""
	if userID == "" {
		fingerprint = getAnonymousFingerprint(w, r)
	}

	q, err := linkQuotaFor(ctx, userID, fingerprint)
	if err != nil {
		logger.Warn("link quota lookup failed", zap.Error(err))
		// Fail open: a counter that cannot be read must not imply "blocked".
		jsonResponse(w, map[string]any{"limit": -1, "used": 0, "remaining": -1, "unlimited": true}, 200)
		return
	}

	payload := map[string]any{
		"limit":     q.Limit,
		"used":      q.Used,
		"remaining": q.Remaining(),
		"window":    q.Window,
		"unlimited": q.Limit < 0,
		"exceeded":  q.Exceeded,
		"anonymous": userID == "",
	}
	if q.ResetAt != nil {
		payload["resetAt"] = q.ResetAt.UTC().Format(time.RFC3339)
	}
	jsonResponse(w, payload, 200)
}

// writeLinkQuotaExceeded returns 429 WITH the numbers, so the client can render
// "10 of 10 used, resets in 4h 20m" instead of a vague apology.
func writeLinkQuotaExceeded(w http.ResponseWriter, userID string, q linkQuotaStatus) {
	payload := map[string]any{
		"error":     linkQuotaExceededMessage(userID),
		"code":      "link_quota_exceeded",
		"limit":     q.Limit,
		"used":      q.Used,
		"remaining": q.Remaining(),
		"window":    q.Window,
		"anonymous": userID == "",
	}
	if q.ResetAt != nil {
		payload["resetAt"] = q.ResetAt.UTC().Format(time.RFC3339)
		if secs := int(time.Until(*q.ResetAt).Seconds()); secs > 0 {
			payload["retryAfterSeconds"] = secs
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	jsonResponse(w, payload, http.StatusTooManyRequests)
}
