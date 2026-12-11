package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/notifprefs"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

func createLinkHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	// user_id is optional: anonymous users can shorten links too
	userID, _ := ctx.Value(auth.UserIDKey).(string)

	// Operator kill switches. These gate creation only: existing links keep
	// redirecting, because taking customer traffic down is never the right
	// response to an abuse wave.
	//
	// Two levels on purpose. The anonymous switch is the one to reach for first:
	// the public homepage shortener is where automated abuse arrives, and turning
	// it off costs signed-in customers nothing. The blanket pause is the bigger
	// hammer.
	if linkCreationPaused(ctx, w) {
		return
	}
	if userID == "" {
		if s := platformflags.Get(ctx, platformflags.KeyAnonymousShortenOff); s.Enabled {
			msg := strings.TrimSpace(s.Reason)
			if msg == "" {
				msg = "Anonymous link creation is temporarily disabled. Sign in to create links."
			}
			errorResponse(w, msg, http.StatusServiceUnavailable)
			return
		}
	}

	req, ok := decodeShortenRequest(w, r, ctx, userID)
	if !ok {
		return
	}
	// Per-link safety toggles default to enabled when the client omits them.
	malwareScanEnabled := req.MalwareScan == nil || *req.MalwareScan
	if !malwareScanEnabled {
		// Anonymous callers are forced back on; free plans get an upgrade prompt.
		if malwareScanEnabled, ok = enforceMalwareScanOptOut(ctx, w, userID); !ok {
			return
		}
	}
	botFilterEnabled := req.BotFilter == nil || *req.BotFilter
	// Workspace and scoped-resource authorization.
	//
	// Authorization happens whenever a workspace is named, and anonymous callers
	// may not name one at all. /api/shorten is mounted with OptionalAuth, and the
	// INSERT below resolves a NULL user_id to the workspace owner, so an
	// unauthenticated POST carrying someone else's workspaceId would otherwise
	// write a link into that workspace attributed to its owner.
	if req.WorkspaceID != "" {
		if userID == "" {
			errorResponse(w, "Sign in to create links in a workspace", 401)
			return
		}
		if !requireWorkspaceAccess(w, r, req.WorkspaceID, userID) {
			return
		}
	}
	// Anonymous callers get what the public shortener offers: a destination and an
	// optional alias. Every other setting below is plan-gated for signed-in users, but
	// the anonymous branch skipped those gates, so a crafted request created
	// password-protected, expiring, device- or geo-targeted, cloaked links for free,
	// and /api/links/claim then moved them into the caller's account. Those are also
	// the settings that hide a destination from anyone reviewing the link.
	if userID == "" && anonymousRequestUsesGatedSettings(&req) {
		errorResponse(w, "Sign in to use passwords, expiry, device or geo targeting, previews and the other link settings", 401)
		return
	}
	// domainId and folderId are checked, not trusted. An unvalidated domainId is
	// the more serious of the two: the redirect resolver keys on (alias,
	// domain_id), so an arbitrary id would let a caller publish a destination
	// under another tenant's verified custom domain.
	if !checkCreateDomain(w, ctx, req) {
		return
	}
	if !checkCreateFolder(w, ctx, req) {
		return
	}
	// Geo targeting is a higher-tier (intermediate+) feature. Gate creation that
	// includes geo rules so free/pro users can't set country-based routing.
	if len(req.GeoRules) > 0 && userID != "" {
		plan, _ := saas.GetUserPlan(ctx, userID)
		if !saas.HasFeature(plan, saas.FeatureGeoRouting) {
			saas.WriteUpgradeRequired(w, saas.FeatureGeoRouting, saas.UpgradeMessage(saas.FeatureGeoRouting, "Geo targeting"))
			return
		}
	}
	if cfg.EnableBotDetection && userID == "" && analytics.IsBotUA(r.UserAgent()) {
		ok, err := verifyCaptchaToken(ctx, req.CaptchaToken, getClientIP(r))
		if err != nil || !ok {
			errorResponse(w, "CAPTCHA verification is required for automated traffic", http.StatusTooManyRequests)
			return
		}
	}
	checked, ok := checkCreateRequest(w, ctx, &req, malwareScanEnabled)
	if !ok {
		return
	}
	subjectHash := subjectHashForRequest(r)
	targetHost := ""
	if parsedTarget, err := url.Parse(checked.target); err == nil {
		targetHost = strings.ToLower(parsedTarget.Hostname())
	}
	creatorFingerprint := ""
	if userID == "" {
		creatorFingerprint = getAnonymousFingerprint(w, r)
		if !checkAnonymousCreate(w, r, req.CaptchaToken, subjectHash, creatorFingerprint, targetHost) {
			return
		}
	} else if !checkPremiumCreate(w, ctx, userID, req, checked.password, checked.expiresAt) {
		return
	}
	quota, err := linkQuotaFor(ctx, userID, creatorFingerprint)
	if err != nil {
		logger.Error("check link quota", zap.Error(err))
		errorResponse(w, "Failed to validate link quota", 500)
		return
	}
	if quota.Exceeded {
		writeLinkQuotaExceeded(w, userID, quota)
		return
	}

	// Plan-based total link cap (e.g. free plan = 25 links). Unlike the daily
	// rate quota above, exhausting your plan's lifetime link allowance is an
	// upgrade trigger, so free users get the plan picker (upgrade_required)
	// instead of a generic 429. MaxLinksTotal <= 0 means unlimited.
	if !checkCreateQuota(w, ctx, userID) {
		return
	}
	var passwordHash any = nil
	if checked.password != "" {
		hashedPassword, hashErr := hashPasswordSecure(checked.password)
		if hashErr != nil {
			logger.Error("hash link password", zap.Error(hashErr))
			errorResponse(w, "Failed to secure link password", 500)
			return
		}
		passwordHash = hashedPassword
	}

	// Created from inside a campaign
	// Fill what the user left blank from the campaign: its UTMs and its default
	// domain. Values the user typed always win.
	req.CampaignID = strings.TrimSpace(req.CampaignID)
	if !applyCampaignDefaults(w, ctx, &req) {
		return
	}
	// Workspace UTM governance. Allow-lists and patterns apply to every link that
	// carries a UTM value; "required" is enforced only for campaigns, because a
	// quick one-off link has no campaign to be required of.
	if req.WorkspaceID != "" {
		if err := validateUTMValues(ctx, req.WorkspaceID, req.UTMSource, req.UTMMedium, req.UTMCampaign, false); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
	}

	workspaceID, domainID := nullIfEmpty(req.WorkspaceID), nullIfEmpty(req.DomainID)

	// Architecture: short_code is an internal, globally-unique identifier that is
	// never shown to users (it stays the stable key for analytics + internal
	// joins). `alias` is the user-facing slug that appears in the short URL and
	// is unique per (domain_id, alias), so every custom domain has its own
	// namespace. A custom code goes into `alias`; when none is supplied, the
	// alias mirrors the generated internal short_code.
	alias := req.CustomCode
	if !checkCustomAlias(w, ctx, alias, domainID, userID, req) {
		return
	}

	draft := linkDraft{
		req: req, userID: userID, fingerprint: creatorFingerprint,
		target: checked.target, expiresAt: checked.expiresAt,
		password: checked.password, passwordHash: passwordHash,
		malwareScan: malwareScanEnabled, botFilter: botFilterEnabled,
	}
	created, ok := insertLink(w, ctx, draft, alias)
	if !ok {
		return
	}

	applyExtendedLinkOptions(ctx, created.id, draft)

	attachNewLinkTags(ctx, req, workspaceID, created.id)

	// Geo rules (already validated and scanned above). An insert error fails the
	// request rather than leaving a link without its routing.
	if len(checked.geoRules) > 0 {
		if err := replaceGeoRules(ctx, created.id, checked.geoRules, false); err != nil {
			logger.Error("create link: insert geo rules", zap.String("linkId", created.id), zap.Error(err))
			errorResponse(w, "Link created, but saving its geo rules failed. Edit the link to add them again.", 500)
			return
		}
	}

	if userID == "" {
		if err := security.RecordLinkCreate(ctx, subjectHash, creatorFingerprint, targetHost); err != nil {
			logger.Warn("record anonymous link creation event", zap.Error(err))
		}
	}

	announceNewLink(ctx, r, draft, created)

	go scrapeLinkPreview(created.id, draft.target)

	// Created from inside a campaign: join it now, so the link is a member (and owns
	// its revenue there) from its first click rather than after a second step.
	campaignDiverts := false
	if req.CampaignID != "" {
		applyCampaignMembership(ctx, req.CampaignID, []string{created.id})
		campaignDiverts = campaignCanDivert(ctx, req.CampaignID)
	}
	primeNewLinkCache(ctx, draft, created, campaignDiverts)

	jsonResponse(w, ShortenResponse{
		ShortCode: created.shortCode,
		Alias:     created.alias,
		ShortURL:  shortURLWithDomain(ctx, req.DomainID, created.alias),
		ID:        created.id,
	}, 201)
}

