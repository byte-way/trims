package app

// Helpers shared by link create, edit, duplicate and redirect: geo-rule
// validation, expiry parsing, expired-URL validation, paid-option change
// detection on PATCH, link lifecycle events, and alias lookup for the password
// gate.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/saas"
)

// rewriteDestinationUTMs applies a PATCH's UTM edits to a destination URL's
// query string. edits maps utm_* key -> new value; a nil entry means "not part
// of this edit" (left as is), "" removes the key, anything else replaces every
// existing copy (appended once at the end). All other query pairs are kept
// byte-for-byte. Non-http(s) or unparsable URLs are returned unchanged.
func rewriteDestinationUTMs(raw string, edits map[string]*string) string {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return raw
	}
	if s := strings.ToLower(parsed.Scheme); s != "http" && s != "https" {
		return raw
	}
	touched := map[string]bool{}
	for k, v := range edits {
		if v != nil {
			touched[k] = true
		}
	}
	if len(touched) == 0 {
		return raw
	}
	kept := []string{}
	if parsed.RawQuery != "" {
		for _, pair := range strings.Split(parsed.RawQuery, "&") {
			if pair == "" {
				continue
			}
			k := pair
			if i := strings.IndexByte(pair, '='); i >= 0 {
				k = pair[:i]
			}
			if dk, derr := url.QueryUnescape(k); derr == nil && touched[dk] {
				continue
			}
			kept = append(kept, pair)
		}
	}
	for _, k := range []string{"utm_source", "utm_medium", "utm_campaign", "utm_term", "utm_content"} {
		if v := edits[k]; v != nil {
			if t := strings.TrimSpace(*v); t != "" {
				kept = append(kept, url.QueryEscape(k)+"="+url.QueryEscape(t))
			}
		}
	}
	parsed.RawQuery = strings.Join(kept, "&")
	parsed.ForceQuery = false
	return parsed.String()
}

// Geo rules

const maxGeoRules = 5

type geoRuleInput struct {
	CountryCode    string
	DestinationURL string
}

var countryCodeRe = regexp.MustCompile(`^[A-Z]{2}$`)

// normalizeGeoRules validates geo rules exactly like device overrides: each
// destination goes through redirectURLValidator and (when scanning is on) the
// malware scanner. Rows with neither field set are skipped (blank form rows);
// a half-filled row, a bad country code, a duplicate country or more than
// maxGeoRules rules is a 400-class error.
func normalizeGeoRules(ctx context.Context, in []geoRuleInput, scan bool) ([]geoRuleInput, error) {
	out := make([]geoRuleInput, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		cc := strings.ToUpper(strings.TrimSpace(r.CountryCode))
		dest := strings.TrimSpace(r.DestinationURL)
		if cc == "" && dest == "" {
			continue
		}
		if cc == "" || dest == "" {
			return nil, errors.New("Each geo rule needs both a country and a destination URL")
		}
		if !countryCodeRe.MatchString(cc) {
			return nil, fmt.Errorf("Geo rule: %q is not a two-letter country code", cc)
		}
		if seen[cc] {
			return nil, fmt.Errorf("Geo rule: country %s is listed more than once", cc)
		}
		seen[cc] = true
		validated, err := redirectURLValidator(ctx, dest)
		if err != nil {
			return nil, fmt.Errorf("Geo rule for %s: %s", cc, err.Error())
		}
		if scan && getEnvBool("SAFE_BROWSING_ENABLED", true) {
			if malicious, _ := redirectURLScanner(ctx, validated); malicious {
				return nil, fmt.Errorf("Geo rule for %s: destination has been flagged as potentially dangerous and cannot be used", cc)
			}
		}
		out = append(out, geoRuleInput{CountryCode: cc, DestinationURL: validated})
	}
	if len(out) > maxGeoRules {
		return nil, fmt.Errorf("You can set at most %d geo rules per link", maxGeoRules)
	}
	return out, nil
}

