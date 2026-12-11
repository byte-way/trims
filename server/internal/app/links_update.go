package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// patchLinkRequest is the body of PATCH /api/links/:id. Fields left out (nil)
// are not changed.
type patchLinkRequest struct {
	Title          *string  `json:"title"`
	Description    *string  `json:"description"`
	DestinationURL *string  `json:"destination_url"`
	URL            *string  `json:"url"`
	Tags           []string `json:"tags"`
	FolderID       *string  `json:"folder_id"`
	ExpiresInDays  *int     `json:"expires_in_days"`
	// Absolute expiry (RFC3339). Empty string clears the expiry. Takes
	// precedence over expires_in_days when both are sent.
	ExpiresAt       *string `json:"expires_at"`
	Password        *string `json:"password"`
	AndroidRedirect *string `json:"android_redirect"`
	IOSRedirect     *string `json:"ios_redirect"`
	MacOSRedirect   *string `json:"macos_redirect"`
	WindowsRedirect *string `json:"windows_redirect"`
	LinuxRedirect   *string `json:"linux_redirect"`
	MalwareScan     *bool   `json:"malware_scan"`
	BotFilter       *bool   `json:"bot_filter"`
	GeoRules        []struct {
		CountryCode    string `json:"country_code"`
		DestinationURL string `json:"destination_url"`
	} `json:"geo_rules"`
	// Link enhancements
	Image           *string `json:"image"`
	Video           *string `json:"video"`
	ExpiredURL      *string `json:"expired_url"`
	Comments        *string `json:"comments"`
	ExternalID      *string `json:"external_id"`
	Proxy           *bool   `json:"proxy"`
	Rewrite         *bool   `json:"rewrite"`
	DoIndex         *bool   `json:"do_index"`
	PublicStats     *bool   `json:"public_stats"`
	TrackConversion *bool   `json:"track_conversion"`
	Archived        *bool   `json:"archived"`
	UTMSource       *string `json:"utm_source"`
	UTMMedium       *string `json:"utm_medium"`
	UTMCampaign     *string `json:"utm_campaign"`
	UTMTerm         *string `json:"utm_term"`
	UTMContent      *string `json:"utm_content"`
}

func patchLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPatch {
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

	var req patchLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Authorize up-front so cross-tenant edits return 404 rather than a silent
	// 200 that changes nothing, and capture the alias + domain host for cache
	// eviction (the redirect cache is keyed by the domain-namespaced alias).
	//
	// Access is creator-or-workspace-member, with the editor+ rule applied for
	// workspace-owned links. The previous `l.user_id = $2` predicate meant a
	// workspace admin or editor could not edit a teammate's link.
	linkWorkspaceID, linkOK, linkErr := resolveAccessibleLink(ctx, linkID, userID)
	if linkErr != nil {
		logger.Error("patch link: resolve link", zap.String("link_id", linkID), zap.Error(linkErr))
		errorResponse(w, "Database error", 500)
		return
	}
	if !linkOK {
		errorResponse(w, "Link not found", 404)
		return
	}
	if linkWorkspaceID != nil {
		if !requireWorkspaceAccess(w, r, *linkWorkspaceID, userID) {
			return
		}
	}
	// A folder move has to stay inside the link's own workspace, so a link cannot be
	// filed into another tenant's folder.
	if !checkPatchFolder(w, ctx, req, linkWorkspaceID) {
		return
	}

	var linkAlias, linkDomainHost string
	if !loadPatchLinkHost(w, ctx, linkID, &linkAlias, &linkDomainHost) {
		return
	}

	// Plan gating for premium link controls
	// Setting (not clearing) any of these requires a paid plan. Reads/clears
	// are always allowed so downgraded users can still remove premium settings.
	//
	// Only fields that are present and differ from the stored value count, so a
	// downgraded user can still edit the title/tags of a link that already
	// carries premium settings (the edit sheet round-trips every field), and
	// clearing (null/empty/false) never needs the plan. See computePremiumNeeds.
	patchGeoRules, patchScan, ok := checkPatchRequest(w, ctx, &req, linkID, linkWorkspaceID, userID)
	if !ok {
		return
	}

	// Build dynamic update query
	q := &patchQuery{argIdx: 1}
	editedDestination, ok := patchDestination(w, ctx, req, linkID, patchScan, q)
	if !ok {
		return
	}

	// Device overrides, validated and scanned like the destination.
	//
	// A PATCH is partial, so the "every device replaces the destination" check has to
	// run on the link as it will look after this edit: the stored values, overlaid with
	// whatever this request changes. Checking only the submitted fields would let the
	// same mistake through one field at a time.
	if !checkPatchDeviceRedirects(w, ctx, req, linkID, editedDestination) {
		return
	}

	if !collectPatchFields(w, req, q) {
		return
	}

	// `geo_rules: []` is a meaningful edit (clear all rules), so it counts as a
	// change even though it touches no column on `links`.
	if len(q.updates) == 0 && req.GeoRules == nil && req.Tags == nil {
		errorResponse(w, "No fields to update", 400)
		return
	}

	if len(q.updates) > 0 {
		q.updates = append(q.updates, "updated_at = NOW()")
		q.args = append(q.args, linkID)

		// Authorization already happened above via resolveAccessibleLink +
		// requireWorkspaceAccess, so the row filter must not have a creator-only
		// predicate.
		query := fmt.Sprintf(`UPDATE links SET %s WHERE id::text = $%d AND deleted_at IS NULL`, strings.Join(q.updates, ", "), q.argIdx)
		if _, err := db.Pool.Exec(ctx, query, q.args...); err != nil {
			logger.Warn("link update failed", zap.Error(err))
			errorResponse(w, "Failed to update link", 500)
			return
		}
	}

	// Handle the tags update if provided. Tags live in the link's own workspace,
	// and every error fails the request rather than dropping tags while reporting
	// success.
	if !replaceLinkTags(w, ctx, req, linkWorkspaceID, linkID) {
		return
	}

	// Handle geo_rules update if provided
	if req.GeoRules != nil {
		// Validated and scanned above.
		if err := replaceGeoRules(ctx, linkID, patchGeoRules, true); err != nil {
			logger.Error("patch link: write geo rules", zap.String("link_id", linkID), zap.Error(err))
			errorResponse(w, "Failed to update geo rules", 500)
			return
		}
	}

	// Evict the redirect cache so edits (destination, device redirects, geo
	// rules) take effect immediately instead of serving the stale cached target.
	// Done last so the cache can't be re-warmed from a half-applied update.
	if linkAlias != "" {
		evictRedirectCacheAfterEdit(redirectCacheKey(strings.ToLower(linkDomainHost), linkAlias))
	}

	if wsID := workspaceIDForLink(ctx, linkID); wsID != "" {
		auditlog.Record(ctx, auditlog.RecordParams{
			WorkspaceID:  wsID,
			UserID:       userID,
			Action:       "link.updated",
			ResourceType: "link",
			ResourceID:   linkID,
			Description:  "Updated link settings",
			IPAddress:    getClientIP(r),
			UserAgent:    r.UserAgent(),
		})
	}
	// Webhook / workflow event (no-op for personal links).
	dispatchLinkEvent(ctx, "link.updated", linkID)

	jsonResponse(w, map[string]any{"success": true}, 200)
}

// patchQuery collects the SET clauses of a link edit and their arguments.
type patchQuery struct {
	updates []string
	args    []any
	argIdx  int // number of the next placeholder
}

// checkPatchRequest runs the plan gates on an edit, checks its geo rules and
// expired URL like a new destination, and applies the workspace UTM rules.
// It returns the checked geo rules and whether malware scanning applies
// after the edit. It answers the request itself when the edit is refused.
func checkPatchRequest(w http.ResponseWriter, ctx context.Context, req *patchLinkRequest, linkID string, linkWorkspaceID *string, userID string) (geoRules []geoRuleInput, scan bool, ok bool) {
	patchGeoInput := make([]geoRuleInput, 0, len(req.GeoRules))
	for _, g := range req.GeoRules {
		patchGeoInput = append(patchGeoInput, geoRuleInput{CountryCode: g.CountryCode, DestinationURL: g.DestinationURL})
	}
	if !checkPatchGeoRules(w, ctx, linkID, *req, patchGeoInput, userID) {
		return
	}
	// Scanning preference after this edit (for expired-URL and geo checks).
	scan = true
	if !resolvePatchScan(w, ctx, linkID, &scan, *req, userID) {
		return
	}
	if req.ExpiredURL != nil {
		v, verr := validateExpiredURL(ctx, *req.ExpiredURL, scan)
		if verr != nil {
			errorResponse(w, verr.Error(), 400)
			return
		}
		req.ExpiredURL = &v
	}
	if req.GeoRules != nil {
		var gerr error
		if geoRules, gerr = normalizeGeoRules(ctx, patchGeoInput, scan); gerr != nil {
			errorResponse(w, gerr.Error(), 400)
			return
		}
	}

	// Workspace UTM governance applies to edits as it does to creation, or the rules
	// could be bypassed by creating a link untagged and tagging it afterwards.
	if !checkPatchUTMRules(w, ctx, linkWorkspaceID, *req) {
		return
	}
	return geoRules, scan, true
}

