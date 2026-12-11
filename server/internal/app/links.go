package app

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

type ShortenRequest struct {
	URL           string `json:"url"`
	CustomCode    string `json:"customCode,omitempty"`
	Title         string `json:"title,omitempty"`
	Password      string `json:"password,omitempty"`
	CaptchaToken  string `json:"captchaToken,omitempty"`
	ExpiresInDays *int   `json:"expiresInDays,omitempty"`
	// Absolute expiry (RFC3339). Takes precedence over ExpiresInDays.
	ExpiresAt       string   `json:"expiresAt,omitempty"`
	WorkspaceID     string   `json:"workspaceId,omitempty"`
	DomainID        string   `json:"domainId,omitempty"`
	FolderID        string   `json:"folderId,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	AndroidRedirect string   `json:"androidRedirect,omitempty"`
	IOSRedirect     string   `json:"iosRedirect,omitempty"`
	MacOSRedirect   string   `json:"macosRedirect,omitempty"`
	WindowsRedirect string   `json:"windowsRedirect,omitempty"`
	LinuxRedirect   string   `json:"linuxRedirect,omitempty"`
	// Per-link safety toggles. Pointers so an omitted field defaults to enabled
	// (true) rather than Go's zero-value false.
	MalwareScan *bool `json:"malwareScan,omitempty"`
	BotFilter   *bool `json:"botFilter,omitempty"`
	GeoRules    []struct {
		CountryCode    string `json:"countryCode"`
		DestinationURL string `json:"destinationUrl"`
	} `json:"geoRules,omitempty"`
	// Link enhancements
	Description     string `json:"description,omitempty"`
	Image           string `json:"image,omitempty"`
	Video           string `json:"video,omitempty"`
	ExpiredURL      string `json:"expiredUrl,omitempty"`
	Comments        string `json:"comments,omitempty"`
	ExternalID      string `json:"externalId,omitempty"`
	Proxy           bool   `json:"proxy,omitempty"`
	Rewrite         bool   `json:"rewrite,omitempty"`
	DoIndex         bool   `json:"doIndex,omitempty"`
	PublicStats     bool   `json:"publicStats,omitempty"`
	TrackConversion bool   `json:"trackConversion,omitempty"`
	Archived        bool   `json:"archived,omitempty"`
	UTMSource       string `json:"utmSource,omitempty"`
	UTMMedium       string `json:"utmMedium,omitempty"`
	UTMCampaign     string `json:"utmCampaign,omitempty"`
	UTMTerm         string `json:"utmTerm,omitempty"`
	UTMContent      string `json:"utmContent,omitempty"`
	// Create the link inside this campaign: it joins on creation and inherits the
	// campaign's UTMs and default domain for any field left blank.
	CampaignID string `json:"campaignId,omitempty"`
}

type ShortenResponse struct {
	ShortCode string `json:"shortCode"`
	Alias     string `json:"alias"`
	ShortURL  string `json:"shortUrl"`
	ID        string `json:"id"`
}

const (
	shortCodeCharset           = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	shortCodeLength            = 7
	maxShortCodeRetries        = 5
	maxPasswordAttempts        = 5
	passwordLockoutMins        = 15
	failedPasswordDelay        = 150 * time.Millisecond
	anonymousFingerprintCookie = "trims_anon_fp"
	csrfCookieName             = "csrf_token"
	// maxAliasLength bounds any alias/short-code we accept from a URL path or
	// query string before it reaches the DB or a rendered page.
	maxAliasLength = 128
	// maxWarningReasonLength clamps the attacker-supplied threat label shown on
	// the /warning interstitial.
	maxWarningReasonLength = 200
)

func generateShortCode() (string, error) {
	b := make([]byte, shortCodeLength)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(shortCodeCharset))))
		if err != nil {
			return "", fmt.Errorf("failed to generate random number: %w", err)
		}
		b[i] = shortCodeCharset[n.Int64()]
	}
	return string(b), nil
}

func computeExpiresAt(expiresInDays *int) (*time.Time, error) {
	if expiresInDays == nil {
		return nil, nil
	}
	if *expiresInDays <= 0 {
		return nil, fmt.Errorf("Expiry must be at least 1 day")
	}
	if *expiresInDays > 365 {
		return nil, fmt.Errorf("Expiry must be 365 days or less")
	}
	expiresAt := time.Now().UTC().Add(time.Duration(*expiresInDays) * 24 * time.Hour)
	return &expiresAt, nil
}

// anonymousRequestUsesGatedSettings reports whether a create request sets anything a
// signed-in caller would need a paid plan for (the same fields createLinkHandler gates
// for them). Called after the device redirect fields have been trimmed.
func anonymousRequestUsesGatedSettings(req *ShortenRequest) bool {
	return strings.TrimSpace(req.Password) != "" ||
		req.ExpiresInDays != nil || strings.TrimSpace(req.ExpiresAt) != "" ||
		strings.TrimSpace(req.ExpiredURL) != "" ||
		req.AndroidRedirect != "" || req.IOSRedirect != "" || req.MacOSRedirect != "" ||
		req.WindowsRedirect != "" || req.LinuxRedirect != "" ||
		len(req.GeoRules) > 0 ||
		req.Proxy || req.Rewrite ||
		strings.TrimSpace(req.Image) != "" || strings.TrimSpace(req.Video) != "" ||
		req.TrackConversion
}

// getLinkDetailHandler serves GET /api/links/{id}. The list endpoint only
// carries what the table renders; the edit sheet needs the link's complete
// state, including the rows that live in side tables (tags, geo rules, A/B
// variants, rotation URLs). Read access is granted to any member of the link's
// workspace; writes stay owner-only in patchLinkHandler.
func getLinkDetailHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	// Expect exactly api/links/{id}: sub-resources have their own handlers.
	if len(parts) != 3 {
		errorResponse(w, "Not found", 404)
		return
	}
	linkID := parts[2]
	if !looksLikeUUID(linkID) {
		errorResponse(w, "Link not found", 404)
		return
	}

	var (
		id, shortCode, alias, destination, originalURL string
		title, desc, img, vid, expURL, comments, extID *string
		utmSrc, utmMed, utmCamp, utmTrm, utmCont       *string
		androidRedir, iosRedir                         *string
		macosRedir, windowsRedir, linuxRedir           *string
		clicks                                         int64
		exp                                            *time.Time
		createdAt, updatedAt                           time.Time
		hasPassword                                    bool
		proxy, rewrite, doIdx, pubStats                bool
		trackConv, archived                            bool
		malwareScan, botFilter                         bool
		abEnabled, rotationEnabled                     bool
		folderID, domainID                             *string
		domainHost, workspaceID                        string
		leads, sales                                   int
		saleAmount                                     int64
		isOwner                                        bool
	)

	dbCtx, cancel := db.WithTimeout(ctx)
	err := db.Pool.QueryRow(dbCtx, `
		SELECT l.id::text, l.short_code, l.alias,
		       COALESCE(NULLIF(l.destination_url, ''), l.original_url), l.original_url,
		       l.title, l.description, l.image, l.video, l.expired_url, l.comments, l.external_id,
		       l.utm_source, l.utm_medium, l.utm_campaign, l.utm_term, l.utm_content,
		       l.android_redirect, l.ios_redirect, l.macos_redirect, l.windows_redirect, l.linux_redirect,
		       l.click_count, l.expires_at, l.created_at, l.updated_at,
		       (l.password_hash IS NOT NULL AND l.password_hash <> ''),
		       l.proxy, l.rewrite, l.do_index, l.public_stats, l.track_conversion, l.archived,
		       COALESCE(l.malware_scan_enabled, false), COALESCE(l.bot_filter_enabled, false),
		       COALESCE(l.ab_enabled, false), COALESCE(l.rotation_enabled, false),
		       l.folder_id::text, l.domain_id::text, COALESCE(d.domain, ''),
		       COALESCE(l.workspace_id::text, ''), l.leads, l.sales, l.sale_amount,
		       COALESCE(l.user_id::text = $2, false)
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		WHERE l.id = $1 AND l.deleted_at IS NULL`, linkID, userID).Scan(
		&id, &shortCode, &alias, &destination, &originalURL,
		&title, &desc, &img, &vid, &expURL, &comments, &extID,
		&utmSrc, &utmMed, &utmCamp, &utmTrm, &utmCont,
		&androidRedir, &iosRedir, &macosRedir, &windowsRedir, &linuxRedir,
		&clicks, &exp, &createdAt, &updatedAt,
		&hasPassword,
		&proxy, &rewrite, &doIdx, &pubStats, &trackConv, &archived,
		&malwareScan, &botFilter,
		&abEnabled, &rotationEnabled,
		&folderID, &domainID, &domainHost,
		&workspaceID, &leads, &sales, &saleAmount,
		&isOwner)
	cancel()
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Link not found", 404)
		return
	}
	if err != nil {
		logger.Warn("link detail query failed", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}

	// Non-owners must at least share the link's workspace. The creator shortcut
	// covers personal links only, the same rule as userCanAccessLink: a creator who
	// left the workspace must not keep reading the link's settings and
	// destinations, and an API key stays bound to its own workspace.
	if !isOwner || workspaceID != "" {
		allowed := false
		if workspaceID != "" {
			ok, mErr := workspaceAuthorized(ctx, workspaceID, userID)
			if mErr != nil {
				logger.Error("link detail: authorize workspace", zap.Error(mErr))
				errorResponse(w, "Database error", 500)
				return
			}
			allowed = ok
		}
		if !allowed {
			errorResponse(w, "Link not found", 404)
			return
		}
	}

	domIDStr := ""
	if domainID != nil {
		domIDStr = *domainID
	}
	sCtx, sCancel := db.WithTimeout(ctx)
	shortURL := shortURLWithDomain(sCtx, domIDStr, alias)
	sCancel()

	// Tags (names: patchLinkHandler accepts names and upserts them).
	tags := []string{}
	if tRows, tErr := db.Pool.Query(ctx, `
		SELECT t.name FROM link_tags lt
		JOIN tags t ON t.id = lt.tag_id
		WHERE lt.link_id = $1 ORDER BY t.name`, linkID); tErr == nil {
		for tRows.Next() {
			var name string
			if tRows.Scan(&name) == nil {
				tags = append(tags, name)
			}
		}
		tRows.Close()
	}

	// Geo rules: the edit sheet's "Geo Rules" section reads these.
	geoRules := []map[string]any{}
	if gRows, gErr := db.Pool.Query(ctx, `
		SELECT country_code, destination_url FROM link_geo_rules
		WHERE link_id = $1 ORDER BY country_code`, linkID); gErr == nil {
		for gRows.Next() {
			var cc, dest string
			if gRows.Scan(&cc, &dest) == nil {
				geoRules = append(geoRules, map[string]any{"country": cc, "url": dest})
			}
		}
		gRows.Close()
	}

	// A/B variants.
	abVariants := []map[string]any{}
	if aRows, aErr := db.Pool.Query(ctx, `
		SELECT COALESCE(name, ''), destination_url, weight, COALESCE(click_count, 0)
		FROM link_ab_variants WHERE link_id = $1 ORDER BY created_at, id`, linkID); aErr == nil {
		for aRows.Next() {
			var name, dest string
			var weight int
			var vClicks int
			if aRows.Scan(&name, &dest, &weight, &vClicks) == nil {
				abVariants = append(abVariants, map[string]any{
					"name": name, "url": dest, "weight": weight, "clickCount": vClicks,
				})
			}
		}
		aRows.Close()
	}

	// Rotation URLs.
	rotationURLs := []string{}
	if rRows, rErr := db.Pool.Query(ctx, `
		SELECT destination_url FROM link_rotation_urls
		WHERE link_id = $1 ORDER BY position`, linkID); rErr == nil {
		for rRows.Next() {
			var u string
			if rRows.Scan(&u) == nil {
				rotationURLs = append(rotationURLs, u)
			}
		}
		rRows.Close()
	}

	linkHost := domainHost
	if strings.EqualFold(linkHost, basePlatformHost) {
		linkHost = ""
	}

	out := map[string]any{
		"id": id, "shortCode": shortCode, "alias": alias,
		"shortUrl": shortURL, "domain": linkHost,
		"originalUrl": originalURL, "destination": destination,
		"clickCount": clicks, "hasPassword": hasPassword,
		"createdAt": createdAt.UTC().Format(time.RFC3339),
		"updatedAt": updatedAt.UTC().Format(time.RFC3339),
		"proxy":     proxy, "rewrite": rewrite, "doIndex": doIdx,
		"publicStats": pubStats, "trackConversion": trackConv, "archived": archived,
		"malwareScan": malwareScan, "botFilter": botFilter,
		"leads": leads, "sales": sales, "saleAmount": saleAmount,
		"tags": tags, "geoRules": geoRules,
		"abEnabled": abEnabled, "abVariants": abVariants,
		"rotationEnabled": rotationEnabled, "rotationUrls": rotationURLs,
		"canEdit": linkDetailCanEdit(ctx, workspaceID, userID, isOwner),
	}
	if domIDStr != "" {
		out["domainId"] = domIDStr
	}
	if folderID != nil {
		out["folderId"] = *folderID
	}
	if exp != nil {
		out["expiresAt"] = exp.UTC().Format(time.RFC3339)
	}
	for k, v := range map[string]*string{
		"title": title, "description": desc, "image": img, "video": vid,
		"expiredUrl": expURL, "comments": comments, "externalId": extID,
		"utmSource": utmSrc, "utmMedium": utmMed, "utmCampaign": utmCamp,
		"utmTerm": utmTrm, "utmContent": utmCont,
		"androidRedirect": androidRedir, "iosRedirect": iosRedir,
		"macosRedirect": macosRedir, "windowsRedirect": windowsRedir, "linuxRedirect": linuxRedir,
	} {
		if v != nil {
			out[k] = *v
		}
	}
	jsonResponse(w, out, 200)
}

// workspaceIDForLink returns the workspace_id for a link (empty if none/unset).
// Used for audit logging where the workspace isn't already in scope.
func workspaceIDForLink(ctx context.Context, linkID string) string {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID *string
	if err := db.Pool.QueryRow(dbCtx, `SELECT workspace_id::text FROM links WHERE id = $1`, linkID).Scan(&wsID); err != nil {
		return ""
	}
	if wsID == nil {
		return ""
	}
	return *wsID
}

// recordActivity writes a workspace activity-feed entry (best-effort). It powers
// the dashboard overview's recent-activity feed. Failures are logged, never
// surfaced to the caller, so activity logging can never break a core operation.
func recordActivity(ctx context.Context, workspaceID, userID, activityType, label, detail string) {
	if strings.TrimSpace(workspaceID) == "" {
		return
	}
	var uid any = nil
	if userID != "" {
		uid = userID
	}
	if _, err := db.Pool.Exec(ctx,
		`INSERT INTO activity_events (workspace_id, user_id, activity_type, label, detail) VALUES ($1, $2, $3, $4, $5)`,
		workspaceID, uid, activityType, label, detail); err != nil {
		logger.Warn("record activity", zap.Error(err))
	}
}

func deleteLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 4 {
		errorResponse(w, "Link ID required", 400)
		return
	}
	linkID := parts[len(parts)-1]

	// Resolve the link by the access rule the rest of the app uses: the creator,
	// or any member of its workspace. The previous `l.user_id=$2` predicate meant
	// workspace admins and editors could not delete a teammate's link.
	var alias, domainHost string
	var wsID *string
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx, `
		SELECT l.alias, COALESCE(d.domain, ''), l.workspace_id::text
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		WHERE l.id::text = $1 AND l.deleted_at IS NULL
		  AND (
		    l.user_id::text = $2
		    OR l.workspace_id IN (
		      SELECT w.id FROM workspaces w
		      LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		      WHERE w.deleted_at IS NULL AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)
		    )
		  )`, linkID, userID).Scan(&alias, &domainHost, &wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Link not found", 404)
		return
	}
	// Any error other than ErrNoRows fails the request. Falling through with
	// alias/domainHost empty would evict the wrong cache key and still report
	// success.
	if err != nil {
		logger.Error("delete link: resolve link", zap.String("link_id", linkID), zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	// Workspace-owned links additionally require write permission (editor+).
	if wsID != nil {
		if !requireWorkspaceAccess(w, r, *wsID, userID) {
			return
		}
	}
	dbCtx2, cancel2 := db.WithTimeout(ctx)
	defer cancel2()
	tag, err := db.Pool.Exec(dbCtx2, `UPDATE links SET deleted_at=NOW(), updated_at=NOW() WHERE id::text=$1 AND deleted_at IS NULL`, linkID)
	if err != nil {
		errorResponse(w, "Failed to delete link", 500)
		return
	}
	// Report a no-op as a no-op rather than returning {"success": true}.
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Link not found", 404)
		return
	}
	evictRedirectCacheAfterEdit(redirectCacheKey(strings.ToLower(domainHost), alias))
	if wsID != nil {
		auditlog.Record(ctx, auditlog.RecordParams{
			WorkspaceID:  *wsID,
			UserID:       userID,
			Action:       "link.deleted",
			ResourceType: "link",
			ResourceID:   linkID,
			Description:  fmt.Sprintf("Deleted link /%s", alias),
			IPAddress:    getClientIP(r),
			UserAgent:    r.UserAgent(),
		})
		recordActivity(ctx, *wsID, userID, "link.deleted", fmt.Sprintf("Deleted /%s", alias), "")
	}
	dispatchLinkEvent(ctx, "link.deleted", linkID)
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// Archive / Unarchive link

func archiveLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	var req struct {
		LinkID   string `json:"linkId"`
		Archived bool   `json:"archived"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.LinkID == "" {
		errorResponse(w, "linkId required", 400)
		return
	}

	// Creator-or-workspace-member access, with the editor+ rule for workspace
	// links.
	if !authorizeLinkWrite(w, r, req.LinkID, userID) {
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tag, err := db.Pool.Exec(dbCtx,
		`UPDATE links SET archived = $1, updated_at = NOW() WHERE id::text = $2 AND deleted_at IS NULL`,
		req.Archived, req.LinkID)
	if err != nil {
		errorResponse(w, "Failed to update link", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Link not found", 404)
		return
	}
	if wsID := workspaceIDForLink(ctx, req.LinkID); wsID != "" {
		action := "link.archived"
		desc := "Archived link"
		if !req.Archived {
			action = "link.unarchived"
			desc = "Unarchived link"
		}
		auditlog.Record(ctx, auditlog.RecordParams{
			WorkspaceID:  wsID,
			UserID:       userID,
			Action:       action,
			ResourceType: "link",
			ResourceID:   req.LinkID,
			Description:  desc,
			IPAddress:    getClientIP(r),
			UserAgent:    r.UserAgent(),
		})
	}
	jsonResponse(w, map[string]any{"success": true, "archived": req.Archived}, 200)
}

// Transfer link to another workspace

func transferLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	var req struct {
		LinkID          string `json:"linkId"`
		TargetWorkspace string `json:"targetWorkspaceId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.LinkID == "" || req.TargetWorkspace == "" {
		errorResponse(w, "linkId and targetWorkspaceId required", 400)
		return
	}

	// Source: creator-or-member access plus the editor+ rule, so a workspace admin
	// can move a teammate's link.
	if !authorizeLinkWrite(w, r, req.LinkID, userID) {
		return
	}

	// Destination: requireWorkspaceAccess recognises the workspace owner (who has
	// no member row in older workspaces) and checks the caller's role. This is a
	// POST, so it demands editor+: a viewer cannot pull links into a workspace
	// they are only allowed to read.
	if !requireWorkspaceAccess(w, r, req.TargetWorkspace, userID) {
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// What the link points at in its current workspace stays there. Moving
	// workspace_id alone would leave the old workspace's campaigns listing the
	// link (and a campaign edit rewriting its UTMs), its old tags, folder and
	// pixels applying, and a link on the old workspace's custom domain serving on
	// that domain while only the new workspace could see or edit it.
	var srcWS, domainID string
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(workspace_id::text,''), COALESCE(domain_id::text,'') FROM links WHERE id::text = $1 AND deleted_at IS NULL`,
		req.LinkID).Scan(&srcWS, &domainID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Link not found", 404)
			return
		}
		errorResponse(w, "Failed to transfer link", 500)
		return
	}
	if strings.EqualFold(srcWS, strings.TrimSpace(req.TargetWorkspace)) {
		jsonResponse(w, map[string]any{"success": true, "workspaceId": req.TargetWorkspace}, 200)
		return
	}
	if domainID != "" {
		onTarget, derr := domainInWorkspace(dbCtx, domainID, req.TargetWorkspace)
		if derr != nil {
			errorResponse(w, "Failed to transfer link", 500)
			return
		}
		if !onTarget {
			errorResponse(w, "This link is on a custom domain of its current workspace. Move it to the default domain or a domain of the target workspace first.", 409)
			return
		}
	}

	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		errorResponse(w, "Failed to transfer link", 500)
		return
	}
	defer tx.Rollback(dbCtx)
	// Keep the deleted_at guard the resolution step used, and report a no-op
	// rather than claiming success.
	tag, err := tx.Exec(dbCtx,
		`UPDATE links SET workspace_id = $1, folder_id = NULL, primary_campaign_id = NULL, updated_at = NOW()
		  WHERE id::text = $2 AND deleted_at IS NULL`,
		req.TargetWorkspace, req.LinkID)
	if err != nil {
		errorResponse(w, "Failed to transfer link", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Link not found", 404)
		return
	}
	for _, q := range []string{
		`DELETE FROM link_tags WHERE link_id = $1::uuid`,
		`DELETE FROM campaign_links WHERE link_id = $1::uuid`,
		`DELETE FROM link_pixels WHERE link_id = $1::uuid`,
	} {
		if _, err := tx.Exec(dbCtx, q, req.LinkID); err != nil {
			logger.Error("transfer link: detach source-workspace data", zap.String("link_id", req.LinkID), zap.Error(err))
			errorResponse(w, "Failed to transfer link", 500)
			return
		}
	}
	if err := tx.Commit(dbCtx); err != nil {
		errorResponse(w, "Failed to transfer link", 500)
		return
	}
	// The cached redirect carries the old campaign's state and UTMs.
	evictRedirectCacheForLink(ctx, req.LinkID)

	jsonResponse(w, map[string]any{"success": true, "workspaceId": req.TargetWorkspace}, 200)
}

func duplicateLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 5 || parts[4] != "duplicate" {
		errorResponse(w, "Invalid path", 400)
		return
	}
	linkID := parts[3]

	// Creator-or-workspace-member access with the editor+ rule, so teammates can
	// duplicate each other's links.
	if !authorizeLinkWrite(w, r, linkID, userID) {
		return
	}

	// The copy (alias "<alias>-copy[-n]", full settings, quota/cap) is built in
	// link_duplicate.go.
	duplicateLink(w, r, linkID, userID)
}

func checkLinkAliasHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	alias := strings.TrimSpace(r.URL.Query().Get("alias"))
	domainID := strings.TrimSpace(r.URL.Query().Get("domain_id"))

	if alias == "" {
		errorResponse(w, "alias parameter required", 400)
		return
	}
	// Same reserved check the create path applies, and scoped the same way, so the
	// two can never disagree. They did: this reported "blog" as available and the
	// create path accepted it, producing a link the edge could never route.
	if err := validateAlias(alias, domainID == ""); err != nil {
		jsonResponse(w, map[string]any{"available": false, "reason": err.Error()}, 200)
		return
	}

	var count int
	var err error

	if domainID != "" {
		// The domain must be one the caller can use. Accepting any domain_id
		// would make this an alias-existence oracle for every tenant's custom
		// domains.
		wsID, wErr := workspaceForDomainAccessibleToUser(ctx, domainID, userID)
		if wErr != nil {
			logger.Error("check alias: resolve domain", zap.Error(wErr))
			errorResponse(w, "Server error", 500)
			return
		}
		if wsID == "" {
			errorResponse(w, "Domain not found", 404)
			return
		}
		err = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM links WHERE alias = $1 AND domain_id::text = $2 AND deleted_at IS NULL`,
			alias, domainID).Scan(&count)
	} else {
		err = db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM links WHERE alias = $1 AND domain_id IS NULL AND deleted_at IS NULL`,
			alias).Scan(&count)
	}

	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}

	jsonResponse(w, map[string]any{"available": count == 0}, 200)
}
