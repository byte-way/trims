package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/saas"
)

// linkCreationPaused answers 503 when the operator has paused link creation. Create,
// duplicate and the CSV import check it. Reports whether it answered.
func linkCreationPaused(ctx context.Context, w http.ResponseWriter) bool {
	s := platformflags.Get(ctx, platformflags.KeyLinkCreationPaused)
	if !s.Enabled {
		return false
	}
	msg := strings.TrimSpace(s.Reason)
	if msg == "" {
		msg = "Link creation is temporarily paused. Existing links are unaffected."
	}
	w.Header().Set("Retry-After", "600")
	errorResponse(w, msg, http.StatusServiceUnavailable)
	return true
}

// duplicatePlanGateSQL reads which plan-gated settings a link carries, in the order
// enforceDuplicatePlanGates scans them.
const duplicatePlanGateSQL = `
SELECT COALESCE(password_hash, '') <> '',
       expires_at IS NOT NULL OR COALESCE(expired_url, '') <> '',
       COALESCE(android_redirect, '') <> '' OR COALESCE(ios_redirect, '') <> '' OR
       COALESCE(macos_redirect, '') <> '' OR COALESCE(windows_redirect, '') <> '' OR
       COALESCE(linux_redirect, '') <> '',
       COALESCE(proxy, false) OR COALESCE(rewrite, false),
       COALESCE(image, '') <> '' OR COALESCE(video, '') <> '',
       COALESCE(track_conversion, false),
       EXISTS (SELECT 1 FROM link_geo_rules g WHERE g.link_id = links.id),
       COALESCE(ab_enabled, false) OR COALESCE(rotation_enabled, false),
       NOT COALESCE(malware_scan_enabled, true)
  FROM links WHERE id::text = $1 AND deleted_at IS NULL`

// enforceDuplicatePlanGates refuses a copy that would give the caller a plan-gated
// setting their own plan does not include. Writes the response and returns false
// when it refuses.
//
// insertDuplicateLink copies every behaviour column of the source. Create and PATCH
// gate each of those settings on the caller's plan, but duplicate only checked quota,
// so a free account could copy a paid teammate's link (or one it made before
// downgrading) and get password protection, expiry, device or geo routing, A/B or
// rotation, cloaking, previews, conversion tracking, or a switched-off malware scan,
// without paying. PATCH does not re-gate a setting it leaves unchanged, so the copy's
// destination could then be pointed anywhere: unscanned, if the scan was off.
func enforceDuplicatePlanGates(ctx context.Context, w http.ResponseWriter, srcID, userID string) bool {
	var needs premiumNeeds
	var split, scanOff bool
	dbCtx, cancel := db.WithTimeout(ctx)
	err := db.Pool.QueryRow(dbCtx, duplicatePlanGateSQL, srcID).Scan(
		&needs.Password, &needs.Expiration, &needs.Device, &needs.Cloaking, &needs.Preview,
		&needs.Conversion, &needs.Geo, &split, &scanOff)
	cancel()
	if err != nil {
		logger.Error("duplicate link: load plan-gated settings", zap.Error(err))
		errorResponse(w, "Failed to duplicate link", 500)
		return false
	}
	if !needs.any() && !split && !scanOff {
		return true
	}
	plan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		logger.Error("duplicate link: resolve user plan", zap.Error(err))
		errorResponse(w, "Failed to validate subscription plan", 500)
		return false
	}
	if !writePremiumUpgrade(w, plan, needs) {
		return false
	}
	if split && !saas.HasFeature(plan, saas.FeatureABTesting) {
		saas.WriteUpgradeRequired(w, saas.FeatureABTesting, saas.UpgradeMessage(saas.FeatureABTesting, "A/B testing and link rotation"))
		return false
	}
	if scanOff {
		if _, ok := enforceMalwareScanOptOut(ctx, w, userID); !ok {
			return false
		}
	}
	return true
}