// patchDestination adds a destination change to q, after the same checks as
// a new link gets. UTM edits are written into the stored destination too.
// editedDestination is the destination after the edit, or "" when the edit
// leaves it alone.
func patchDestination(w http.ResponseWriter, ctx context.Context, req patchLinkRequest, linkID string, scan bool, q *patchQuery) (editedDestination string, ok bool) {
	// Allow editing the destination URL (the most important editable field).
	// Accept either destination_url or url; validate + SSRF-check before saving.
	destPtr := req.DestinationURL
	if destPtr == nil {
		destPtr = req.URL
	}
	// UTM edits are also written into the stored destination's query string, so a
	// changed (or cleared) value is not shadowed by the copy the create form baked
	// into the URL.
	utmEdits := map[string]*string{
		"utm_source": req.UTMSource, "utm_medium": req.UTMMedium, "utm_campaign": req.UTMCampaign,
		"utm_term": req.UTMTerm, "utm_content": req.UTMContent,
	}
	utmEdited := req.UTMSource != nil || req.UTMMedium != nil || req.UTMCampaign != nil ||
		req.UTMTerm != nil || req.UTMContent != nil
	if destPtr == nil && utmEdited {
		var storedDest string
		sdCtx, sdCancel := db.WithTimeout(ctx)
		sdErr := db.Pool.QueryRow(sdCtx,
			`SELECT COALESCE(destination_url, original_url, '') FROM links WHERE id::text = $1 AND deleted_at IS NULL`,
			linkID).Scan(&storedDest)
		sdCancel()
		if sdErr == nil {
			if rewritten := rewriteDestinationUTMs(storedDest, utmEdits); rewritten != storedDest {
				q.updates = append(q.updates, fmt.Sprintf("destination_url = $%d", q.argIdx))
				q.args = append(q.args, rewritten)
				q.argIdx++
			}
		} else {
			logger.Warn("patch link: load destination for UTM rewrite", zap.String("link_id", linkID), zap.Error(sdErr))
		}
	}
	if destPtr != nil {
		newDest := strings.TrimSpace(*destPtr)
		if err := links.ValidateURL(newDest); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
		validated, verr := validateRedirectURLForCreate(ctx, newDest)
		if verr != nil {
			errorResponse(w, verr.Error(), 400)
			return
		}
		// Scanned like the create path when the destination changes, so an
		// edit cannot swap a clean destination for one the create-time scan would
		// refuse. An unchanged destination is not re-scanned: the edit form always
		// sends it, and failing every title or tag edit because the stored URL was
		// flagged later would break unrelated edits (the click-time check already
		// handles a flagged stored URL).
		if scan && !sameRedirectTarget(validated, storedLinkDestination(ctx, linkID)) &&
			destinationFlagged(ctx, validated, scan) {
			errorResponse(w, "This URL has been flagged as potentially dangerous and cannot be shortened", 400)
			return
		}
		if utmEdited {
			validated = rewriteDestinationUTMs(validated, utmEdits)
		}
		q.updates = append(q.updates, fmt.Sprintf("destination_url = $%d", q.argIdx))
		q.args = append(q.args, validated)
		q.argIdx++
		q.updates = append(q.updates, fmt.Sprintf("original_url = $%d", q.argIdx))
		q.args = append(q.args, validated)
		q.argIdx++
		editedDestination = validated
	}
	return editedDestination, true
}

