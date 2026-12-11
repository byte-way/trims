package security

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/urlintel"

	"go.uber.org/zap"
)

// Malicious-destination checks.
//
// Backed by blocklists held on this host (internal/urlintel), not by an API.
//
// Why not the Google Safe Browsing API:
//
//  1. Safe Browsing v4 is licensed for non-commercial use only. Google's docs
//     say commercial use ("for sale or revenue-generating purposes") requires
//     the paid Web Risk API instead, and TRIMS sells subscriptions.
//
//  2. Even licensed, a metered per-URL API call is the wrong shape for a product
//     whose core operation is resolving URLs, and it would put a network round
//     trip on the redirect path.
//
// The local check costs a hash lookup, so the per-click re-check is a real check
// rather than one that only works when a cache entry happens to be warm.
//
// For Google's coverage of brand-new threats, the route is the paid Web Risk API
// (uris.search), added as a second layer behind this one, so a metered call only
// happens for URLs the local lists do not already resolve.

// SafeBrowsingResult represents the outcome of a URL check.
//
// The name and shape are unchanged so existing call sites and the
// links.malicious_reason column keep working.
type SafeBrowsingResult struct {
	IsMalicious bool     `json:"is_malicious"`
	ThreatTypes []string `json:"threat_types,omitempty"`
	CheckedAt   string   `json:"checked_at"`
}

// InitSafeBrowsing loads the local blocklists and starts the in-process refresher.
//
// The apiKey parameter is kept for call-site compatibility and ignored. A warning
// is logged when one is passed, because an operator who sets that variable expects
// protection and should be told where it comes from.
func InitSafeBrowsing(apiKey string) {
	if strings.TrimSpace(apiKey) != "" {
		zap.L().Warn("GOOGLE_SAFE_BROWSING_API_KEY is set but ignored: the free " +
			"Safe Browsing API is licensed for non-commercial use only. URL " +
			"screening now uses local blocklists (see internal/urlintel).")
	}

	c := urlintel.Default()
	if c.Enabled() {
		zap.L().Info("url screening: local blocklists active", zap.Any("stats", c.Stats()))
	} else {
		zap.L().Warn("url screening: NO blocklists loaded; malicious destinations " +
			"will not be detected. Set URLINTEL_MALWARE_DOMAINS_FILE and/or " +
			"URLINTEL_PHISHING_DOMAINS_FILE (see scripts/refresh-urlintel.sh)")
	}
	// The download timer replaces the files on disk; this picks up the new contents.
	c.StartRefresher(urlListReloadInterval)
}

const urlListReloadInterval = 30 * time.Minute

// CheckURLSafety reports whether a URL is on a local malicious-destination list.
//
// The error return is kept for call-site compatibility and is always nil: there
// is no remote call that can fail, so there is no fail-open path.
func CheckURLSafety(ctx context.Context, rawURL string) (SafeBrowsingResult, error) {
	return checkLocal(rawURL), nil
}

// CheckURLSafetyCachedOnly is the redirect hot-path variant. It is the same check
// as CheckURLSafety; the separate name documents a guarantee at the call site: the
// redirect never blocks on a network call.
func CheckURLSafetyCachedOnly(ctx context.Context, rawURL string) SafeBrowsingResult {
	return checkLocal(rawURL)
}

func checkLocal(rawURL string) SafeBrowsingResult {
	res := SafeBrowsingResult{CheckedAt: time.Now().UTC().Format(time.RFC3339)}
	v := urlintel.Default().Check(rawURL)
	if !v.Blocked {
		return res
	}
	res.IsMalicious = true
	res.ThreatTypes = v.Categories
	zap.L().Warn("malicious destination matched a local blocklist",
		zap.String("url", rawURL), zap.String("matched_host", v.MatchedHost),
		zap.Strings("categories", v.Categories))
	return res
}

// flagLinkMaliciousSQL marks a link as malicious only when that changes something.
// FlagLinkMalicious runs on every click of a flagged link, synchronously on the
// redirect path, so a repeat flag with the same reason matches no row and writes
// no alert. Otherwise anonymous traffic to one flagged link would cost three
// writes per click and grow security_alerts without bound.
const flagLinkMaliciousSQL = `
UPDATE links SET
	is_malicious = TRUE,
	malicious_reason = $2,
	malicious_checked_at = NOW(),
	updated_at = NOW()
WHERE short_code = $1 AND deleted_at IS NULL
  AND (is_malicious IS DISTINCT FROM TRUE OR malicious_reason IS DISTINCT FROM $2)`

// FlagLinkMalicious marks a link as malicious in the database and creates a security
// alert, once per change of verdict.
func FlagLinkMalicious(ctx context.Context, shortCode, reason string) error {
	if db.Pool == nil {
		return nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tag, err := db.Pool.Exec(dbCtx, flagLinkMaliciousSQL, shortCode, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return nil // already flagged for this reason (or no such live link)
	}

	// Get the link owner for the alert
	var userID *string
	_ = db.Pool.QueryRow(dbCtx, `SELECT user_id::text FROM links WHERE short_code = $1`, shortCode).Scan(&userID)

	_ = CreateSecurityAlert(ctx, userID, "malicious_link", "critical",
		"Malicious link detected",
		fmt.Sprintf("Link /%s has been flagged: %s", shortCode, reason),
		map[string]any{"short_code": shortCode, "reason": reason})

	return nil
}

// CreateSecurityAlert creates an admin notification for security events.
func CreateSecurityAlert(ctx context.Context, userID *string, alertType, severity, title, message string, metadata map[string]any) error {
	if db.Pool == nil {
		return nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	metaJSON, _ := json.Marshal(metadata)

	_, err := db.Pool.Exec(dbCtx, `
		INSERT INTO security_alerts (user_id, alert_type, severity, title, message, metadata)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		userID, alertType, severity, title, message, string(metaJSON))
	return err
}

// GetSecurityAlerts returns recent security alerts for a user.
func GetSecurityAlerts(ctx context.Context, userID string, limit int) ([]map[string]any, error) {
	if db.Pool == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	rows, err := db.Pool.Query(dbCtx, `
		SELECT id, alert_type, severity, title, message, metadata, is_read, created_at
		FROM security_alerts
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var alerts []map[string]any
	for rows.Next() {
		var id, alertType, severity, title string
		var message *string
		var metadata *string
		var isRead bool
		var createdAt time.Time
		if err := rows.Scan(&id, &alertType, &severity, &title, &message, &metadata, &isRead, &createdAt); err != nil {
			continue
		}
		alert := map[string]any{
			"id":        id,
			"type":      alertType,
			"severity":  severity,
			"title":     title,
			"is_read":   isRead,
			"createdAt": createdAt.UTC().Format(time.RFC3339),
		}
		if message != nil {
			alert["message"] = *message
		}
		if metadata != nil {
			var meta map[string]any
			if json.Unmarshal([]byte(*metadata), &meta) == nil {
				alert["metadata"] = meta
			}
		}
		alerts = append(alerts, alert)
	}
	return alerts, nil
}