// decodeShortenRequest reads a create request and tidies it: ids, codes and
// overrides trimmed, NUL bytes stripped from the free text, and the workspace
// taken from the token or the query string when the body leaves it out.
func decodeShortenRequest(w http.ResponseWriter, r *http.Request, ctx context.Context, userID string) (req ShortenRequest, ok bool) {
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return req, false
	}
	req.CaptchaToken = strings.TrimSpace(req.CaptchaToken)
	req.CustomCode = strings.TrimSpace(req.CustomCode)
	// Strip NUL bytes from free-text fields: Postgres text columns reject them
	// (\u0000), which otherwise surfaces as a 500 on insert.
	req.Title = strings.ReplaceAll(req.Title, "\x00", "")
	req.Description = strings.ReplaceAll(req.Description, "\x00", "")
	req.Comments = strings.ReplaceAll(req.Comments, "\x00", "")
	req.Title = strings.TrimSpace(req.Title)
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	// Fall back to the workspace from the auth context / query string when the
	// body omits it. The public API (v1) authenticates by token and injects the
	// token's workspace via context + ?workspace=, so without this fallback
	// API-created links would be orphaned (no workspace) and invisible in the UI.
	ctxWorkspace, _ := ctx.Value(auth.WorkspaceIDKey).(string)
	req.WorkspaceID = resolveWorkspaceID(
		req.WorkspaceID,
		ctxWorkspace,
		r.URL.Query().Get("workspace"),
		r.URL.Query().Get("workspaceId"),
		userID,
		func() string { return defaultWorkspaceForUser(ctx, userID) },
	)
	req.DomainID = strings.TrimSpace(req.DomainID)
	req.FolderID = strings.TrimSpace(req.FolderID)
	req.AndroidRedirect = strings.TrimSpace(req.AndroidRedirect)
	req.IOSRedirect = strings.TrimSpace(req.IOSRedirect)
	req.MacOSRedirect = strings.TrimSpace(req.MacOSRedirect)
	req.WindowsRedirect = strings.TrimSpace(req.WindowsRedirect)
	req.LinuxRedirect = strings.TrimSpace(req.LinuxRedirect)
	return req, true
}