// collectPatchFields adds the change to every column but the destination to q.
func collectPatchFields(w http.ResponseWriter, req patchLinkRequest, q *patchQuery) (proceed bool) {
	if req.Title != nil {
		// Same limit as create, which PATCH did not apply.
		if len(strings.TrimSpace(*req.Title)) > maxLinkTitleBytes {
			errorResponse(w, "Title must be 200 characters or less", 400)
			return
		}
		q.updates = append(q.updates, fmt.Sprintf("title = $%d", q.argIdx))
		q.args = append(q.args, strings.TrimSpace(*req.Title))
		q.argIdx++
	}
	if err := checkLinkTextFields(linkTextFieldsFor(req.Description, req.Comments, req.ExternalID,
		req.UTMSource, req.UTMMedium, req.UTMCampaign, req.UTMTerm, req.UTMContent)...); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	if req.Description != nil {
		q.updates = append(q.updates, fmt.Sprintf("description = $%d", q.argIdx))
		q.args = append(q.args, strings.TrimSpace(*req.Description))
		q.argIdx++
	}
	if req.FolderID != nil {
		// An empty string means "no folder": write NULL rather than letting the
		// uuid cast blow up.
		if strings.TrimSpace(*req.FolderID) == "" {
			q.updates = append(q.updates, "folder_id = NULL")
		} else {
			q.updates = append(q.updates, fmt.Sprintf("folder_id = $%d", q.argIdx))
			q.args = append(q.args, strings.TrimSpace(*req.FolderID))
			q.argIdx++
		}
	}
	if !patchExpiry(w, req, &q.updates, &q.argIdx, &q.args) {
		return
	}
	if !patchPassword(w, req, &q.updates, &q.argIdx, &q.args) {
		return
	}
	if req.AndroidRedirect != nil {
		if *req.AndroidRedirect == "" {
			q.updates = append(q.updates, "android_redirect = NULL")
		} else {
			q.updates = append(q.updates, fmt.Sprintf("android_redirect = $%d", q.argIdx))
			q.args = append(q.args, *req.AndroidRedirect)
			q.argIdx++
		}
	}
	if req.IOSRedirect != nil {
		if *req.IOSRedirect == "" {
			q.updates = append(q.updates, "ios_redirect = NULL")
		} else {
			q.updates = append(q.updates, fmt.Sprintf("ios_redirect = $%d", q.argIdx))
			q.args = append(q.args, *req.IOSRedirect)
			q.argIdx++
		}
	}
	// Desktop-OS redirects (nullable, mirror android/ios)
	if !collectPatchColumns(w, req, &q.updates, &q.argIdx, &q.args) {
		return
	}
	return true
}

// checkPatchFolder keeps a folder move inside the link's workspace.
func checkPatchFolder(w http.ResponseWriter, ctx context.Context, req patchLinkRequest, linkWorkspaceID *string) (proceed bool) {
	if req.FolderID != nil && strings.TrimSpace(*req.FolderID) != "" {
		if linkWorkspaceID == nil {
			errorResponse(w, "This link is not in a workspace", 400)
			return
		}
		inWS, ferr := folderInWorkspace(ctx, strings.TrimSpace(*req.FolderID), *linkWorkspaceID)
		if ferr != nil {
			logger.Error("patch link: validate folder", zap.Error(ferr))
			errorResponse(w, "Database error", 500)
			return
		}
		if !inWS {
			errorResponse(w, "Folder not found in this workspace", 404)
			return
		}
	}
	return true
}

// loadPatchLinkHost reads the link's alias and domain host.
func loadPatchLinkHost(w http.ResponseWriter, ctx context.Context, linkID string, linkAlias *string, linkDomainHost *string) (proceed bool) {
	{
		ownCtx, ownCancel := db.WithTimeout(ctx)
		ownErr := db.Pool.QueryRow(ownCtx, `
			SELECT l.alias, COALESCE(d.domain, '')
			FROM links l
			LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
			WHERE l.id::text = $1 AND l.deleted_at IS NULL`, linkID).Scan(linkAlias, linkDomainHost)
		ownCancel()
		if errors.Is(ownErr, pgx.ErrNoRows) {
			errorResponse(w, "Link not found", 404)
			return
		} else if ownErr != nil {
			errorResponse(w, "Database error", 500)
			return
		}
	}
	return true
}

