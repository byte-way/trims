package app

import (
	"context"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

func ensureAnalyticsSessionCookie(w http.ResponseWriter, r *http.Request) {
	if r == nil {
		return
	}
	if _, err := r.Cookie("trims_sid"); err == nil {
		return
	}
	value := analytics.NewSessionCookieValue()
	http.SetCookie(w, &http.Cookie{
		Name:     "trims_sid",
		Value:    value,
		Path:     "/",
		MaxAge:   90 * 24 * 60 * 60,
		HttpOnly: true,
		Secure:   cfg.ForceHTTPS,
		SameSite: http.SameSiteLaxMode,
	})
}

// serveLinkNotFound answers a request for a short code that does not exist.
//
// It answers 404 in place. A redirect to the frontend's /link/not-found would be fine
// for a browser and wrong for everything else: a client that does not follow redirects
// would see only the 302 and conclude the site has no real 404, and agent crawlers
// judge a site on that first response.
//
// Answering here also keeps the visitor on <host>/<code> (the edge proxies short
// links, so there is no reason to move them to a second URL), saves a round trip, and
// leaves no destination that the edge could re-classify as a short code.
//
// Custom domains keep a neutral, unbranded body: showing a customer's visitor our
// marketing would leak our branding into their namespace. Their own not_found_url is
// honoured before this is reached.
func serveLinkNotFound(w http.ResponseWriter, r *http.Request, domainID, alias string) {
	// The alias is attacker-supplied. Bound it before it is echoed, and drop anything
	// that is not alias-shaped rather than reflecting arbitrary bytes into the page.
	echo := alias
	if len(echo) > 64 || !aliasEchoSafe(echo) {
		echo = ""
	}
	renderLinkNotFound(w, r, echo, domainID == "")
}

// aliasEchoSafe reports whether an alias is safe to echo back verbatim.
//
// html/template escapes it regardless, so this is not the XSS boundary: it is about
// not reflecting junk. It also keeps the markdown representation accurate, where a code
// span offers no escaping at all.
func aliasEchoSafe(alias string) bool {
	if alias == "" {
		return false
	}
	for _, c := range alias {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// serveDomainNotFoundURL redirects to a custom domain's configured not_found_url.
//
// Reports whether it answered. Two paths need it, an unmatched alias and the root of a
// customer domain with no bio page attached, and a customer who configured a landing page
// for unknown URLs means it for both.
//
// domainID must be the verified custom domain the request resolved to
// (resolveRedirectDomain), never a raw host, which includes the visitor-supplied __d
// hint. Anyone can add an unverified domain on any plan, so a lookup by host would let a
// free account register the platform's own hostname and redirect every unknown short link
// to a site of its choosing, or turn <host>/x?__d=<name> into an open redirect.
func serveDomainNotFoundURL(w http.ResponseWriter, r *http.Request, domainID string) bool {
	if db.Pool == nil || strings.TrimSpace(domainID) == "" {
		return false
	}
	dctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	var notFoundURL *string
	_ = db.Pool.QueryRow(dctx,
		`SELECT not_found_url FROM domains WHERE id = $1::uuid AND verified = true AND deleted_at IS NULL`, domainID).
		Scan(&notFoundURL)
	return redirectToStoredFallback(w, r, notFoundURL, true, zap.String("domain_id", domainID), zap.String("field", "not_found_url"))
}

// redirectToStoredFallback sends the visitor to a stored fallback destination (a link's
// or domain's expired URL, a domain's not-found URL) when one is set and still passes
// validateRedirectURL. Reports whether it answered.
//
// These values are validated when they are saved, but rows written before that rule
// existed were stored verbatim, and http.Redirect would emit any string (a javascript:
// or data: value, or a relative path) as the Location and in its HTML body. Checking
// again here keeps every exit from the resolver to an http(s) URL with a public host.
//
// scan is whether the malicious-URL check applies: the link's own setting for its
// expired URL, always for domain-level fallbacks (those are always scanned on save).
// fields identify the row in the log line when a stored value is refused.
func redirectToStoredFallback(w http.ResponseWriter, r *http.Request, raw *string, scan bool, fields ...zap.Field) bool {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return false
	}
	target, err := validateRedirectURL(strings.TrimSpace(*raw))
	if err != nil {
		zap.L().Warn("stored fallback URL failed validation; not redirecting",
			append(fields, zap.String("url", *raw), zap.Error(err))...)
		return false
	}
	// Scanned on save, and checked again here like every other destination, so a
	// fallback that has since been flagged stops being served.
	if scan {
		if sb, _ := security.CheckURLSafety(r.Context(), target); sb.IsMalicious {
			zap.L().Warn("stored fallback URL is flagged; not redirecting",
				append(fields, zap.String("url", target), zap.Strings("threats", sb.ThreatTypes))...)
			return false
		}
	}
	http.Redirect(w, r, target, http.StatusFound)
	return true
}

func fastRedirect(w http.ResponseWriter, r *http.Request, originalURL string) {
	// Hand the click id to the destination.
	//
	// This is the one line that makes conversion attribution possible. Customers,
	// leads, sales, campaign revenue and ad-platform delivery all depend on the
	// visitor arriving at the destination carrying an identifier that TRIMS can
	// later recognise. Without it a conversion can be recorded but never traced to
	// the click, link or campaign that produced it.
	//
	// Here, in the single shared emit point, rather than in each of the
	// thirteen branches that call it.
	//
	// AppendClickID is written to fail open: an unparseable destination, a
	// non-http(s) scheme, or an id that was never minted all return the URL
	// unchanged. A missing parameter costs a reporting row; a broken Location header
	// costs the redirect, which is the product.
	//
	// Applied before validation below so the parsed value is what gets
	// sent, and the scheme/host checks run against the final string.
	originalURL = analytics.AppendClickID(originalURL, analytics.ClickIDFromRequest(r))

	// The link's UTM fields, applied to whichever destination this request resolved
	// to. Done here for the same reason as the click id: thirteen branches end in this
	// function. Keys already present on the destination win, so an explicitly tagged
	// URL is never rewritten.
	originalURL = applyLinkUTMs(originalURL, linkUTMFromContext(r.Context()))

	// The URL was validated at creation time (validateRedirectURLForCreate).
	// We do a lightweight scheme+host check here rather than a full DNS
	// re-resolution on every redirect hit to keep the hot path fast.
	// Full DNS re-validation only runs when the URL is not in the Redis cache
	// (i.e. on DB lookup, which already calls validateRedirectURLWithOptions).
	parsed, err := url.Parse(originalURL)
	if err != nil {
		logger.Error("invalid redirect URL (parse)", zap.String("url", originalURL), zap.Error(err))
		errorResponse(w, "Invalid redirect URL", http.StatusBadRequest)
		return
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		logger.Error("invalid redirect URL (scheme)", zap.String("url", originalURL))
		errorResponse(w, "Invalid redirect URL", http.StatusBadRequest)
		return
	}
	if parsed.Host == "" {
		logger.Error("invalid redirect URL (no host)", zap.String("url", originalURL))
		errorResponse(w, "Invalid redirect URL", http.StatusBadRequest)
		return
	}

	// Set no-cache headers so browsers do not cache redirects (links can change at any time).
	w.Header().Set("Location", originalURL)
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, proxy-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Redirect-By", "trims")
	w.WriteHeader(http.StatusFound)
}

// linkRotationNextSQL advances a link's rotation cursor and returns the destination
// whose turn it is, in one statement.
//
// Shape notes, all required:
//
//   - The UPDATE lives in a data-modifying CTE so the read and the increment cannot
//     be interleaved by a concurrent redirect. Split into SELECT-then-UPDATE, two
//     simultaneous visitors would read the same cursor and get the same URL.
//   - ORDER BY position, id matches the order the rotation endpoint writes and the
//     order the dashboard lists, so "the first URL" means one thing everywhere. The
//     id tiebreak keeps it deterministic if two rows share a position.
//   - EXISTS (SELECT 1 FROM urls) stops the cursor advancing for a link that has
//     rotation on but nothing configured.
//   - The modulo is only reached once a row survives the join, so an empty urls CTE
//     cannot produce a division by zero. The empty case and the unknown-code case
//     both return zero rows and leave the cursor alone.
//   - An ever-increasing cursor with a modulo means adding or removing URLs just
//     changes the cycle from that point, with no index to migrate.
//
// Parameters: $1 short_code.
const linkRotationNextSQL = `
WITH link AS (
	SELECT id FROM links WHERE short_code = $1 AND deleted_at IS NULL
), urls AS (
	SELECT destination_url, ROW_NUMBER() OVER (ORDER BY position, id) - 1 AS idx
	FROM link_rotation_urls
	WHERE link_id = (SELECT id FROM link)
), bumped AS (
	UPDATE links
	SET rotation_cursor = rotation_cursor + 1
	WHERE id = (SELECT id FROM link) AND EXISTS (SELECT 1 FROM urls)
	RETURNING rotation_cursor - 1 AS cursor
)
SELECT u.destination_url
FROM urls u, bumped b
WHERE u.idx = b.cursor % (SELECT COUNT(*) FROM urls)`

// nextRotationURL advances a link's round-robin cursor and returns the destination
// whose turn it is. Reports false when the link has no rotation URLs, so the caller
// can fall back to the link's own destination rather than dead-ending.
//
// The cursor is advanced and read in one statement. Doing it as a SELECT followed by
// an UPDATE would let concurrent redirects read the same cursor and hand out the
// same URL, which is the property round-robin is supposed to provide.
// links.click_count is unusable for this for the same reason: it is incremented
// asynchronously through the write queue.
//
// A modulo on an ever-increasing counter also means adding or removing URLs
// changes the cycle from that point on, with no reindexing and no stored position to
// keep consistent with the list.
func nextRotationURL(ctx context.Context, code string) (string, bool) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var dest string
	err := db.Pool.QueryRow(dbCtx, linkRotationNextSQL, code).Scan(&dest)
	if err != nil {
		// pgx.ErrNoRows here means "rotation is on but there are no URLs", which is a
		// normal configuration state, not a fault worth logging on the hot path.
		if !errors.Is(err, pgx.ErrNoRows) {
			logger.Warn("resolve rotation url", zap.String("code", code), zap.Error(err))
		}
		return "", false
	}
	if strings.TrimSpace(dest) == "" {
		return "", false
	}
	return dest, true
}

// abVariant is one arm of a link's A/B split.
type abVariant struct {
	ID             string
	DestinationURL string
	Weight         int
}

// selectABVariant selects a variant based on IP hash for consistent user assignment
func selectABVariant(variants []abVariant, ipHash string) abVariant {
	if len(variants) == 0 {
		return abVariant{}
	}

	// Hash the IP to get a consistent bucket 0-99
	h := fnv.New32a()
	h.Write([]byte(ipHash))
	bucket := int(h.Sum32() % 100)

	// Select variant based on cumulative weight
	cumulative := 0
	for _, v := range variants {
		cumulative += v.Weight
		if bucket < cumulative {
			return v
		}
	}
	return variants[len(variants)-1]
}

func redirectHandler(w http.ResponseWriter, r *http.Request) {
	// The path segment is the user-facing alias, not the internal short_code.
	alias := strings.TrimPrefix(r.URL.Path, "/")

	r, alias = qrScanPath(r, alias)

	// Secondary QR signals for codes not encoded with /q/: an explicit ?qr=1, or a
	// known scanner app's User-Agent. See internal/analytics/qrsignal.go for why
	// "empty referrer on mobile" is not one of them. The flag is
	// stripped so it never reaches the destination.
	if analytics.ChannelFromRequest(r) != analytics.ChannelQR && alias != "" {
		if analytics.HasQRParam(r.URL.Query()) || analytics.IsQRScannerUA(r.UserAgent()) {
			r = r.WithContext(analytics.WithChannel(r.Context(), analytics.ChannelQR))
		}
	}
	if stripped, removed := analytics.StripQRParam(r.URL.RawQuery); removed {
		r.URL.RawQuery = stripped
	}

	if !serveRootPath(w, r, alias) {
		return
	}
	ensureAnalyticsSessionCookie(w, r)
	// Fast prefix checks: no allocation
	if len(alias) >= 4 && (alias[:4] == "api/" || (len(alias) >= 7 && alias[:7] == "assets/")) {
		http.NotFound(w, r)
		return
	}
	if isSPARoute(alias) {
		serveIndex(w, r)
		return
	}

	// After the SPA and asset checks, so dashboard navigations and static files
	// mint no click ids, and before the cache, so a cached redirect is attributed
	// like an uncached one.
	r = withAttribution(r)

	ctx := r.Context()

	// Resolve which domain namespace this request belongs to. Platform traffic
	// (the configured BASE_URL host or any unknown host) resolves to the default
	// namespace where links have domain_id is null; a verified custom domain
	// resolves to its own namespace so identical aliases never collide.
	host := stripHostPort(r.Host)
	// When a short link is served through the marketing frontend on a custom
	// domain (Cloudflare Pages -> app/[code] -> this backend), the bounce to
	// api.trims.app loses the original custom-domain Host. The frontend forwards
	// it as the "__d" hint so we can still resolve the correct per-domain
	// namespace. It only selects which verified domain namespace to look up (all
	// short links are public redirects), so honoring it has no security impact.
	if d := stripHostPort(r.URL.Query().Get("__d")); d != "" {
		host = d
	}
	domainID, domainHost := resolveRedirectDomain(ctx, host)
	cacheKey := redirectCacheKey(domainHost, alias)

	// Fast path: Redis cache hit -> instant 301
	// Note: password-protected links are never stored in the redirect cache
	// (see below), so a cache hit here always means the link is unprotected.
	if !serveCachedRedirect(w, r, ctx, cacheKey, alias) {
		return
	}

	// Cache miss: check for negative cache (known 404)
	if isNegativeCached(ctx, cacheKey) {
		serveLinkNotFound(w, r, domainID, alias)
		return
	}

	// If DB isn't initialized (e.g. tests, early startup), fall back to SPA.
	if db.Pool == nil {
		serveIndex(w, r)
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	link, err := loadRedirectLink(dbCtx, alias, domainID)
	if err == nil {
		// Every destination this request can reach (main, device, geo, A/B, rotation,
		// rules) leaves through fastRedirect, which reads the UTMs from the context.
		// The main destination is also stamped here, so the value written to the
		// redirect cache carries them and a cache hit serves the same URL.
		r = r.WithContext(withLinkUTM(r.Context(), link.utm))
		link.url = applyLinkUTMs(link.url, link.utm)
	}
	if !serveUnknownAlias(w, r, err, domainID, alias, domainHost) {
		return
	}
	if err != nil {
		logger.Error("redirect DB error", zap.Error(err))
		// Visitors get an HTML page, never a JSON error body. 503: the link may
		// be fine, the lookup failed.
		renderLinkUnavailablePage(w)
		return
	}
	if link.expiresAt != nil && time.Now().After(*link.expiresAt) {
		serveExpiredLink(w, r, dbCtx, &link, domainID)
		return
	}
	if !servePasswordGate(w, r, link.passwordHash, cacheKey, alias) {
		return
	}

	// Inactive campaign. A paused, ended or not-yet-started campaign whose owner
	// chose "send to a fallback URL" diverts every one of its links, ahead of device
	// and geo routing: those describe where an active campaign's traffic goes. The
	// click is still recorded, because it happened, and hiding it would make a
	// paused campaign look like it had stopped being clicked.
	if target, ok := link.camp.fallbackTarget(time.Now()); ok {
		serveDeviceRedirect(w, r, ctx, link.code, target, link.malwareScan, link.botFilter)
		return
	}

	// Device routing. This branch and every one below leave through
	// serveDeviceRedirect, which applies the same per-click Safe Browsing re-check
	// as the main destination.
	if dest := link.deviceDestination(r.Header.Get("User-Agent")); dest != "" {
		serveDeviceRedirect(w, r, ctx, link.code, dest, link.malwareScan, link.botFilter)
		return
	}

	countryCode := visitorCountry(ctx, r)
	if dest := geoDestination(ctx, link.code, countryCode); dest != "" {
		serveDeviceRedirect(w, r, ctx, link.code, dest, link.malwareScan, link.botFilter)
		return
	}

	if link.abEnabled {
		if dest := abDestination(ctx, r, link.code); dest != "" {
			serveDeviceRedirect(w, r, ctx, link.code, dest, link.malwareScan, link.botFilter)
			return
		}
	}

	// Link rotation (round-robin), from links.rotation_enabled and the ordered rows
	// in link_rotation_urls (POST /api/links/:id/rotation).
	//
	// Placed after A/B on purpose: an explicitly weighted split is a stronger
	// statement of intent than round-robin, so if a link somehow has both, the
	// weights win.
	if link.rotationEnabled {
		if dest, ok := nextRotationURL(ctx, link.code); ok {
			serveDeviceRedirect(w, r, ctx, link.code, dest, link.malwareScan, link.botFilter)
			return
		}
		// Falling through is deliberate: rotation switched on with no URLs left
		// (or a failed read) must still send the visitor somewhere, and the link's
		// own destination is the safe answer.
	}

	if dest := ruleDestination(ctx, r, link.code, countryCode); dest != "" {
		serveDeviceRedirect(w, r, ctx, link.code, dest, link.malwareScan, link.botFilter)
		return
	}

	cacheRedirect(ctx, &link, cacheKey)

	// Safe Browsing re-check on every redirect (skipped when the link opts out
	// via the per-link malware-scan toggle).
	if link.malwareScan {
		if sbResult, _ := security.CheckURLSafety(ctx, link.url); sbResult.IsMalicious {
			_ = security.FlagLinkMalicious(ctx, link.code, strings.Join(sbResult.ThreatTypes, ","))
			http.Redirect(w, r, warningPageURL(link.code, link.url, sbResult.ThreatTypes), http.StatusFound)
			return
		}
	}

	enqueueAnalyticsWithSecurity(link.code, r, link.botFilter)
	fastRedirect(w, r, link.url)
}

// serveExpiredLink sends a click on an expired link to the link's expired_url,
// else to the expired_url of the verified custom domain it lives on, else to the
// expired page.
func serveExpiredLink(w http.ResponseWriter, r *http.Request, ctx context.Context, link *redirectLink, domainID string) {
	// Redirect to the link's expired_url if set
	if redirectToStoredFallback(w, r, link.expiredURL, link.malwareScan, zap.String("code", link.code), zap.String("field", "expired_url")) {
		return
	}
	// Fall back to the domain-level expired_url, for the verified custom domain this
	// link lives on only. This was looked up by the request host with no verified
	// check, so a workspace that registered the platform's hostname (unverified)
	// decided where every expired platform link went. See serveDomainNotFoundURL.
	if domainID != "" {
		var domainExpiredURL *string
		_ = db.Pool.QueryRow(ctx,
			`SELECT expired_url FROM domains WHERE id = $1::uuid AND verified = true AND deleted_at IS NULL`, domainID).
			Scan(&domainExpiredURL)
		if redirectToStoredFallback(w, r, domainExpiredURL, true, zap.String("domain_id", domainID), zap.String("field", "domain expired_url")) {
			return
		}
	}
	renderLinkExpiredPage(w)
}

// visitorCountry is the visitor's country code from Cloudflare's CF-IPCountry
// header, or from the client IP when the header is missing.
func visitorCountry(ctx context.Context, r *http.Request) string {
	if cc := r.Header.Get("CF-IPCountry"); cc != "" {
		return cc
	}
	return getCountryFromIP(ctx, getClientIP(r))
}

// geoDestination returns the link's geo rule destination for a country, or ""
// when it has none. A match is cached in Redis per link and country.
func geoDestination(ctx context.Context, code, countryCode string) string {
	if countryCode == "" {
		return ""
	}
	cc := strings.ToUpper(countryCode)
	cacheKey := "geo:" + code + ":" + cc
	if dest, _ := cache.GetRedirect(ctx, cacheKey); dest != "" {
		return dest
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var dest string
	err := db.Pool.QueryRow(dbCtx,
		`SELECT destination_url FROM link_geo_rules WHERE link_id = (SELECT id FROM links WHERE short_code = $1) AND country_code = $2`,
		code, cc).Scan(&dest)
	if err == nil && dest != "" {
		_ = cache.SetRedirect(ctx, cacheKey, dest)
	}
	return dest
}

// abDestination picks the visitor's A/B variant and counts the click for it. It
// returns "" when the link has no variants or they cannot be read.
func abDestination(ctx context.Context, r *http.Request, code string) string {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	// ORDER BY is not cosmetic here. selectABVariant assigns by walking this slice
	// and accumulating weights, so the ORDER decides which visitor gets which
	// variant. Without it Postgres may return the rows in any order, and the same
	// visitor is reassigned between requests, which destroys the "consistent user
	// assignment" this is documented to provide, counts one person in several arms,
	// and makes link_ab_variants.click_count meaningless.
	//
	// created_at, id matches the order the link detail endpoint returns, so the
	// split shown in the dashboard is the split being served.
	rows, err := db.Pool.Query(dbCtx,
		`SELECT id::text, destination_url, weight FROM link_ab_variants WHERE link_id = (SELECT id FROM links WHERE short_code = $1) ORDER BY created_at, id`,
		code)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var variants []abVariant
	for rows.Next() {
		var v abVariant
		if err := rows.Scan(&v.ID, &v.DestinationURL, &v.Weight); err == nil {
			variants = append(variants, v)
		}
	}
	if len(variants) == 0 {
		return ""
	}
	// Assignment hashes the client IP, so a visitor keeps the same variant.
	picked := selectABVariant(variants, getClientIP(r))
	if picked.ID == "" {
		return ""
	}
	// The click count goes through the bounded write queue.
	vid := picked.ID
	enqueueCacheJob("ab-click-"+vid, func(_ context.Context) error {
		dbCtx, cancel := db.WithTimeout(context.Background())
		defer cancel()
		_, err := db.Pool.Exec(dbCtx, `UPDATE link_ab_variants SET click_count = click_count + 1 WHERE id = $1`, vid)
		return err
	})
	return picked.DestinationURL
}

// ruleDestination returns the destination of the first of the link's redirect
// rules (language, time of day, day of week) that matches this visitor, or ""
// when none does. Rules are tried in priority order.
func ruleDestination(ctx context.Context, r *http.Request, code, countryCode string) string {
	rows, err := db.Pool.Query(ctx,
		`SELECT rule_type, condition_value, destination_url
		 FROM link_redirect_rules WHERE link_id = (SELECT id FROM links WHERE short_code = $1) ORDER BY priority ASC`,
		code,
	)
	if err != nil {
		return ""
	}
	defer rows.Close()
	userLang := r.Header.Get("Accept-Language")
	if len(userLang) >= 2 {
		userLang = strings.ToLower(userLang[:2])
	}
	// Determine user's local time for time-based rules.
	// Prefer Cloudflare CF-Timezone header, fall back to geo-estimated tz, then UTC.
	now := time.Now().UTC()
	if tzName := r.Header.Get("CF-Timezone"); tzName != "" {
		if loc, err := time.LoadLocation(tzName); err == nil {
			now = now.In(loc)
		}
	} else if countryCode != "" {
		// Best-effort: use country's primary timezone
		if loc := countryToTimezone(countryCode); loc != nil {
			now = now.In(loc)
		}
	}

	for rows.Next() {
		var rType, cVal, rDest string
		// On a scan error the three variables would keep the previous row's values
		// and send the visitor to the wrong destination, so the row is skipped.
		if scanErr := rows.Scan(&rType, &cVal, &rDest); scanErr != nil {
			logger.Warn("redirect rule scan failed", zap.String("code", code), zap.Error(scanErr))
			continue
		}
		switch rType {
		case "language":
			if strings.HasPrefix(userLang, strings.ToLower(cVal)) {
				return rDest
			}
		case "time_range":
			parts := strings.Split(cVal, "-")
			if len(parts) == 2 {
				// A malformed rule would parse as 00:00-00:00 and then either never or
				// always fire, so it is skipped.
				start, startErr := time.Parse("15:04", strings.TrimSpace(parts[0]))
				end, endErr := time.Parse("15:04", strings.TrimSpace(parts[1]))
				if startErr != nil || endErr != nil {
					logger.Warn("redirect rule: malformed time_range",
						zap.String("code", code), zap.String("value", cVal))
					continue
				}
				cur := time.Date(0, 1, 1, now.Hour(), now.Minute(), 0, 0, time.UTC)
				s := time.Date(0, 1, 1, start.Hour(), start.Minute(), 0, 0, time.UTC)
				e := time.Date(0, 1, 1, end.Hour(), end.Minute(), 0, 0, time.UTC)
				if cur.After(s) && cur.Before(e) {
					return rDest
				}
			}
		case "day_of_week":
			curDay := strings.ToLower(now.Weekday().String()[:3])
			for _, d := range strings.Split(cVal, ",") {
				if strings.TrimSpace(d) == curDay {
					return rDest
				}
			}
		}
	}
	return ""
}

// cacheRedirect writes the link to the redirect cache before the redirect, so
// the next request is served from Redis, or evicts it. Only links without a
// password get here.
//
// Important: never cache the base URL for links with conditional routing
// (device, A/B, geo, or rule-based). Otherwise a non-matching visitor (e.g.
// a desktop user on a device-targeted link) would cache the fallback URL and
// every later mobile/geo visitor would hit the cache and bypass routing.
// rotationEnabled belongs in this list for the same reason abEnabled does: a
// cached entry would pin one destination and the link would stop rotating. It is
// only reachable here when rotation produced nothing, but a future change that
// falls through for another reason must not start caching a rotating link.
func cacheRedirect(ctx context.Context, link *redirectLink, cacheKey string) {
	skipCache := link.abEnabled || link.rotationEnabled || link.hasDeviceOverride() ||
		!link.malwareScan ||
		!link.botFilter ||
		// A campaign that can divert traffic must be evaluated on every click: a cached
		// destination would keep serving after the campaign was paused, which is the
		// exact bug pausing is meant to fix.
		link.camp.canDivert()
	if !skipCache {
		var hasRules bool
		rc, rcCancel := db.WithTimeout(ctx)
		_ = db.Pool.QueryRow(rc, `
			SELECT EXISTS(SELECT 1 FROM link_geo_rules WHERE link_id = (SELECT id FROM links WHERE short_code = $1))
			    OR EXISTS(SELECT 1 FROM link_redirect_rules WHERE link_id = (SELECT id FROM links WHERE short_code = $1))
		`, link.code).Scan(&hasRules)
		rcCancel()
		skipCache = hasRules
	}
	if skipCache {
		evictRedirectCache(cacheKey)
	} else if link.expiresAt == nil {
		writeRedirectCache(cacheKey, link.code, link.url)
	} else {
		// Cache expiring links with a TTL matching their remaining lifetime
		remaining := time.Until(*link.expiresAt)
		if remaining > 0 {
			writeRedirectCacheWithTTL(cacheKey, link.code, link.url, remaining)
		} else {
			evictRedirectCache(cacheKey)
		}
	}
}

// redirectLink is the stored link a redirect request resolved to.
type redirectLink struct {
	// code is the internal short_code: the stable key for analytics
	// attribution and for the geo, A/B and rule lookups.
	code         string
	url          string // destination
	expiresAt    *time.Time
	passwordHash *string
	expiredURL   *string

	// Per-device destination overrides.
	android, ios, macos, windows, linux *string

	abEnabled       bool
	rotationEnabled bool
	malwareScan     bool
	botFilter       bool

	// The link's own UTM fields, and the state of the campaign that owns its
	// revenue. See campaigns.go.
	utm  linkUTM
	camp linkCampaignState
}

// deviceDestination returns the link's override for the visitor's device, or ""
// when it has none for it. Mobile is checked first: an iOS User-Agent contains
// "mac os x", and an Android one contains "linux".
func (l *redirectLink) deviceDestination(userAgent string) string {
	ua := strings.ToLower(userAgent)
	switch {
	case hasValue(l.android) && (strings.Contains(ua, "android") || strings.Contains(ua, "adr")):
		return *l.android
	case hasValue(l.ios) && (strings.Contains(ua, "iphone") || strings.Contains(ua, "ipad") ||
		strings.Contains(ua, "ipod") || strings.Contains(ua, "ios")):
		return *l.ios
	case hasValue(l.windows) && strings.Contains(ua, "windows"):
		return *l.windows
	case hasValue(l.macos) && strings.Contains(ua, "macintosh"):
		return *l.macos
	case hasValue(l.linux) && strings.Contains(ua, "linux") && !strings.Contains(ua, "android"):
		return *l.linux
	}
	return ""
}

// hasDeviceOverride reports whether the link sends any device to its own
// destination.
func (l *redirectLink) hasDeviceOverride() bool {
	return hasValue(l.android) || hasValue(l.ios) || hasValue(l.macos) || hasValue(l.windows) || hasValue(l.linux)
}

// hasValue reports whether a nullable text column holds a non-empty value.
func hasValue(p *string) bool { return p != nil && *p != "" }

// loadRedirectLink reads the live link with this alias in one domain namespace.
// An empty domainID is the platform namespace.
func loadRedirectLink(ctx context.Context, alias, domainID string) (redirectLink, error) {
	link := redirectLink{malwareScan: true, botFilter: true}
	err := db.Pool.QueryRow(ctx,
		`SELECT l.short_code, COALESCE(l.destination_url, l.original_url) AS redirect_url, l.expires_at, l.password_hash,
		        l.android_redirect, l.ios_redirect, l.macos_redirect, l.windows_redirect, l.linux_redirect,
		        l.ab_enabled, COALESCE(l.rotation_enabled, false), l.expired_url, l.malware_scan_enabled, l.bot_filter_enabled,
		        COALESCE(l.utm_source,''), COALESCE(l.utm_medium,''), COALESCE(l.utm_campaign,''),
		        COALESCE(l.utm_term,''), COALESCE(l.utm_content,''),
		        COALESCE(c.status,''), COALESCE(c.inactive_behavior,'keep'), COALESCE(c.fallback_url,''), c.start_date
		   FROM links l
		   LEFT JOIN campaigns c ON c.id = l.primary_campaign_id AND c.deleted_at IS NULL
		  WHERE l.alias = $1 AND l.domain_id IS NOT DISTINCT FROM $2::uuid AND l.deleted_at IS NULL`, alias, nullIfEmpty(domainID)).
		Scan(&link.code, &link.url, &link.expiresAt, &link.passwordHash, &link.android, &link.ios, &link.macos, &link.windows, &link.linux, &link.abEnabled, &link.rotationEnabled, &link.expiredURL, &link.malwareScan, &link.botFilter,
			&link.utm.Source, &link.utm.Medium, &link.utm.Campaign, &link.utm.Term, &link.utm.Content,
			&link.camp.Status, &link.camp.InactiveBehavior, &link.camp.FallbackURL, &link.camp.StartDate)
	return link, err
}

// withAttribution puts this click's id, and any ad platform click id, on the
// request context, where every branch of redirectHandler reads them.
//
// The click id is minted once, above every exit path, for the same reason the
// QR channel travels on the context: thirteen branches pair an analytics
// enqueue with a redirect, and one that missed the id would redirect and count
// clicks but never attribute a conversion. Minting is free (a UUID from
// crypto/rand, no I/O), and a dropped click only means an unattributed
// conversion later, never a failed redirect.
//
// A paid click arrives as <host>/abc?gclid=..., and that parameter is the only
// evidence the click came from an ad: the visitor's next navigation drops it.
// Google Ads cannot accept an offline conversion without a gclid, wbraid or
// gbraid, so this is what makes reporting conversions to an ad platform
// possible. Parsing reads only the query string and cannot fail.
func withAttribution(r *http.Request) *http.Request {
	if cfg.AttributionClickIDs {
		r = r.WithContext(analytics.WithClickID(r.Context(), analytics.NewClickID()))
	}
	if ids := analytics.ParseAdClickIDs(r); !ids.Empty() {
		r = r.WithContext(analytics.WithAdClickIDs(r.Context(), ids))
	}
	return r
}

// qrScanPath recognises /q/<alias>, the path a printed QR code encodes, and
// returns the request marked as a QR scan with the alias stripped of its
// prefix. Any other alias comes back unchanged.
//
// A scan cannot be detected from the request itself: there is no referrer, and
// most scanner apps hand the URL to the system browser, so it looks exactly
// like somebody typing the link. The difference is made when the code is
// encoded, by pointing it at /q/, and read off the route here.
//
// The prefix is stripped into the same handler rather than a second route, so
// domain resolution, caching, password gates, device and geo targeting, A/B
// splits, rotation and rules behave identically for a scan and a click. The
// channel travels on the request context because redirectHandler enqueues the
// click from many branches.
func qrScanPath(r *http.Request, alias string) (*http.Request, string) {
	inner, ok := strings.CutPrefix(alias, "q/")
	// A bare /q/ is not a link. Fall through to the SPA rather than looking up
	// the empty alias.
	if !ok || inner == "" {
		return r, alias
	}
	r = r.WithContext(analytics.WithChannel(r.Context(), analytics.ChannelQR))
	// Keep URL.Path consistent with the alias we resolved. Anything below that
	// re-derives the alias from the path would otherwise look up "q/xyz" and
	// 404 a perfectly good code.
	r.URL.Path = "/" + inner
	return r, inner
}

// serveRootPath handles a request for the bare host.
func serveRootPath(w http.ResponseWriter, r *http.Request, alias string) (proceed bool) {
	if alias == "" || alias == "index.html" {
		// A bio page on its own domain
		//
		// brand.example/ serves a bio page when one is attached to that hostname. Handled
		// here rather than in the alias branch below because the root path has no alias to
		// look up: the host is the identifier.
		//
		// Only for hosts that are not ours: stripHostPort(r.Host) matching the platform
		// origin means this is trims.app/, which is the marketing site and must keep
		// serving the SPA. The lookup itself is gated on the same kill switch as the slug
		// fallback, so turning that off restores this path byte for byte.
		rootHost := stripHostPort(r.Host)
		// The edge forwards the original Host as "__d" for the same reason it does on the
		// alias path: once a customer domain is served through Pages, the Host header
		// alone is ambiguous. It only selects which hostname to look up, so honouring it
		// has no security impact.
		if d := stripHostPort(r.URL.Query().Get("__d")); d != "" {
			rootHost = d
		}

		if rootHost != "" && rootHost != basePlatformHost {
			if bio.FallbackEnabled() {
				if page, err := bio.ResolveCustomDomain(r.Context(), rootHost); err == nil {
					if bio.ServeResolved(w, r, page.Slug, getClientIP(r), bioVisitorContext(r, page.Slug)) {
						return
					}
					// Render failed. Falls through below rather than showing an error
					// page on a customer's own domain.
				}
			}
			// A verified customer domain with no bio page must not get the TRIMS
			// marketing site at its root. Same reasoning as serveLinkNotFound: putting
			// our branding on a hostname the customer owns leaks it into their
			// namespace. Their own not_found_url is honoured first, exactly as it is
			// for an unmatched alias.
			if domainID, _ := resolveRedirectDomain(r.Context(), rootHost); domainID != "" {
				// Their configured landing page first, then a neutral 404. Same order and
				// same helper as the unmatched-alias path.
				if serveDomainNotFoundURL(w, r, domainID) {
					return
				}
				serveLinkNotFound(w, r, domainID, "")
				return
			}
		}
		serveIndex(w, r)
		return
	}
	return true
}

// serveCachedRedirect answers from the redirect cache when it can.
func serveCachedRedirect(w http.ResponseWriter, r *http.Request, ctx context.Context, cacheKey string, alias string) (proceed bool) {
	if raw, err := cache.GetRedirect(ctx, cacheKey); err == nil {
		hitCode, url := decodeRedirectValue(raw, alias)
		// Re-check URL safety on every click using the cached verdict only. This
		// never blocks the redirect on a live Safe Browsing API call: on a cache
		// miss the click is allowed (fail-open) and the verdict is fetched async
		// so the next click is protected.
		if sbResult := security.CheckURLSafetyCachedOnly(ctx, url); sbResult.IsMalicious {
			http.Redirect(w, r, warningPageURL(hitCode, url, sbResult.ThreatTypes), http.StatusFound)
			return
		}
		enqueueAnalyticsWithSecurity(hitCode, r)
		fastRedirect(w, r, url)
		return
	}
	return true
}

// serveUnknownAlias answers for an alias with no live link.
func serveUnknownAlias(w http.ResponseWriter, r *http.Request, err error, domainID string, alias string, domainHost string) (proceed bool) {
	if errors.Is(err, pgx.ErrNoRows) {
		// Bio page fallback
		//
		// Bio pages live at trims.app/<slug>, the same namespace as short links, so
		// this is where the ambiguity is resolved: link first, bio only after the link
		// lookup has already missed. That ordering is the whole performance story:
		// a successful redirect never executes a single line of this, and the extra
		// work lands only on requests that were going to 404 anyway.
		//
		// Platform domain only. On a custom domain the customer's not_found_url below
		// stays authoritative; resolving our bio slugs inside their namespace would be
		// surprising and would break their configured 404.
		//
		// The three-way outcome exists because of the negative cache. See
		// bio.FallbackOutcome: only "no page at all" may be cached as a miss. A page
		// that exists but failed to render must not be, or a momentary frontend blip
		// would hide a live page for the whole cache TTL and then heal by itself.
		if domainID == "" && bio.FallbackEnabled() {
			// The context is a closure so its GeoIP lookup and hash land only if a page is
			// found. This line is on the 404 path for every bot probe.
			switch bio.TryServe(w, r, alias, getClientIP(r), func() bio.VisitorContext {
				return bioVisitorContext(r, alias)
			}) {
			case bio.FallbackServed:
				return
			case bio.FallbackUnavailable:
				serveLinkNotFound(w, r, domainID, alias)
				return
			}
			// bio.FallbackNoPage: fall through to the not-found handling below.
		}

		// Check if this custom domain has a not_found_url configured. Only the verified
		// domain this request resolved to counts (from the Host, or from the unsigned
		// __d hint, which can name any verified domain); with no verified domain,
		// domainID is "" and nothing is looked up.
		if serveDomainNotFoundURL(w, r, domainID) {
			return
		}
		// Cache the miss so we don't hit DB again for this alias/domain.
		// Reached only when nothing owns this path: not a link, and (above) not a bio
		// page either.
		//
		// negativeCacheable declines the one case it cannot cache safely: a mixed-case
		// alias that could name a bio page, whose spelling the publish-time eviction has
		// no way to guess. See its comment.
		if negKey, ok := negativeCacheable(domainHost, domainID, alias); ok {
			cacheNegativeMiss(negKey)
		}
		serveLinkNotFound(w, r, domainID, alias)
		return
	}
	return true
}

// servePasswordGate sends a protected link to its password page.
func servePasswordGate(w http.ResponseWriter, r *http.Request, passwordHash *string, cacheKey string, alias string) (proceed bool) {
	if passwordHash != nil && *passwordHash != "" {
		// Password-protected: redirect to the password page.
		// Do not cache this link: the cache hit path skips the password check.
		// Also evict any stale cache entry (e.g. password was added after the
		// link was already cached as unprotected).
		// The visitor sees the user-facing alias; the password gate resolves it
		// back to the internal short_code in the same domain namespace
		// (resolvePasswordLinkCode). The __d hint is carried along when the
		// frontend proxied a custom-domain request, so the namespace survives.
		evictRedirectCache(cacheKey)
		target := "/password/" + url.PathEscape(alias)
		if d := stripHostPort(r.URL.Query().Get("__d")); d != "" {
			target += "?__d=" + url.QueryEscape(d)
		}
		http.Redirect(w, r, target, http.StatusFound)
		return
	}
	return true
}