// createChecks holds what checkCreateRequest worked out from a request.
type createChecks struct {
	target    string     // validated destination
	expiresAt *time.Time // nil = never expires
	geoRules  []geoRuleInput
	password  string // "" = no password
}

// checkCreateRequest validates and scans every destination a create request
// names (the main one, the device overrides, the expired URL and the geo
// rules), and checks its text fields, tags, preview media, expiry and password.
// It answers the request itself when one is wrong.
func checkCreateRequest(w http.ResponseWriter, ctx context.Context, req *ShortenRequest, malwareScan bool) (checked createChecks, ok bool) {
	if err := links.ValidateURL(req.URL); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	target, err := validateRedirectURLForCreate(ctx, req.URL)
	if err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}

	// Safe Browsing scan on link creation (skipped when the link opts out via
	// the per-link malware-scan toggle).
	if getEnvBool("SAFE_BROWSING_ENABLED", true) && malwareScan {
		if sbResult, _ := security.CheckURLSafety(ctx, target); sbResult.IsMalicious {
			logger.Warn("malicious URL blocked at creation",
				zap.String("url", target),
				zap.Strings("threats", sbResult.ThreatTypes))
			errorResponse(w, "This URL has been flagged as potentially dangerous and cannot be shortened", 400)
			return
		}
	}
	// Device overrides get the same validation and scanning as the destination above,
	// so they are not a way around either.
	if err := normalizeDeviceRedirects(ctx, target, malwareScan,
		deviceRedirectFields(&req.AndroidRedirect, &req.IOSRedirect, &req.MacOSRedirect,
			&req.WindowsRedirect, &req.LinuxRedirect)); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	if len(req.Title) > maxLinkTitleBytes {
		errorResponse(w, "Title must be 200 characters or less", 400)
		return
	}
	if err := checkLinkTextFields(linkTextFieldsFor(&req.Description, &req.Comments, &req.ExternalID,
		&req.UTMSource, &req.UTMMedium, &req.UTMCampaign, &req.UTMTerm, &req.UTMContent)...); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// Each tag is a lookup and up to two inserts; PATCH already caps the count.
	if len(req.Tags) > MaxBulkTags {
		errorResponse(w, fmt.Sprintf("You can apply at most %d tags to a link", MaxBulkTags), http.StatusUnprocessableEntity)
		return
	}
	if req.Image, err = validatePreviewMediaURL("Preview image", req.Image); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	if req.Video, err = validatePreviewMediaURL("Preview video", req.Video); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// An absolute expiresAt (RFC3339, must be in the future) wins over expiresInDays.
	expiresAt, err := resolveCreateExpiry(req.ExpiresAt, req.ExpiresInDays, time.Now())
	if err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// The post-expiry destination is a redirect target like any other: validate
	// and scan it exactly like the main destination.
	if req.ExpiredURL, err = validateExpiredURL(ctx, req.ExpiredURL, malwareScan); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// Geo rule destinations get the same validation and scanning as device
	// overrides; max 5 rules, one per country.
	geoInput := make([]geoRuleInput, 0, len(req.GeoRules))
	for _, g := range req.GeoRules {
		geoInput = append(geoInput, geoRuleInput{CountryCode: g.CountryCode, DestinationURL: g.DestinationURL})
	}
	geoRules, err := normalizeGeoRules(ctx, geoInput, malwareScan)
	if err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	// A blank or whitespace-only value means "no password". Anything else is
	// hashed exactly as supplied: leading and trailing spaces included, since
	// they are part of a secret the user chose. Only emptiness is decided on the
	// trimmed value.
	password := req.Password
	if strings.TrimSpace(password) == "" {
		password = ""
	}
	if password != "" {
		if err := validateLinkPassword(password); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
	}
	return createChecks{target: target, expiresAt: expiresAt, geoRules: geoRules, password: password}, true
}