// checkPatchGeoRules validates the geo rules after this edit.
func checkPatchGeoRules(w http.ResponseWriter, ctx context.Context, linkID string, req patchLinkRequest, patchGeoInput []geoRuleInput, userID string) (proceed bool) {
	{
		stored, serr := loadStoredPremiumState(ctx, linkID)
		if serr != nil {
			logger.Error("patch link: load premium state", zap.String("link_id", linkID), zap.Error(serr))
			errorResponse(w, "Database error", 500)
			return
		}
		needs := computePremiumNeeds(premiumPatch{
			Password: req.Password, ExpiresInDays: req.ExpiresInDays, ExpiresAt: req.ExpiresAt, ExpiredURL: req.ExpiredURL,
			Android: req.AndroidRedirect, IOS: req.IOSRedirect, MacOS: req.MacOSRedirect, Windows: req.WindowsRedirect, Linux: req.LinuxRedirect,
			Proxy: req.Proxy, Rewrite: req.Rewrite, Image: req.Image, Video: req.Video, TrackConversion: req.TrackConversion,
			GeoRules: patchGeoInput, GeoRulesSet: req.GeoRules != nil,
		}, stored, time.Now())
		if needs.any() {
			plan, perr := saas.GetUserPlan(ctx, userID)
			if perr != nil {
				logger.Error("resolve user plan for premium link controls", zap.Error(perr))
				errorResponse(w, "Failed to validate subscription plan", 500)
				return
			}
			if !writePremiumUpgrade(w, plan, needs) {
				return
			}
		}
	}
	return true
}

// resolvePatchScan works out whether malware scanning applies after this edit.
func resolvePatchScan(w http.ResponseWriter, ctx context.Context, linkID string, patchScan *bool, req patchLinkRequest, userID string) (proceed bool) {
	{
		var cur bool
		scCtx, scCancel := db.WithTimeout(ctx)
		if err := db.Pool.QueryRow(scCtx, `SELECT malware_scan_enabled FROM links WHERE id::text = $1`, linkID).Scan(&cur); err == nil {
			(*patchScan) = cur
		}
		scCancel()
		if req.MalwareScan != nil {
			// Switching the scan off is gated like the premium controls above: only a
			// change from the stored value counts, so a downgraded account can still
			// save a link that already had it off.
			if !*req.MalwareScan && (*patchScan) {
				if _, ok := enforceMalwareScanOptOut(ctx, w, userID); !ok {
					return
				}
			}
			(*patchScan) = *req.MalwareScan
		}
	}
	return true
}

// checkPatchUTMRules applies the workspace UTM rules to an edit.
func checkPatchUTMRules(w http.ResponseWriter, ctx context.Context, linkWorkspaceID *string, req patchLinkRequest) (proceed bool) {
	if linkWorkspaceID != nil && (req.UTMSource != nil || req.UTMMedium != nil || req.UTMCampaign != nil) {
		val := func(p *string) string {
			if p == nil {
				return ""
			}
			return strings.TrimSpace(*p)
		}
		if err := validateUTMValues(ctx, *linkWorkspaceID, val(req.UTMSource), val(req.UTMMedium), val(req.UTMCampaign), false); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
	}
	return true
}

// checkPatchDeviceRedirects validates the device redirects after this edit.
func checkPatchDeviceRedirects(w http.ResponseWriter, ctx context.Context, req patchLinkRequest, linkID string, editedDestination string) (proceed bool) {
	if req.AndroidRedirect != nil || req.IOSRedirect != nil || req.MacOSRedirect != nil ||
		req.WindowsRedirect != nil || req.LinuxRedirect != nil {
		var curDest string
		var curAndroid, curIOS, curMacOS, curWindows, curLinux *string
		var curScan bool
		curCtx, curCancel := db.WithTimeout(ctx)
		curErr := db.Pool.QueryRow(curCtx, `
			SELECT COALESCE(destination_url, original_url), android_redirect, ios_redirect,
			       macos_redirect, windows_redirect, linux_redirect, malware_scan_enabled
			FROM links WHERE id::text = $1 AND deleted_at IS NULL`, linkID).
			Scan(&curDest, &curAndroid, &curIOS, &curMacOS, &curWindows, &curLinux, &curScan)
		curCancel()
		if curErr != nil {
			logger.Error("patch link: load device redirects", zap.String("link_id", linkID), zap.Error(curErr))
			errorResponse(w, "Database error", 500)
			return
		}
		primary := curDest
		if editedDestination != "" {
			primary = editedDestination
		}
		scan := curScan
		if req.MalwareScan != nil {
			scan = *req.MalwareScan
		}

		// Validate only what this request changes. Re-validating untouched stored
		// values would turn an unrelated edit into a failure the moment, say, an old
		// override's host stopped resolving.
		if err := normalizeDeviceRedirects(ctx, primary, scan,
			deviceRedirectFields(req.AndroidRedirect, req.IOSRedirect, req.MacOSRedirect,
				req.WindowsRedirect, req.LinuxRedirect)); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}

		merged := func(edit, stored *string) *string {
			if edit != nil {
				return edit
			}
			if stored == nil {
				empty := ""
				return &empty
			}
			return stored
		}
		if err := rejectFullOverride(primary, deviceRedirectFields(
			merged(req.AndroidRedirect, curAndroid), merged(req.IOSRedirect, curIOS),
			merged(req.MacOSRedirect, curMacOS), merged(req.WindowsRedirect, curWindows),
			merged(req.LinuxRedirect, curLinux))); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
	}
	return true
}