// replaceGeoRules writes a link's geo rules, optionally clearing the old set
// first, and returns the first DB error instead of discarding it.
//
// When it replaces a set it also evicts the redirect handler's per-country cache
// (geo:<short_code>:<CC>, 7-day TTL). Nothing evicted it before, so a changed or
// removed geo rule kept sending that country's visitors to the old destination for
// up to a week, even though PATCH promises edits take effect immediately.
func replaceGeoRules(ctx context.Context, linkID string, rules []geoRuleInput, clear bool) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var shortCode string
	var countries []string
	if clear {
		if err := db.Pool.QueryRow(dbCtx, `
			SELECT l.short_code,
			       COALESCE(ARRAY(SELECT upper(g.country_code) FROM link_geo_rules g WHERE g.link_id = l.id), '{}')
			  FROM links l WHERE l.id::text = $1`, linkID).Scan(&shortCode, &countries); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := db.Pool.Exec(dbCtx, `DELETE FROM link_geo_rules WHERE link_id::text = $1`, linkID); err != nil {
			return err
		}
	}
	for _, r := range rules {
		if _, err := db.Pool.Exec(dbCtx,
			`INSERT INTO link_geo_rules (link_id, country_code, destination_url) VALUES ($1::uuid, $2, $3)
			 ON CONFLICT (link_id, country_code) DO UPDATE SET destination_url = EXCLUDED.destination_url`,
			linkID, r.CountryCode, r.DestinationURL); err != nil {
			return err
		}
		countries = append(countries, r.CountryCode)
	}
	if clear && shortCode != "" {
		for _, key := range geoRedirectCacheKeys(shortCode, countries) {
			if err := cache.DeleteRedirect(dbCtx, key); err != nil {
				logger.Warn("geo rules: evict cached destination", zap.String("key", key), zap.Error(err))
			}
		}
	}
	return nil
}

// geoRedirectCacheKeys returns the redirect handler's cache keys ("geo:<code>:<CC>")
// for the given countries, upper-cased and de-duplicated.
func geoRedirectCacheKeys(shortCode string, countries []string) []string {
	seen := map[string]bool{}
	keys := []string{}
	for _, cc := range countries {
		cc = strings.ToUpper(strings.TrimSpace(cc))
		if cc == "" || seen[cc] {
			continue
		}
		seen[cc] = true
		keys = append(keys, "geo:"+shortCode+":"+cc)
	}
	return keys
}

// Free-text field sizes

// Caps on a link's free-text fields. The 1 mb JSON body limit was the only
// bound, so one link could carry a megabyte of description, comments or UTM text
// that every list, export and webhook payload then repeated; PATCH did not even
// apply the 200-character title limit that create does. Generous on purpose: they
// stop abuse, not normal use.
const (
	maxLinkTitleBytes       = 200 // the create path's existing title limit
	maxLinkDescriptionRunes = 2000
	maxLinkCommentsRunes    = 5000
	maxLinkExternalIDRunes  = 255
	maxLinkUTMRunes         = 500
)

// linkTextField is one free-text value to size-check.
type linkTextField struct {
	label string
	value *string // nil: not part of this request
	max   int     // in characters
}

// checkLinkTextFields returns an error naming the first field over its limit.
func checkLinkTextFields(fields ...linkTextField) error {
	for _, f := range fields {
		if f.value == nil {
			continue
		}
		if n := utf8.RuneCountInString(*f.value); n > f.max {
			return fmt.Errorf("%s must be %d characters or less", f.label, f.max)
		}
	}
	return nil
}

// linkTextFieldsFor lists the size-checked fields of a create or PATCH request.
func linkTextFieldsFor(description, comments, externalID, utmSource, utmMedium, utmCampaign, utmTerm, utmContent *string) []linkTextField {
	return []linkTextField{
		{"Description", description, maxLinkDescriptionRunes},
		{"Comments", comments, maxLinkCommentsRunes},
		{"External ID", externalID, maxLinkExternalIDRunes},
		{"utm_source", utmSource, maxLinkUTMRunes},
		{"utm_medium", utmMedium, maxLinkUTMRunes},
		{"utm_campaign", utmCampaign, maxLinkUTMRunes},
		{"utm_term", utmTerm, maxLinkUTMRunes},
		{"utm_content", utmContent, maxLinkUTMRunes},
	}
}

// Preview media

// maxPreviewMediaURLLength bounds a stored preview image or video URL.
const maxPreviewMediaURLLength = 2048

// validatePreviewMediaURL checks a link's preview image or video URL. Empty
// stays empty; anything else must be an absolute http(s) URL. These were stored
// verbatim, so any later code that rendered them as a src or href would have been
// handed whatever was sent, javascript: and data: included.
func validatePreviewMediaURL(label, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxPreviewMediaURLLength {
		return "", fmt.Errorf("%s URL is too long (max %d characters)", label, maxPreviewMediaURLLength)
	}
	u, err := url.Parse(raw)
	scheme := ""
	if err == nil {
		scheme = strings.ToLower(u.Scheme)
	}
	if err != nil || (scheme != "http" && scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%s URL must be an http:// or https:// address", label)
	}
	return raw, nil
}