// enforceLinkCreationLimits applies the same two ceilings as createLinkHandler
// for an authenticated user: the rolling link quota and the plan's lifetime
// link cap. Writes the response and returns false when a limit is hit.
func enforceLinkCreationLimits(ctx context.Context, w http.ResponseWriter, userID string) bool {
	quota, err := linkQuotaFor(ctx, userID, "")
	if err != nil {
		logger.Error("check link quota", zap.Error(err))
		errorResponse(w, "Failed to validate link quota", 500)
		return false
	}
	if quota.Exceeded {
		writeLinkQuotaExceeded(w, userID, quota)
		return false
	}
	capPlan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		logger.Error("resolve user plan for link cap", zap.Error(err))
		errorResponse(w, "Failed to validate subscription plan", 500)
		return false
	}
	if capPlan.MaxLinksTotal > 0 {
		var total int
		cntCtx, cancel := db.WithTimeout(ctx)
		err := db.Pool.QueryRow(cntCtx, `SELECT COUNT(*) FROM links WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&total)
		cancel()
		if err != nil {
			logger.Error("count user links for cap", zap.Error(err))
			errorResponse(w, "Failed to validate link quota", 500)
			return false
		}
		if total >= capPlan.MaxLinksTotal {
			saas.WriteUpgradeRequired(w, "unlimited_links",
				fmt.Sprintf("You've reached the %d-link limit on the free plan. Upgrade for unlimited links.", capPlan.MaxLinksTotal))
			return false
		}
	}
	return true
}

// duplicateAliasCandidate returns the n-th copy alias for base:
// n=1 -> "<base>-copy", n>=2 -> "<base>-copy-<n>". The base is trimmed so the
// result stays within the 50-character alias limit.
func duplicateAliasCandidate(base string, n int) string {
	suffix := "-copy"
	if n >= 2 {
		suffix = fmt.Sprintf("-copy-%d", n)
	}
	const maxLen = 50
	if len(base)+len(suffix) > maxLen {
		base = strings.TrimRight(base[:maxLen-len(suffix)], "-_")
	}
	return base + suffix
}

// duplicateLink performs POST /api/links/{id}/duplicate after authorization.
// The copy keeps everything that defines how the link behaves (password hash,
// expiry, expired URL, geo rules, device URLs, A/B variants, rotation, safety
// flags, tags, folder, UTMs, previews) under alias "<alias>-copy[-n]" in the
// same domain namespace, and counts against the same quota/cap as create.
func duplicateLink(w http.ResponseWriter, r *http.Request, linkID, userID string) {
	ctx := r.Context()
	if linkCreationPaused(ctx, w) {
		return
	}
	if !enforceLinkCreationLimits(ctx, w, userID) {
		return
	}

	var srcID, srcAlias, srcCode string
	var title, wsID, domainID *string
	dbCtx, cancel := db.WithTimeout(ctx)
	err := db.Pool.QueryRow(dbCtx, `
		SELECT id::text, COALESCE(alias, short_code), short_code, title, workspace_id::text, domain_id::text
		  FROM links WHERE id::text = $1 AND deleted_at IS NULL`, linkID).
		Scan(&srcID, &srcAlias, &srcCode, &title, &wsID, &domainID)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Link not found", 404)
		return
	}
	if err != nil {
		logger.Error("duplicate link: load source", zap.Error(err))
		errorResponse(w, "Failed to fetch link", 500)
		return
	}
	if !enforceDuplicatePlanGates(ctx, w, srcID, userID) {
		return
	}
	newTitle := "Copy of " + srcAlias
	if title != nil && strings.TrimSpace(*title) != "" {
		newTitle = "Copy of " + strings.TrimSpace(*title)
	}
	if len(newTitle) > 200 {
		newTitle = newTitle[:200]
	}
	var domainArg any
	if domainID != nil && *domainID != "" {
		domainArg = *domainID
	}
	wsArg := ""
	if wsID != nil {
		wsArg = *wsID
	}

	var newID, newCode, newAlias string
	for n := 1; n <= 100 && newID == ""; n++ {
		candidate := duplicateAliasCandidate(srcAlias, n)
		var taken bool
		chkCtx, chkCancel := db.WithTimeout(ctx)
		err := db.Pool.QueryRow(chkCtx,
			`SELECT EXISTS(SELECT 1 FROM links WHERE alias = $1 AND domain_id IS NOT DISTINCT FROM $2::uuid AND deleted_at IS NULL)`,
			candidate, domainArg).Scan(&taken)
		chkCancel()
		if err != nil {
			logger.Error("duplicate link: check alias", zap.Error(err))
			errorResponse(w, "Failed to duplicate link", 500)
			return
		}
		if !taken && domainArg == nil {
			// A platform alias still reserved for someone else's deleted link
			// counts as taken.
			if taken, err = links.PlatformAliasInCooldown(ctx, candidate, userID, wsArg); err != nil {
				logger.Error("duplicate link: check alias cool-down", zap.Error(err))
				errorResponse(w, "Failed to duplicate link", 500)
				return
			}
		}
		if taken {
			continue
		}
		code, err := generateShortCode()
		if err != nil {
			errorResponse(w, "Failed to generate short code", 500)
			return
		}
		id, err := insertDuplicateLink(ctx, srcID, userID, code, candidate, newTitle)
		if err != nil {
			if isUniqueViolation(err) {
				continue // alias or short_code raced; try the next candidate
			}
			logger.Error("duplicate link: insert", zap.Error(err))
			errorResponse(w, "Failed to duplicate link", 500)
			return
		}
		newID, newCode, newAlias = id, code, candidate
	}
	if newID == "" {
		errorResponse(w, "Could not find a free alias for the copy", 409)
		return
	}

	if wsID != nil && *wsID != "" {
		auditlog.Record(ctx, auditlog.RecordParams{
			WorkspaceID:  *wsID,
			UserID:       userID,
			Action:       "link.created",
			ResourceType: "link",
			ResourceID:   newID,
			Description:  fmt.Sprintf("Duplicated /%s as /%s", srcAlias, newAlias),
			IPAddress:    getClientIP(r),
			UserAgent:    r.UserAgent(),
		})
		recordActivity(ctx, *wsID, userID, "link.created", fmt.Sprintf("Created /%s", newAlias), "")
	}
	dispatchLinkEvent(ctx, "link.created", newID)

	did := ""
	if domainID != nil {
		did = *domainID
	}
	jsonResponse(w, map[string]any{
		"id":         newID,
		"short_code": newCode,
		"shortCode":  newCode,
		"alias":      newAlias,
		"title":      newTitle,
		"shortUrl":   shortURLWithDomain(ctx, did, newAlias),
	}, 200)
}

// insertDuplicateLink copies the link row and its side tables in one transaction.
func insertDuplicateLink(ctx context.Context, srcID, userID, code, alias, title string) (string, error) {
	txCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tx, err := db.Pool.Begin(txCtx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(txCtx) }()

	var newID string
	err = tx.QueryRow(txCtx, `
		INSERT INTO links (user_id, short_code, alias, original_url, destination_url, title, workspace_id, domain_id, folder_id,
		                   utm_source, utm_medium, utm_campaign, utm_content, utm_term,
		                   og_title, og_image, og_description,
		                   android_redirect, ios_redirect, macos_redirect, windows_redirect, linux_redirect,
		                   description, image, video, expired_url, comments,
		                   proxy, rewrite, do_index, public_stats, track_conversion,
		                   password_hash, expires_at, malware_scan_enabled, bot_filter_enabled,
		                   ab_enabled, rotation_enabled)
		SELECT $2::uuid, $3, $4, original_url, destination_url, $5, workspace_id, domain_id, folder_id,
		       utm_source, utm_medium, utm_campaign, utm_content, utm_term,
		       og_title, og_image, og_description,
		       android_redirect, ios_redirect, macos_redirect, windows_redirect, linux_redirect,
		       description, image, video, expired_url, comments,
		       proxy, rewrite, do_index, public_stats, track_conversion,
		       password_hash, expires_at, malware_scan_enabled, bot_filter_enabled,
		       COALESCE(ab_enabled, false), COALESCE(rotation_enabled, false)
		  FROM links WHERE id::text = $1
		RETURNING id::text`, srcID, userID, code, alias, title).Scan(&newID)
	if err != nil {
		return "", err
	}
	for _, q := range []string{
		`INSERT INTO link_tags (link_id, tag_id) SELECT $1::uuid, tag_id FROM link_tags WHERE link_id::text = $2 ON CONFLICT DO NOTHING`,
		`INSERT INTO link_geo_rules (link_id, country_code, destination_url) SELECT $1::uuid, country_code, destination_url FROM link_geo_rules WHERE link_id::text = $2`,
		`INSERT INTO link_ab_variants (link_id, destination_url, weight, name) SELECT $1::uuid, destination_url, weight, name FROM link_ab_variants WHERE link_id::text = $2`,
		`INSERT INTO link_rotation_urls (link_id, destination_url, position) SELECT $1::uuid, destination_url, position FROM link_rotation_urls WHERE link_id::text = $2`,
	} {
		if _, err := tx.Exec(txCtx, q, newID, srcID); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(txCtx); err != nil {
		return "", err
	}
	return newID, nil
}
