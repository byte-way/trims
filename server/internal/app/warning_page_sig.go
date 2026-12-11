package app

// warning_page_sig.go signs the values shown on the /warning interstitial.
//
// The page is built from query parameters (code, url, reason), because not every
// redirect path that raises it leaves a stored verdict. Unsigned, anyone could
// link to a TRIMS-branded warning carrying their own text and a "Proceed" button
// to their site. warningPageURL signs the three values, and the handler shows
// them only when the signature checks out; a forged URL shows the warning
// without a destination, a reason or a way through.

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"
)

// warningSigParam is the query parameter carrying the signature.
const warningSigParam = "sig"

// warningPageKey derives a key used for nothing else from the server secret.
// JWT_SECRET is read directly, not through auth.JWTSecret, which panics when the
// value is missing; on the redirect path a missing key must fall back to the
// generic page. main refuses to start without a 32-byte secret, so ok is false
// only in tests and tooling.
func warningPageKey() (key []byte, ok bool) {
	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if len(secret) < 32 {
		return nil, false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("trims/warning-page/v1"))
	return m.Sum(nil), true
}

// warningPageSig returns the signature for one set of warning-page values, or ""
// when no key is available.
func warningPageSig(code, destURL, reason string) string {
	key, ok := warningPageKey()
	if !ok {
		return ""
	}
	m := hmac.New(sha256.New, key)
	// NUL separators keep ("ab","c") and ("a","bc") from signing the same bytes.
	m.Write([]byte(code))
	m.Write([]byte{0})
	m.Write([]byte(destURL))
	m.Write([]byte{0})
	m.Write([]byte(reason))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// validWarningPageSig reports whether sig was produced by warningPageSig for
// exactly these values.
func validWarningPageSig(code, destURL, reason, sig string) bool {
	if sig == "" {
		return false
	}
	want := warningPageSig(code, destURL, reason)
	return want != "" && hmac.Equal([]byte(want), []byte(sig))
}
