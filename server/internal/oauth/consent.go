package oauth

// consent.go holds the parts of the authorization step that need no database:
// scope checking, the consent-form token, the PKCE helpers and the redirect
// builder. They only use the standard library so they can be tested on their own.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// consentTTL is how long a rendered consent page can still be submitted.
const consentTTL = 10 * time.Minute

// authzRequest is one authorization request: what the consent page shows and
// what its form posts back.
type authzRequest struct {
	ClientID            string
	RedirectURI         string
	Scope               string // checked and normalised, space-separated
	State               string
	CodeChallenge       string
	CodeChallengeMethod string
	WorkspaceID         string
}

// normalizeScopes checks a requested scope list against valid and returns it
// space-separated, without duplicates, in request order.
//
// Only names in valid are accepted, and "*" is never one of them, so an app
// cannot ask for all access or a made-up scope and have the minted token carry
// it. An empty list is refused too: api_tokens.scopes is NOT NULL, so a code
// without scopes could never be exchanged anyway.
//
// RFC 6749 separates scopes with spaces. Commas are accepted as well because
// some client libraries send them.
func normalizeScopes(raw string, valid map[string]bool) (string, error) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == ',' || r == '\t' || r == '\n' || r == '\r'
	})
	if len(fields) == 0 {
		return "", errors.New("scope is required")
	}
	seen := make(map[string]bool, len(fields))
	out := make([]string, 0, len(fields))
	for _, s := range fields {
		if !valid[s] {
			if len(s) > 64 {
				s = s[:64]
			}
			return "", fmt.Errorf("invalid scope: %s", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return strings.Join(out, " "), nil
}

// consentToken signs everything the consent page shows, for one user, with an
// expiry. The POST that grants access must send it back unchanged, so a form on
// another site cannot grant access (it cannot read the token), and no parameter
// can be swapped between the page the user saw and the POST.
func consentToken(key []byte, userID string, a authzRequest, expires time.Time) string {
	exp := strconv.FormatInt(expires.Unix(), 10)
	return exp + "." + base64.RawURLEncoding.EncodeToString(consentMAC(key, userID, a, exp))
}

// verifyConsentToken reports whether token was issued by consentToken for this
// user and these exact parameters, and has not expired.
func verifyConsentToken(key []byte, token, userID string, a authzRequest, now time.Time) bool {
	exp, sig, ok := strings.Cut(token, ".")
	if !ok || exp == "" || sig == "" || userID == "" {
		return false
	}
	unix, err := strconv.ParseInt(exp, 10, 64)
	if err != nil || now.Unix() > unix {
		return false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return false
	}
	return hmac.Equal(got, consentMAC(key, userID, a, exp))
}

func consentMAC(key []byte, userID string, a authzRequest, exp string) []byte {
	m := hmac.New(sha256.New, key)
	for _, f := range []string{
		"trims-oauth-consent-v1", userID, a.ClientID, a.RedirectURI, a.Scope,
		a.State, a.CodeChallenge, a.CodeChallengeMethod, a.WorkspaceID, exp,
	} {
		// Length-prefix each field so ("ab", "c") and ("a", "bc") cannot collide.
		m.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return m.Sum(nil)
}

// validPKCEValue reports whether s is a well-formed PKCE code challenge or code
// verifier: 43 to 128 characters from the unreserved set (RFC 7636 4.1, 4.2).
func validPKCEValue(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '.', c == '_', c == '~':
		default:
			return false
		}
	}
	return true
}

// codeHash is what oauth_codes.code stores for an authorization code: the hex
// SHA-256 of it, so anyone able to read the table cannot redeem a code. Codes
// are 32 random bytes, so a plain hash is enough.
func codeHash(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// pkceS256Matches reports whether verifier hashes to challenge under S256.
// The comparison is constant time.
func pkceS256Matches(verifier, challenge string) bool {
	h := sha256.Sum256([]byte(verifier))
	want := base64.RawURLEncoding.EncodeToString(h[:])
	return subtle.ConstantTimeCompare([]byte(want), []byte(challenge)) == 1
}

// redirectWith returns redirectURI with params added to its query string.
//
// Values are encoded with url.Values, so a state holding "&code=..." or "#"
// cannot change which parameters the client receives. The registered URI's own
// query is kept as is.
func redirectWith(redirectURI string, params url.Values) (string, error) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "", err
	}
	extra := params.Encode()
	switch {
	case u.RawQuery == "":
		u.RawQuery = extra
	case extra != "":
		u.RawQuery += "&" + extra
	}
	return u.String(), nil
}

// scopeDescriptions are the plain-language lines on the consent page.
var scopeDescriptions = map[string]string{
	"links.read":        "See your links",
	"links.write":       "Create, change and delete links",
	"tags.read":         "See your tags",
	"tags.write":        "Create and change tags",
	"domains.read":      "See your domains",
	"domains.write":     "Add and change domains",
	"analytics.read":    "See your analytics",
	"conversions.read":  "See conversions and customers",
	"conversions.write": "Record leads and sales",
	"folders.read":      "See your folders",
	"folders.write":     "Create and change folders",
	"webhooks.read":     "See your webhooks",
	"webhooks.write":    "Create and change webhooks",
}

// describeScopes turns a normalised scope string into consent-page lines.
func describeScopes(scope string) []string {
	fields := strings.Fields(scope)
	out := make([]string, 0, len(fields))
	for _, s := range fields {
		if d, ok := scopeDescriptions[s]; ok {
			out = append(out, d+" ("+s+")")
		} else {
			out = append(out, s)
		}
	}
	return out
}