// checkAnonymousCreate runs the abuse checks for a signed-out caller: an active
// ban, the risk assessment, and a CAPTCHA when the assessment asks for one.
func checkAnonymousCreate(w http.ResponseWriter, r *http.Request, captchaToken, subjectHash, fingerprint, targetHost string) (proceed bool) {
	ctx := r.Context()
	reason, expiresAt, banned, err := security.GetActiveBan(ctx, subjectHash)
	if err != nil {
		logger.Error("check abuse ban", zap.Error(err))
		errorResponse(w, "Failed to validate abuse protections", 500)
		return
	}
	if banned {
		errorResponse(w, fmt.Sprintf("Request temporarily blocked until %s: %s", expiresAt.UTC().Format(time.RFC3339), reason), http.StatusTooManyRequests)
		return
	}
	assessment, err := security.AssessAnonymousLinkCreation(ctx, subjectHash, fingerprint, targetHost)
	if err != nil {
		logger.Error("assess anonymous abuse", zap.Error(err))
		errorResponse(w, "Failed to validate abuse protections", 500)
		return
	}
	if assessment.Reject {
		_ = security.BanSubject(ctx, subjectHash, assessment.Reason, assessment.BanDuration)
		errorResponse(w, "Suspicious activity detected. Please try again later.", http.StatusTooManyRequests)
		return
	}
	if assessment.CaptchaRequired {
		ok, err := verifyCaptchaToken(ctx, captchaToken, getClientIP(r))
		if err != nil || !ok {
			// This is a CAPTCHA failure, not a quota one, so it gets its own message;
			// the quota message would tell people their daily limit was reached when
			// they still have links left.
			jsonResponse(w, map[string]any{
				"error": "Please complete the verification check and try again.",
				"code":  "captcha_required",
			}, http.StatusTooManyRequests)
			return
		}
	}
	return true
}

