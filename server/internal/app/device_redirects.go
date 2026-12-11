package app

// Validation and serving for per-device destination overrides.
//
// A link has one destination plus five optional per-OS overrides (Android, iOS, macOS,
// Windows, Linux). The redirect handler checks the overrides first and returns early on
// a match, so whatever is configured there wins for that whole device class. That
// ordering is intended, and the rules around it are:
//
//  1. Filling all five overrides with one URL replaces the link. A YouTube link
//     with every device pointed at google.com sends every phone and desktop to
//     Google; the YouTube URL is reached only by clients whose User-Agent matches
//     no OS at all (crawlers, link-preview bots, curl). That setup is refused.
//
//  2. Override URLs are validated like the main destination, through
//     validateRedirectURLForCreate (scheme, host, private-address and DNS
//     checks), on both create and edit.
//
//  3. Override URLs are malware-scanned. The device branch returns before the
//     per-click re-check of the main destination, so without this an override
//     would be a way around the scanner.
//
//  4. The create path's plan gate covers all five overrides, Linux included, the
//     same as the edit path.
//
// device_redirects_test.go pins each rule.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/security"
)

// deviceRedirectField is one override, named for error messages.
type deviceRedirectField struct {
	Label string
	Value *string
}

// deviceRedirectFields lists the five overrides in a stable order, so error messages and
// tests do not depend on map iteration.
func deviceRedirectFields(android, ios, macos, windows, linux *string) []deviceRedirectField {
	return []deviceRedirectField{
		{"Android", android},
		{"iOS", ios},
		{"macOS", macos},
		{"Windows", windows},
		{"Linux", linux},
	}
}

// errDeviceRedirect is returned to the client verbatim, so its text must be actionable.
type errDeviceRedirect struct{ msg string }

func (e errDeviceRedirect) Error() string { return e.msg }

// redirectURLValidator is the validation step, injectable so tests can run without DNS.
var redirectURLValidator = func(ctx context.Context, raw string) (string, error) {
	return validateRedirectURLForCreate(ctx, raw)
}

// redirectURLScanner reports whether a URL is flagged as malicious, injectable for tests.
var redirectURLScanner = func(ctx context.Context, url string) (bool, []string) {
	res, _ := security.CheckURLSafety(ctx, url)
	return res.IsMalicious, res.ThreatTypes
}

func init() {
	links.CheckDestination = checkNewLinkDestination
}

// checkNewLinkDestination is links.CheckDestination for this binary: the checks
// createLinkHandler runs on a destination (URL validation, the SSRF and redirect
// policy, the malicious-URL scan), for packages that create links without it.
func checkNewLinkDestination(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := links.ValidateURL(rawURL); err != nil {
		return "", err
	}
	validated, err := validateRedirectURLForCreate(ctx, rawURL)
	if err != nil {
		return "", err
	}
	if destinationFlagged(ctx, validated, true) {
		return "", errors.New("This URL has been flagged as potentially dangerous and cannot be shortened")
	}
	return validated, nil
}

// linkScanEnabled reports whether a link has the malicious-URL check switched on. It
// answers true when the row cannot be read, so a failed lookup never skips a scan.
func linkScanEnabled(ctx context.Context, linkID string) bool {
	if db.Pool == nil {
		return true
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var on bool
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(malware_scan_enabled, true) FROM links WHERE id::text = $1`, linkID).Scan(&on); err != nil {
		return true
	}
	return on
}

// storedLinkDestination returns a link's current destination, or "" when it cannot be
// read (callers then treat any submitted destination as a change).
func storedLinkDestination(ctx context.Context, linkID string) string {
	if db.Pool == nil {
		return ""
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var dest string
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(destination_url, original_url, '') FROM links WHERE id::text = $1 AND deleted_at IS NULL`,
		linkID).Scan(&dest); err != nil {
		return ""
	}
	return dest
}

// destinationFlagged reports whether a destination being saved must be refused by the
// malicious-URL check. scan is the link's own setting; the deployment-wide
// SAFE_BROWSING_ENABLED switch applies on top, as everywhere else.
func destinationFlagged(ctx context.Context, url string, scan bool) bool {
	if !scan || !getEnvBool("SAFE_BROWSING_ENABLED", true) {
		return false
	}
	malicious, _ := redirectURLScanner(ctx, url)
	return malicious
}