// patchExpiry adds the expiry change to the update.
func patchExpiry(w http.ResponseWriter, req patchLinkRequest, updates *[]string, argIdx *int, args *[]any) (proceed bool) {
	if req.ExpiresAt != nil {
		raw := strings.TrimSpace(*req.ExpiresAt)
		if raw == "" {
			(*updates) = append((*updates), "expires_at = NULL")
		} else {
			parsed, perr := time.Parse(time.RFC3339, raw)
			if perr != nil {
				errorResponse(w, "expires_at must be an RFC3339 timestamp", 400)
				return
			}
			(*updates) = append((*updates), fmt.Sprintf("expires_at = $%d", (*argIdx)))
			(*args) = append((*args), parsed.UTC())
			(*argIdx)++
		}
	} else if req.ExpiresInDays != nil {
		expiresAt, err := computeExpiresAt(req.ExpiresInDays)
		if err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
		if expiresAt != nil {
			(*updates) = append((*updates), fmt.Sprintf("expires_at = $%d", (*argIdx)))
			(*args) = append((*args), *expiresAt)
			(*argIdx)++
		}
	}
	return true
}

// patchPassword adds the password change to the update.
func patchPassword(w http.ResponseWriter, req patchLinkRequest, updates *[]string, argIdx *int, args *[]any) (proceed bool) {
	if req.Password != nil {
		// Emptiness is decided on the trimmed value (sending blank clears the
		// password), but the secret itself is hashed verbatim, as the create path
		// does. The verifier reads the form field untrimmed, so a hash of the trimmed
		// value would make a password with a leading or trailing space stop matching
		// after an edit.
		if strings.TrimSpace(*req.Password) == "" {
			(*updates) = append((*updates), "password_hash = NULL")
		} else {
			// Validated here too, so an arbitrarily large body cannot go straight into
			// the hasher.
			if err := validateLinkPassword(*req.Password); err != nil {
				errorResponse(w, err.Error(), 400)
				return
			}
			hash, err := hashPasswordSecure(*req.Password)
			if err != nil {
				errorResponse(w, "Server error", 500)
				return
			}
			(*updates) = append((*updates), fmt.Sprintf("password_hash = $%d", (*argIdx)))
			(*args) = append((*args), hash)
			(*argIdx)++
		}
	}
	return true
}