// checkPremiumCreate refuses the plan-gated settings a signed-in caller's plan
// does not include, with the upgrade prompt for the missing feature.
func checkPremiumCreate(w http.ResponseWriter, ctx context.Context, userID string, req ShortenRequest, password string, expiresAt *time.Time) (proceed bool) {
	// Authenticated user: gate premium link controls behind the plan. These are
	// Pro+ features; the free tier gets the upgrade prompt instead. All five device
	// overrides are listed, Linux included, the same as the edit path.
	wantsDevice := req.AndroidRedirect != "" || req.IOSRedirect != "" ||
		req.MacOSRedirect != "" || req.WindowsRedirect != "" || req.LinuxRedirect != ""
	// Same gates as PATCH: cloaking (proxy/rewrite), OG image/video previews,
	// expired-URL (part of expiration) and conversion tracking.
	createNeeds := premiumNeeds{
		Cloaking:   req.Proxy || req.Rewrite,
		Preview:    strings.TrimSpace(req.Image) != "" || strings.TrimSpace(req.Video) != "",
		Expiration: req.ExpiredURL != "",
		Conversion: req.TrackConversion,
	}
	if createNeeds.any() {
		plan, err := saas.GetUserPlan(ctx, userID)
		if err != nil {
			logger.Error("resolve user plan for premium link controls", zap.Error(err))
			errorResponse(w, "Failed to validate subscription plan", 500)
			return
		}
		if !writePremiumUpgrade(w, plan, createNeeds) {
			return
		}
	}
	if req.CustomCode != "" || password != "" || expiresAt != nil || wantsDevice {
		plan, err := saas.GetUserPlan(ctx, userID)
		if err != nil {
			logger.Error("resolve user plan for premium link controls", zap.Error(err))
			errorResponse(w, "Failed to validate subscription plan", 500)
			return
		}
		if req.CustomCode != "" && !saas.HasFeature(plan, saas.FeatureCustomAlias) {
			saas.WriteUpgradeRequired(w, saas.FeatureCustomAlias, "Custom aliases are available on the Pro plan.")
			return
		}
		if password != "" && !saas.HasFeature(plan, saas.FeaturePasswordProtection) {
			saas.WriteUpgradeRequired(w, saas.FeaturePasswordProtection, "Password-protected links are available on the Pro plan.")
			return
		}
		if expiresAt != nil && !saas.HasFeature(plan, saas.FeatureLinkExpiration) {
			saas.WriteUpgradeRequired(w, saas.FeatureLinkExpiration, "Link expiration is available on the Pro plan.")
			return
		}
		if wantsDevice && !saas.HasFeature(plan, saas.FeatureDeviceTargeting) {
			saas.WriteUpgradeRequired(w, saas.FeatureDeviceTargeting, "Device targeting & app deep links are available on the Pro plan.")
			return
		}
	}
	return true
}

// linkDraft is a create request that passed every check, with the values
// worked out from it.
type linkDraft struct {
	req          ShortenRequest
	userID       string
	fingerprint  string // anonymous creator's fingerprint
	target       string // validated destination
	expiresAt    *time.Time
	password     string // "" = no password
	passwordHash any    // nil = no password
	malwareScan  bool
	botFilter    bool
}

// createdLink identifies the row insertLink wrote.
type createdLink struct {
	id, shortCode, alias string
}