// Expiry

// resolveCreateExpiry returns the expiry for a new link. An absolute RFC3339
// expiresAt wins over expiresInDays and must lie in the future.
func resolveCreateExpiry(expiresAt string, expiresInDays *int, now time.Time) (*time.Time, error) {
	if raw := strings.TrimSpace(expiresAt); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return nil, errors.New("expiresAt must be an RFC3339 timestamp")
		}
		if !t.After(now) {
			return nil, errors.New("expiresAt must be in the future")
		}
		u := t.UTC()
		return &u, nil
	}
	return computeExpiresAt(expiresInDays)
}

// validateExpiredURL validates (and, when scanning is on, malware-scans) the
// URL a link sends visitors to after it expires. Empty stays empty.
func validateExpiredURL(ctx context.Context, raw string, scan bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	validated, err := redirectURLValidator(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("Expired URL: %s", err.Error())
	}
	if scan && getEnvBool("SAFE_BROWSING_ENABLED", true) {
		if malicious, _ := redirectURLScanner(ctx, validated); malicious {
			return "", errors.New("Expired URL has been flagged as potentially dangerous and cannot be used")
		}
	}
	return validated, nil
}

// Premium gating on PATCH

// storedPremiumState is the link's current value of every plan-gated field.
type storedPremiumState struct {
	ExpiresAt       *time.Time
	ExpiredURL      string
	Android, IOS    string
	MacOS, Windows  string
	Linux           string
	Proxy, Rewrite  bool
	Image, Video    string
	TrackConversion bool
	GeoRules        map[string]string
}

func loadStoredPremiumState(ctx context.Context, linkID string) (storedPremiumState, error) {
	var s storedPremiumState
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	err := db.Pool.QueryRow(dbCtx, `
		SELECT expires_at, COALESCE(expired_url,''), COALESCE(android_redirect,''), COALESCE(ios_redirect,''),
		       COALESCE(macos_redirect,''), COALESCE(windows_redirect,''), COALESCE(linux_redirect,''),
		       COALESCE(proxy,false), COALESCE(rewrite,false), COALESCE(image,''), COALESCE(video,''),
		       COALESCE(track_conversion,false)
		  FROM links WHERE id::text = $1 AND deleted_at IS NULL`, linkID).
		Scan(&s.ExpiresAt, &s.ExpiredURL, &s.Android, &s.IOS, &s.MacOS, &s.Windows, &s.Linux,
			&s.Proxy, &s.Rewrite, &s.Image, &s.Video, &s.TrackConversion)
	if err != nil {
		return s, err
	}
	s.GeoRules = map[string]string{}
	rows, err := db.Pool.Query(dbCtx, `SELECT upper(country_code), destination_url FROM link_geo_rules WHERE link_id::text = $1`, linkID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	for rows.Next() {
		var cc, dest string
		if err := rows.Scan(&cc, &dest); err != nil {
			return s, err
		}
		s.GeoRules[cc] = dest
	}
	return s, rows.Err()
}

// premiumPatch is the subset of a PATCH body that is plan-gated.
type premiumPatch struct {
	Password        *string
	ExpiresInDays   *int
	ExpiresAt       *string
	ExpiredURL      *string
	Android, IOS    *string
	MacOS, Windows  *string
	Linux           *string
	Proxy, Rewrite  *bool
	Image, Video    *string
	TrackConversion *bool
	GeoRules        []geoRuleInput
	GeoRulesSet     bool
}

// premiumNeeds lists the features a PATCH newly turns on. A field only counts
// when it is present, non-empty / enabling, and differs from the stored value,
// so a downgraded user can still edit an unrelated field (title, tags...) of a
// link that already carries premium settings, and can always clear them.
type premiumNeeds struct {
	Password, Expiration, Device, Cloaking, Preview, Geo, Conversion bool
}

func (n premiumNeeds) any() bool {
	return n.Password || n.Expiration || n.Device || n.Cloaking || n.Preview || n.Geo || n.Conversion
}

func computePremiumNeeds(p premiumPatch, s storedPremiumState, now time.Time) premiumNeeds {
	setTo := func(ptr *string, stored string) bool {
		if ptr == nil {
			return false
		}
		v := strings.TrimSpace(*ptr)
		return v != "" && v != strings.TrimSpace(stored)
	}
	enabling := func(ptr *bool, stored bool) bool { return ptr != nil && *ptr && !stored }
	var n premiumNeeds
	// A password is never echoed back to the client, so any non-empty value is a change.
	n.Password = p.Password != nil && strings.TrimSpace(*p.Password) != ""

	if p.ExpiresAt != nil {
		if raw := strings.TrimSpace(*p.ExpiresAt); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			// Unparseable values are rejected later; treat them as a change here.
			n.Expiration = err != nil || s.ExpiresAt == nil || !t.Truncate(time.Second).Equal(s.ExpiresAt.Truncate(time.Second))
		}
	} else if p.ExpiresInDays != nil && *p.ExpiresInDays > 0 {
		want := now.AddDate(0, 0, *p.ExpiresInDays)
		n.Expiration = s.ExpiresAt == nil || want.Sub(*s.ExpiresAt) > 24*time.Hour || s.ExpiresAt.Sub(want) > 24*time.Hour
	}
	if setTo(p.ExpiredURL, s.ExpiredURL) {
		n.Expiration = true
	}
	n.Device = setTo(p.Android, s.Android) || setTo(p.IOS, s.IOS) || setTo(p.MacOS, s.MacOS) ||
		setTo(p.Windows, s.Windows) || setTo(p.Linux, s.Linux)
	n.Cloaking = enabling(p.Proxy, s.Proxy) || enabling(p.Rewrite, s.Rewrite)
	n.Preview = setTo(p.Image, s.Image) || setTo(p.Video, s.Video)
	n.Conversion = enabling(p.TrackConversion, s.TrackConversion)
	if p.GeoRulesSet && len(p.GeoRules) > 0 {
		n.Geo = !sameGeoRules(p.GeoRules, s.GeoRules)
	}
	return n
}