// collectPatchColumns adds the remaining simple columns to the update.
func collectPatchColumns(w http.ResponseWriter, req patchLinkRequest, updates *[]string, argIdx *int, args *[]any) (proceed bool) {
	for _, df := range []struct {
		ptr *string
		col string
	}{
		{req.MacOSRedirect, "macos_redirect"},
		{req.WindowsRedirect, "windows_redirect"},
		{req.LinuxRedirect, "linux_redirect"},
	} {
		if df.ptr != nil {
			if strings.TrimSpace(*df.ptr) == "" {
				(*updates) = append((*updates), df.col+" = NULL")
			} else {
				(*updates) = append((*updates), fmt.Sprintf("%s = $%d", df.col, (*argIdx)))
				(*args) = append((*args), strings.TrimSpace(*df.ptr))
				(*argIdx)++
			}
		}
	}
	// Per-link safety toggles
	if req.MalwareScan != nil {
		(*updates) = append((*updates), fmt.Sprintf("malware_scan_enabled = $%d", (*argIdx)))
		(*args) = append((*args), *req.MalwareScan)
		(*argIdx)++
	}
	if req.BotFilter != nil {
		(*updates) = append((*updates), fmt.Sprintf("bot_filter_enabled = $%d", (*argIdx)))
		(*args) = append((*args), *req.BotFilter)
		(*argIdx)++
	}
	// Preview media URLs: absolute http(s) only, as on create.
	for _, pm := range []struct {
		ptr   *string
		label string
	}{{req.Image, "Preview image"}, {req.Video, "Preview video"}} {
		if pm.ptr != nil {
			v, verr := validatePreviewMediaURL(pm.label, *pm.ptr)
			if verr != nil {
				errorResponse(w, verr.Error(), 400)
				return
			}
			*pm.ptr = v
		}
	}
	// Nullable string fields
	for _, nf := range []struct {
		ptr *string
		col string
	}{
		{req.Image, "image"}, {req.Video, "video"}, {req.ExpiredURL, "expired_url"},
		{req.Comments, "comments"}, {req.ExternalID, "external_id"},
		{req.UTMSource, "utm_source"}, {req.UTMMedium, "utm_medium"},
		{req.UTMCampaign, "utm_campaign"}, {req.UTMTerm, "utm_term"}, {req.UTMContent, "utm_content"},
	} {
		if nf.ptr != nil {
			if *nf.ptr == "" {
				(*updates) = append((*updates), nf.col+" = NULL")
			} else {
				(*updates) = append((*updates), fmt.Sprintf("%s = $%d", nf.col, (*argIdx)))
				(*args) = append((*args), *nf.ptr)
				(*argIdx)++
			}
		}
	}
	// Boolean fields
	for _, bf := range []struct {
		ptr *bool
		col string
	}{
		{req.Proxy, "proxy"}, {req.Rewrite, "rewrite"}, {req.DoIndex, "do_index"},
		{req.PublicStats, "public_stats"}, {req.TrackConversion, "track_conversion"}, {req.Archived, "archived"},
	} {
		if bf.ptr != nil {
			(*updates) = append((*updates), fmt.Sprintf("%s = $%d", bf.col, (*argIdx)))
			(*args) = append((*args), *bf.ptr)
			(*argIdx)++
		}
	}
	return true
}

// replaceLinkTags swaps the link's tags for the requested set.
func replaceLinkTags(w http.ResponseWriter, ctx context.Context, req patchLinkRequest, linkWorkspaceID *string, linkID string) (proceed bool) {
	if req.Tags != nil {
		if len(req.Tags) > MaxBulkTags {
			errorResponse(w, fmt.Sprintf("You can apply at most %d tags to a link", MaxBulkTags), http.StatusUnprocessableEntity)
			return
		}
		if linkWorkspaceID == nil {
			if len(req.Tags) > 0 {
				errorResponse(w, "Tags require the link to belong to a workspace", 400)
				return
			}
		} else {
			if _, err := db.Pool.Exec(ctx, `DELETE FROM link_tags WHERE link_id::text = $1`, linkID); err != nil {
				logger.Error("patch link: clear tags", zap.String("link_id", linkID), zap.Error(err))
				errorResponse(w, "Failed to update tags", 500)
				return
			}
			for _, tagName := range req.Tags {
				tagName = strings.TrimSpace(tagName)
				if tagName == "" {
					continue
				}
				// Find or create the tag in the link's own workspace.
				var tagID string
				err := db.Pool.QueryRow(ctx,
					`SELECT id::text FROM tags WHERE workspace_id::text = $1 AND name = $2`,
					*linkWorkspaceID, tagName).Scan(&tagID)
				if errors.Is(err, pgx.ErrNoRows) {
					if ierr := db.Pool.QueryRow(ctx,
						`INSERT INTO tags (workspace_id, name) VALUES ($1::uuid, $2)
						 ON CONFLICT (workspace_id, name) DO UPDATE SET name = EXCLUDED.name
						 RETURNING id::text`,
						*linkWorkspaceID, tagName).Scan(&tagID); ierr != nil {
						logger.Error("patch link: create tag", zap.String("tag", tagName), zap.Error(ierr))
						errorResponse(w, "Failed to update tags", 500)
						return
					}
				} else if err != nil {
					logger.Error("patch link: lookup tag", zap.String("tag", tagName), zap.Error(err))
					errorResponse(w, "Failed to update tags", 500)
					return
				}
				if _, err := db.Pool.Exec(ctx,
					`INSERT INTO link_tags (link_id, tag_id) VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`,
					linkID, tagID); err != nil {
					logger.Error("patch link: attach tag", zap.String("tag", tagName), zap.Error(err))
					errorResponse(w, "Failed to update tags", 500)
					return
				}
			}
		}
	}
	return true
}