// insertLink inserts the draft under a fresh short_code, trying again with a
// new code on the rare short_code collision. An empty alias mirrors the
// short_code. It answers the request itself when the insert fails.
func insertLink(w http.ResponseWriter, ctx context.Context, d linkDraft, alias string) (created createdLink, ok bool) {
	var owner, fingerprint any
	if d.userID != "" {
		owner = d.userID
	} else if d.fingerprint != "" {
		fingerprint = d.fingerprint
	}
	var shortCode, id string
	var err error
	for attempt := 0; attempt < maxShortCodeRetries; attempt++ {
		shortCode, err = generateShortCode()
		if err != nil {
			logger.Error("failed to generate short code", zap.Error(err))
			errorResponse(w, "Failed to generate short code", 500)
			return
		}
		effectiveAlias := alias
		if effectiveAlias == "" {
			effectiveAlias = shortCode
		}

		dbCtx, cancel := db.WithTimeout(ctx)
		err = db.Pool.QueryRow(dbCtx,
			`INSERT INTO links (user_id,creator_fingerprint,short_code,alias,original_url,destination_url,title,expires_at,password_hash,workspace_id,domain_id,folder_id,android_redirect,ios_redirect,
			 description,image,video,expired_url,comments,external_id,proxy,rewrite,do_index,public_stats,track_conversion,archived,
			 utm_source,utm_medium,utm_campaign,utm_term,utm_content)
			 VALUES (COALESCE($1::uuid, (SELECT owner_id FROM workspaces WHERE id = $10::uuid)),$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,
			 $15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,
			 $27,$28,$29,$30,$31)
			 ON CONFLICT (short_code) DO NOTHING RETURNING id`,
			owner, fingerprint, shortCode, effectiveAlias, d.target, d.target, d.req.Title, d.expiresAt, d.passwordHash, nullIfEmpty(d.req.WorkspaceID), nullIfEmpty(d.req.DomainID), nullIfEmpty(d.req.FolderID), nullIfEmpty(d.req.AndroidRedirect), nullIfEmpty(d.req.IOSRedirect),
			nullIfEmpty(d.req.Description), nullIfEmpty(d.req.Image), nullIfEmpty(d.req.Video), nullIfEmpty(d.req.ExpiredURL), nullIfEmpty(d.req.Comments), nullIfEmpty(d.req.ExternalID), d.req.Proxy, d.req.Rewrite, d.req.DoIndex, d.req.PublicStats, d.req.TrackConversion, d.req.Archived,
			nullIfEmpty(d.req.UTMSource), nullIfEmpty(d.req.UTMMedium), nullIfEmpty(d.req.UTMCampaign), nullIfEmpty(d.req.UTMTerm), nullIfEmpty(d.req.UTMContent)).Scan(&id)
		cancel()

		if err == nil && id != "" {
			alias = effectiveAlias
			break
		}

		// Duplicate (domain_id, alias) -> the user-facing slug is taken in this
		// domain's namespace. Not a short_code collision, so don't retry.
		if isUniqueViolation(err) {
			if d.req.CustomCode != "" {
				errorResponse(w, "This custom code is already taken", 409)
			} else {
				errorResponse(w, "Alias already taken, please try again", 409)
			}
			return
		}

		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			if isDailyQuotaExceededError(err) {
				// A DB-level trigger beat us to it. Re-read the status so the
				// client still gets numbers rather than a bare message.
				if q, qErr := linkQuotaFor(ctx, d.userID, d.fingerprint); qErr == nil {
					writeLinkQuotaExceeded(w, d.userID, q)
				} else {
					errorResponse(w, linkQuotaExceededMessage(d.userID), http.StatusTooManyRequests)
				}
				return
			}
			logger.Error("create link", zap.Error(err), zap.Int("attempt", attempt))
			errorResponse(w, "Failed to create link", 500)
			return
		}

		// short_code collision (ErrNoRows / no row): retry with a new code.
		logger.Debug("short code collision, retrying",
			zap.String("code", shortCode),
			zap.Int("attempt", attempt))
		id = "" // Reset for next iteration
	}

	if id == "" {
		logger.Error("exhausted short code generation retries")
		errorResponse(w, "Failed to generate unique short code, please try again", 500)
		return
	}
	return createdLink{id: id, shortCode: shortCode, alias: alias}, true
}

// applyExtendedLinkOptions writes the desktop-OS overrides and the safety
// switches in a follow-up UPDATE rather than in the INSERT, and touches the row
// only when one of them differs from its default. The safety switches default
// to true in the schema.
func applyExtendedLinkOptions(ctx context.Context, id string, d linkDraft) {
	if d.req.MacOSRedirect != "" || d.req.WindowsRedirect != "" || d.req.LinuxRedirect != "" || !d.malwareScan || !d.botFilter {
		dbCtx, cancel := db.WithTimeout(ctx)
		_, err := db.Pool.Exec(dbCtx,
			`UPDATE links SET
				macos_redirect       = NULLIF($2,''),
				windows_redirect     = NULLIF($3,''),
				linux_redirect       = NULLIF($4,''),
				malware_scan_enabled = $5,
				bot_filter_enabled   = $6
			 WHERE id = $1`,
			id, d.req.MacOSRedirect, d.req.WindowsRedirect, d.req.LinuxRedirect, d.malwareScan, d.botFilter)
		cancel()
		if err != nil {
			logger.Warn("apply extended link options", zap.Error(err), zap.String("linkId", id))
		}
	}
}

// announceNewLink fires the link.created workflow trigger and webhook event,
// notifies the members who asked for it, and records the audit and activity
// entries. A personal link has no workspace to tell.
func announceNewLink(ctx context.Context, r *http.Request, d linkDraft, created createdLink) {
	if d.req.WorkspaceID == "" {
		return
	}
	wsID := d.req.WorkspaceID
	eventData := map[string]any{
		"linkId": created.id, "shortCode": created.shortCode, "alias": created.alias, "url": d.target,
		"shortUrl": shortURLWithDomain(ctx, d.req.DomainID, created.alias),
	}
	go events.Dispatch(wsID, "link.created", eventData)

	// In-app notification for members who have the Link Created toggle on.
	// User-facing text shows the alias (the slug in the short URL), never the
	// internal short_code.
	go notifprefs.NotifyWorkspace(context.Background(), wsID, "linkCreated", "link_created",
		"Link created", fmt.Sprintf("New short link /%s created", created.alias), "/links")

	auditlog.Record(ctx, auditlog.RecordParams{
		WorkspaceID:  wsID,
		UserID:       d.userID,
		Action:       "link.created",
		ResourceType: "link",
		ResourceID:   created.id,
		Description:  fmt.Sprintf("Created link /%s → %s", created.alias, d.target),
		IPAddress:    getClientIP(r),
		UserAgent:    r.UserAgent(),
	})
	recordActivity(ctx, wsID, d.userID, "link.created", fmt.Sprintf("Created /%s", created.alias), d.target)
}