func sameGeoRules(in []geoRuleInput, stored map[string]string) bool {
	norm := map[string]string{}
	for _, r := range in {
		cc := strings.ToUpper(strings.TrimSpace(r.CountryCode))
		d := strings.TrimSpace(r.DestinationURL)
		if cc == "" && d == "" {
			continue
		}
		norm[cc] = d
	}
	if len(norm) != len(stored) {
		return false
	}
	for cc, d := range norm {
		sd, ok := stored[cc]
		if !ok || !sameRedirectTarget(sd, d) {
			return false
		}
	}
	return true
}

// writePremiumUpgrade checks needs against the plan and writes the upgrade
// response for the first missing feature. Returns false when it wrote one.
func writePremiumUpgrade(w http.ResponseWriter, plan saas.Plan, n premiumNeeds) bool {
	switch {
	case n.Password && !saas.HasFeature(plan, saas.FeaturePasswordProtection):
		saas.WriteUpgradeRequired(w, saas.FeaturePasswordProtection, "Password-protected links are available on the Pro plan.")
	case n.Expiration && !saas.HasFeature(plan, saas.FeatureLinkExpiration):
		saas.WriteUpgradeRequired(w, saas.FeatureLinkExpiration, "Link expiration is available on the Pro plan.")
	case n.Device && !saas.HasFeature(plan, saas.FeatureDeviceTargeting):
		saas.WriteUpgradeRequired(w, saas.FeatureDeviceTargeting, "Device targeting & app deep links are available on the Pro plan.")
	case n.Cloaking && !saas.HasFeature(plan, saas.FeatureLinkCloaking):
		saas.WriteUpgradeRequired(w, saas.FeatureLinkCloaking, "Link cloaking is available on the Pro plan.")
	case n.Preview && !saas.HasFeature(plan, saas.FeatureLinkPreview):
		saas.WriteUpgradeRequired(w, saas.FeatureLinkPreview, "Custom link previews are available on the Pro plan.")
	case n.Geo && !saas.HasFeature(plan, saas.FeatureGeoRouting):
		saas.WriteUpgradeRequired(w, saas.FeatureGeoRouting, saas.UpgradeMessage(saas.FeatureGeoRouting, "Geo targeting"))
	case n.Conversion && !saas.HasFeature(plan, saas.FeatureAdvancedAnalytics):
		saas.WriteUpgradeRequired(w, saas.FeatureAdvancedAnalytics, "Conversion tracking is available on the Pro plan.")
	default:
		return true
	}
	return false
}

// Malware-scan opt-out

// malwareScanOptOutFeature names the opt-out in upgrade_required responses.
const malwareScanOptOutFeature = "malware_scan_opt_out"