// normalizeDeviceRedirects validates every non-empty override in place.
//
// For each override it:
//   - validates it exactly as the main destination is validated, and replaces the value
//     with the validated form, so what is stored is what was checked;
//   - scans it for malware when the link has scanning enabled;
//   - clears it when it equals the main destination, because an override that sends a
//     device where it was already going adds a branch and disables caching for nothing.
//
// primary is the link's validated destination. Pass "" when it is not being changed and
// is unknown, which skips only the redundancy clearing.
//
// It then rejects the one configuration that is always a mistake: every override set to
// the same URL, and that URL is not the destination. That routes every recognised device
// away from the destination, so the destination is never used. The fix for that is to
// change the destination, and the error says so.
//
// Overrides set to different URLs per OS are allowed even when all five are filled. That
// is a legitimate setup (an App Store link, a Play Store link and a download page per
// desktop OS), and the destination still serves clients that match no OS.
func normalizeDeviceRedirects(ctx context.Context, primary string, scan bool, fields []deviceRedirectField) error {
	for _, f := range fields {
		if f.Value == nil {
			continue
		}
		v := strings.TrimSpace(*f.Value)
		*f.Value = v
		if v == "" {
			continue
		}

		validated, err := redirectURLValidator(ctx, v)
		if err != nil {
			return errDeviceRedirect{fmt.Sprintf("%s redirect: %s", f.Label, err.Error())}
		}

		if scan && getEnvBool("SAFE_BROWSING_ENABLED", true) {
			if malicious, _ := redirectURLScanner(ctx, validated); malicious {
				return errDeviceRedirect{fmt.Sprintf(
					"%s redirect has been flagged as potentially dangerous and cannot be used", f.Label)}
			}
		}

		if primary != "" && sameRedirectTarget(validated, primary) {
			// Redundant: that device already goes to the destination.
			*f.Value = ""
			continue
		}
		*f.Value = validated
	}

	return rejectFullOverride(primary, fields)
}

// rejectFullOverride refuses an override set that replaces the destination outright.
func rejectFullOverride(primary string, fields []deviceRedirectField) error {
	var shared string
	for _, f := range fields {
		if f.Value == nil || *f.Value == "" {
			return nil // at least one device class still reaches the destination
		}
		if shared == "" {
			shared = *f.Value
		} else if !sameRedirectTarget(shared, *f.Value) {
			return nil // a real per-OS setup, not a blanket replacement
		}
	}
	if shared == "" || (primary != "" && sameRedirectTarget(shared, primary)) {
		return nil
	}
	return errDeviceRedirect{fmt.Sprintf(
		"Every device is redirected to %s, so the link's destination would never be used. "+
			"Make %s the destination instead, or remove some device redirects.", shared, shared)}
}

// sameRedirectTarget compares two URLs the way a visitor would experience them: a
// trailing slash on a bare host and the letter case of scheme and host do not make two
// destinations different.
func sameRedirectTarget(a, b string) bool {
	return canonicalTarget(a) == canonicalTarget(b)
}

func canonicalTarget(u string) string {
	u = strings.TrimSpace(u)
	scheme, rest, found := strings.Cut(u, "://")
	if !found {
		return strings.TrimRight(u, "/")
	}
	host, path, _ := strings.Cut(rest, "/")
	out := strings.ToLower(scheme) + "://" + strings.ToLower(host)
	if path != "" {
		out += "/" + path
	}
	return strings.TrimRight(out, "/")
}

// serveDeviceRedirect sends a visitor to a device override with the same protection the
// main destination gets, including the per-click Safe Browsing re-check. Without it a
// destination flagged after the link was created would keep serving on every device
// that has an override.
func serveDeviceRedirect(w http.ResponseWriter, r *http.Request, ctx context.Context, code, target string, malwareScanEnabled, botFilterEnabled bool) {
	if malwareScanEnabled {
		if sbResult, _ := security.CheckURLSafety(ctx, target); sbResult.IsMalicious {
			_ = security.FlagLinkMalicious(ctx, code, strings.Join(sbResult.ThreatTypes, ","))
			http.Redirect(w, r, warningPageURL(code, target, sbResult.ThreatTypes), http.StatusFound)
			return
		}
	}
	enqueueAnalyticsWithSecurity(code, r, botFilterEnabled)
	fastRedirect(w, r, target)
}