// scrapeLinkPreview fills a new link's Open Graph title, image and description
// from its destination. It runs in the background with its own deadline.
func scrapeLinkPreview(linkID, destURL string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	meta := scrapeOGMetadata(ctx, destURL)
	db.Pool.Exec(ctx,
		`UPDATE links SET
			og_title = COALESCE(NULLIF($2,''), og_title),
			og_image = COALESCE(NULLIF($3,''), og_image),
			og_description = COALESCE(NULLIF($4,''), og_description)
		WHERE id = $1`,
		linkID, meta.Title, meta.Image, meta.Description,
	)
}

// primeNewLinkCache writes a new link to the redirect cache, so its first click
// takes the fast path, or evicts a stale entry for its alias.
//
// The destination is not cached for a link with conditional routing (device,
// geo), a per-link safety opt-out, or a campaign that can divert its traffic:
// the fast path would serve the destination and bypass routing or scanning on
// the first click.
func primeNewLinkCache(ctx context.Context, d linkDraft, created createdLink, campaignDiverts bool) {
	hasConditionalRouting := d.req.AndroidRedirect != "" || d.req.IOSRedirect != "" ||
		d.req.MacOSRedirect != "" || d.req.WindowsRedirect != "" || d.req.LinuxRedirect != "" ||
		len(d.req.GeoRules) > 0 || !d.malwareScan || !d.botFilter ||
		campaignDiverts
	linkHost := domainHostByID(ctx, d.req.DomainID)
	// A link attached to a custom domain that isn't verified yet can't resolve,
	// and caching it under the platform namespace (linkHost == "") would poison
	// platform lookups for the same alias. Skip cache priming in that case: the
	// cache is populated on the first successful redirect after verification.
	if d.req.DomainID != "" && linkHost == "" {
		return
	}
	linkCacheKey := redirectCacheKey(linkHost, created.alias)
	if d.password != "" || d.expiresAt != nil || hasConditionalRouting {
		evictRedirectCache(linkCacheKey)
		return
	}
	// The UTMs go into the cached value: a cache hit is served without any DB
	// read, so a cache entry without them would serve every click untagged.
	writeRedirectCache(linkCacheKey, created.shortCode, applyLinkUTMs(d.target, linkUTM{
		Source: d.req.UTMSource, Medium: d.req.UTMMedium, Campaign: d.req.UTMCampaign,
		Term: d.req.UTMTerm, Content: d.req.UTMContent,
	}))
}

// checkCreateDomain refuses a domain the caller's workspace does not own.
func checkCreateDomain(w http.ResponseWriter, ctx context.Context, req ShortenRequest) (proceed bool) {
	if req.DomainID != "" {
		if req.WorkspaceID == "" {
			errorResponse(w, "A workspace is required when specifying a domain", 400)
			return
		}
		ok, err := domainInWorkspace(ctx, req.DomainID, req.WorkspaceID)
		if err != nil {
			logger.Error("validate link domain", zap.Error(err))
			errorResponse(w, "Failed to validate domain", 500)
			return
		}
		if !ok {
			errorResponse(w, "Domain not found in this workspace", 404)
			return
		}
	}
	return true
}

// checkCreateFolder refuses a folder outside the caller's workspace.
func checkCreateFolder(w http.ResponseWriter, ctx context.Context, req ShortenRequest) (proceed bool) {
	if req.FolderID != "" {
		if req.WorkspaceID == "" {
			errorResponse(w, "A workspace is required when specifying a folder", 400)
			return
		}
		ok, err := folderInWorkspace(ctx, req.FolderID, req.WorkspaceID)
		if err != nil {
			logger.Error("validate link folder", zap.Error(err))
			errorResponse(w, "Failed to validate folder", 500)
			return
		}
		if !ok {
			errorResponse(w, "Folder not found in this workspace", 404)
			return
		}
	}
	return true
}

