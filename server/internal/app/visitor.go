package app

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/bio"
)

func issuePersistentCookie(w http.ResponseWriter, name, value string, httpOnly bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   180 * 24 * 60 * 60,
		HttpOnly: httpOnly,
		Secure:   cfg.ForceHTTPS || cfg.TLSEnabled,
		SameSite: http.SameSiteLaxMode,
	})
}

func getAnonymousFingerprint(w http.ResponseWriter, r *http.Request) string {
	cookieValue := ""
	if c, err := r.Cookie(anonymousFingerprintCookie); err == nil {
		cookieValue = strings.TrimSpace(c.Value)
	}
	if cookieValue == "" {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err == nil {
			cookieValue = base64.RawURLEncoding.EncodeToString(buf)
			issuePersistentCookie(w, anonymousFingerprintCookie, cookieValue, true)
		}
	}
	return hashValues(cookieValue, r.Header.Get("User-Agent"), r.Header.Get("Accept-Language"), r.Header.Get("Accept"))
}

func subjectHashForRequest(r *http.Request) string {
	return hashIdentifier(getClientIP(r))
}

// bioVisitorContext derives the two facts a bio page's content can depend on.
//
// This runs at the first hop of the bio serving path, which is the only one that can see
// the real visitor: the render fetch to Next and Next's fetch to the public API are both us
// talking to ourselves. Anything derived later would describe the frontend server.
//
// Country uses the same two sources, in the same order, as the link geo-routing rules
// above: Cloudflare's header when present, the GeoIP database otherwise. With one answer
// to "where is this person", a creator's bio rules and link rules cannot disagree.
//
// The bucket is derived from the same salted hash the click pipeline already uses, with the
// page slug mixed in so a visitor is not pinned to the same side of every test across every
// page in the workspace. Reusing the hash means no second identifier for the same person and
// nothing new to store or consent to.
func bioVisitorContext(r *http.Request, slug string) bio.VisitorContext {
	country := bio.NormalizeCountry(r.Header.Get("CF-IPCountry"))
	ip := getClientIP(r)
	if country == "" {
		country = bio.NormalizeCountry(getCountryFromIP(r.Context(), ip))
	}
	return bio.VisitorContext{
		Country: country,
		Bucket:  bio.BucketFromVisitorHash(hashIdentifier(ip + "|" + slug)),
	}
}