// enforceMalwareScanOptOut decides what happens when a request asks to switch off
// the malicious-URL check on a link, and returns the scan flag to store.
//
// The check is the main defence against phishing links. A link with the scan off is
// never re-checked, so an opt-out honoured for anyone would let a phishing kit send
// "malwareScan": false to skip the blocklist at creation and on every click.
//
//   - Signed-out callers never get the opt-out. The request still succeeds with the
//     scan on: the public shortener never sends the field, so only a crafted request
//     lands here, and refusing it would only tell the sender what to change.
//   - Signed-in callers need a paid plan, which ties the opt-out to a billed account.
//
// ok is false when a response has already been written.
func enforceMalwareScanOptOut(ctx context.Context, w http.ResponseWriter, userID string) (scanEnabled, ok bool) {
	if strings.TrimSpace(userID) == "" {
		return true, true
	}
	plan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		logger.Error("resolve user plan for malware scan opt-out", zap.Error(err))
		errorResponse(w, "Failed to validate subscription plan", 500)
		return true, false
	}
	if strings.EqualFold(strings.TrimSpace(plan.Name), "free") {
		saas.WriteUpgradeRequired(w, malwareScanOptOutFeature,
			"Turning off the malware scan is available on the Pro plan.")
		return true, false
	}
	return false, true
}

// Link lifecycle events

// dispatchLinkEvent fires a webhook/workflow event for a link, resolving the
// link's workspace, alias and destination. No-op for personal links.
func dispatchLinkEvent(ctx context.Context, eventType, linkID string) {
	if db.Pool == nil || strings.TrimSpace(linkID) == "" {
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID, shortCode, alias, dest string
	var domainID *string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT COALESCE(workspace_id::text,''), short_code, COALESCE(alias, short_code),
		       COALESCE(destination_url, original_url, ''), domain_id::text
		  FROM links WHERE id::text = $1`, linkID).Scan(&wsID, &shortCode, &alias, &dest, &domainID)
	if err != nil || wsID == "" {
		return
	}
	did := ""
	if domainID != nil {
		did = *domainID
	}
	data := map[string]any{
		"linkId": linkID, "shortCode": shortCode, "alias": alias, "url": dest,
		"shortUrl": shortURLForHost(domainHostByID(ctx, did), alias),
	}
	go events.Dispatch(wsID, eventType, data)
}

// Password gate by alias

// passwordGateHost returns the host whose alias namespace the password gate
// should resolve in: the request host, or the __d hint the frontend forwards
// when it proxies a custom-domain short link.
func passwordGateHost(r *http.Request) string {
	host := stripHostPort(r.Host)
	if d := stripHostPort(r.URL.Query().Get("__d")); d != "" {
		host = d
	}
	return host
}

// resolvePasswordLinkCode maps the /password/<segment> value to the link's
// internal short_code. The segment is the user-facing alias, resolved in the
// host's domain namespace exactly like redirectHandler. Older links and
// bookmarks may carry a short_code instead, so a namespace miss falls back to
// treating the segment as one (short_code is globally unique).
func resolvePasswordLinkCode(ctx context.Context, r *http.Request, segment string) string {
	if db.Pool == nil || segment == "" {
		return segment
	}
	domainID, _ := resolveRedirectDomain(ctx, passwordGateHost(r))
	var domainArg any
	if domainID != "" {
		domainArg = domainID
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var code string
	err := db.Pool.QueryRow(dbCtx,
		`SELECT short_code FROM links WHERE alias = $1 AND domain_id IS NOT DISTINCT FROM $2::uuid AND deleted_at IS NULL`,
		segment, domainArg).Scan(&code)
	if err == nil && code != "" {
		return code
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logger.Warn("password gate: resolve alias", zap.Error(err))
	}
	return segment
}

// linkDetailCanEdit mirrors patchLinkHandler's authorization exactly
// (resolveAccessibleLink + requireWorkspaceAccess): a workspace link is
// editable by editor+ members of that workspace (including the workspace owner
// and a creator who still holds editor+); a personal link only by its creator.
// A creator demoted to viewer gets false, because PATCH would answer 403.
func linkDetailCanEdit(ctx context.Context, workspaceID, userID string, isCreator bool) bool {
	if strings.TrimSpace(workspaceID) == "" {
		return isCreator
	}
	role, member, err := effectiveWorkspaceRole(ctx, workspaceID, userID)
	if err != nil || !member {
		return false
	}
	return workspaceRoleRank[role] >= workspaceRoleRank["editor"]
}