// checkCreateQuota refuses a link over the plan's link allowance.
func checkCreateQuota(w http.ResponseWriter, ctx context.Context, userID string) (proceed bool) {
	if userID != "" {
		capPlan, planErr := saas.GetUserPlan(ctx, userID)
		if planErr != nil {
			logger.Error("resolve user plan for link cap", zap.Error(planErr))
			errorResponse(w, "Failed to validate subscription plan", 500)
			return
		}
		if capPlan.MaxLinksTotal > 0 {
			var totalLinks int
			cntCtx, cancelCnt := db.WithTimeout(ctx)
			cntErr := db.Pool.QueryRow(cntCtx,
				`SELECT COUNT(*) FROM links WHERE user_id = $1 AND deleted_at IS NULL`,
				userID).Scan(&totalLinks)
			cancelCnt()
			if cntErr != nil {
				logger.Error("count user links for cap", zap.Error(cntErr))
				errorResponse(w, "Failed to validate link quota", 500)
				return
			}
			if totalLinks >= capPlan.MaxLinksTotal {
				saas.WriteUpgradeRequired(w, "unlimited_links",
					fmt.Sprintf("You've reached the %d-link limit on the free plan. Upgrade for unlimited links.", capPlan.MaxLinksTotal))
				return
			}
		}
	}
	return true
}

// applyCampaignDefaults fills UTM fields from the link's campaign.
func applyCampaignDefaults(w http.ResponseWriter, ctx context.Context, req *ShortenRequest) (proceed bool) {
	if req.CampaignID != "" {
		if req.WorkspaceID == "" {
			errorResponse(w, "A workspace is required to create a link in a campaign", 400)
			return
		}
		defaults, derr := loadCampaignLinkDefaults(ctx, req.CampaignID, req.WorkspaceID)
		if derr != nil {
			errorResponse(w, "Campaign not found in this workspace", 404)
			return
		}
		if req.UTMSource == "" {
			req.UTMSource = defaults.UTMSource
		}
		if req.UTMMedium == "" {
			req.UTMMedium = defaults.UTMMedium
		}
		if req.UTMCampaign == "" {
			req.UTMCampaign = defaults.UTMCampaign
		}
		if req.DomainID == "" && defaults.DomainID != "" {
			req.DomainID = defaults.DomainID
		}
	}
	return true
}

// checkCustomAlias validates a requested alias and checks it is free.
func checkCustomAlias(w http.ResponseWriter, ctx context.Context, alias string, domainID any, userID string, req ShortenRequest) (proceed bool) {
	if alias != "" {
		// domainID empty means the platform domain, where the app's own pages live and
		// therefore where reserved segments apply.
		if err := validateAlias(alias, domainID == nil); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
		// A platform alias stays reserved for its previous owner for a while after
		// that link is deleted, so nobody else picks up its printed QR codes and old
		// emails. Same answer as a live collision, so it reveals nothing.
		if domainID == nil {
			reserved, cerr := links.PlatformAliasInCooldown(ctx, alias, userID, req.WorkspaceID)
			if cerr != nil {
				logger.Error("check alias cool-down", zap.Error(cerr))
				errorResponse(w, "Failed to validate custom code", 500)
				return
			}
			if reserved {
				errorResponse(w, "This custom code is already taken", 409)
				return
			}
		}
	}
	return true
}

// attachNewLinkTags links the request's tags to the new link.
func attachNewLinkTags(ctx context.Context, req ShortenRequest, workspaceID any, id string) {
	if len(req.Tags) > 0 && workspaceID != nil {
		dbCtx, cancel := db.WithTimeout(ctx)
		for _, tagName := range req.Tags {
			tagName = strings.TrimSpace(tagName)
			if tagName == "" {
				continue
			}
			var tagID string
			err := db.Pool.QueryRow(dbCtx, `SELECT id::text FROM tags WHERE workspace_id = $1 AND name = $2`, workspaceID, tagName).Scan(&tagID)
			if err != nil {
				_ = db.Pool.QueryRow(dbCtx, `INSERT INTO tags (workspace_id, name) VALUES ($1, $2) RETURNING id::text`, workspaceID, tagName).Scan(&tagID)
			}
			if tagID != "" {
				_, _ = db.Pool.Exec(dbCtx, `INSERT INTO link_tags (link_id, tag_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, tagID)
			}
		}
		cancel()
	}
}
