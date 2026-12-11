package app

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/clientip"
)

// isInternalCallerAllowed gates the /internal/ prefix, which
// bypasses the global middleware chain. Only the loopback interface or a
// configured trusted proxy CIDR may reach it.
func isInternalCallerAllowed(r *http.Request) bool {
	// Direct local callers only (Caddy's on-demand TLS "ask" request, which goes
	// straight to the listener). A loopback peer is not enough on its own, every
	// proxied public request is loopback too, and trusting TRUSTED_PROXY_CIDRS
	// here admitted anything arriving through Cloudflare.
	return isDirectLocalRequest(r)
}

func isTrustedProxySource(remoteAddr string) bool {
	return clientip.IsTrustedSource(remoteAddr)
}

func getClientIP(r *http.Request) string {
	return clientip.From(r)
}

func getCountryFromIP(ctx context.Context, ip string) string {
	// Try the analytics enrichment cache first (populated by the click queue)
	if clickQueue != nil {
		if country := clickQueue.LookupCountry(ip); country != "" {
			return country
		}
	}
	// Fallback: no GeoIP database configured, self-hosted deployments
	// should set MAXMIND_DB_PATH or rely on Cloudflare CF-IPCountry header.
	return ""
}

// countryToTimezone returns the primary timezone for a country code, or nil.
// Covers the most common countries; returns nil for unknowns (falls back to UTC).
func countryToTimezone(cc string) *time.Location {
	tzMap := map[string]string{
		"US": "America/New_York", "GB": "Europe/London", "DE": "Europe/Berlin",
		"FR": "Europe/Paris", "JP": "Asia/Tokyo", "IN": "Asia/Kolkata",
		"CN": "Asia/Shanghai", "AU": "Australia/Sydney", "BR": "America/Sao_Paulo",
		"CA": "America/Toronto", "MX": "America/Mexico_City", "KR": "Asia/Seoul",
		"RU": "Europe/Moscow", "IT": "Europe/Rome", "ES": "Europe/Madrid",
		"NL": "Europe/Amsterdam", "SE": "Europe/Stockholm", "NO": "Europe/Oslo",
		"DK": "Europe/Copenhagen", "FI": "Europe/Helsinki", "PL": "Europe/Warsaw",
		"TR": "Europe/Istanbul", "SA": "Asia/Riyadh", "AE": "Asia/Dubai",
		"SG": "Asia/Singapore", "ID": "Asia/Jakarta", "TH": "Asia/Bangkok",
		"PH": "Asia/Manila", "VN": "Asia/Ho_Chi_Minh", "MY": "Asia/Kuala_Lumpur",
		"NZ": "Pacific/Auckland", "ZA": "Africa/Johannesburg", "NG": "Africa/Lagos",
		"EG": "Africa/Cairo", "KE": "Africa/Nairobi", "AR": "America/Argentina/Buenos_Aires",
		"CL": "America/Santiago", "CO": "America/Bogota", "PE": "America/Lima",
	}
	if tz, ok := tzMap[strings.ToUpper(cc)]; ok {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return nil
}
