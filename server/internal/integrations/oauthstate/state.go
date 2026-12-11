// Package oauthstate signs the OAuth `state` parameter used by every
// integration that needs a user-initiated install flow (Slack, HubSpot,
// Bitly, ...). The state binds the callback to the workspace + user that
// started the install plus a CSRF nonce, signed with HMAC-SHA256 over a
// shared `INTEGRATIONS_STATE_SECRET` env var.
//
// Format: `wsID.userID.expiry.nonce.hexsig`
package oauthstate

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
)

// Lifetime of an issued state: long enough for a slow consent screen,
// short enough to defeat replay.
const Lifetime = 30 * time.Minute

// Issue returns a signed state string scoped to the (workspace, user) pair.
func Issue(secret, workspaceID, userID string) (string, error) {
	if secret == "" {
		return "", errors.New("integrations state secret not configured")
	}
	if workspaceID == "" || userID == "" {
		return "", errors.New("workspaceID and userID required")
	}
	exp := time.Now().Add(Lifetime).Unix()
	nonceBytes := make([]byte, 9)
	if _, err := rand.Read(nonceBytes); err != nil {
		return "", err
	}
	nonce := strings.TrimRight(base64.RawURLEncoding.EncodeToString(nonceBytes), "=")
	body := fmt.Sprintf("%s.%s.%d.%s", workspaceID, userID, exp, nonce)
	return body + "." + sign(secret, body), nil
}

// Parse verifies the signature, expiry, and structure of a state, returning
// the bound workspaceID and userID.
func Parse(secret, raw string) (workspaceID, userID string, err error) {
	if secret == "" {
		return "", "", errors.New("integrations state secret not configured")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 5 {
		return "", "", errors.New("malformed state")
	}
	body := strings.Join(parts[:4], ".")
	if !hmac.Equal([]byte(parts[4]), []byte(sign(secret, body))) {
		return "", "", errors.New("state signature mismatch")
	}
	expUnix, perr := strconv.ParseInt(parts[2], 10, 64)
	if perr != nil {
		return "", "", errors.New("malformed state expiry")
	}
	if time.Now().Unix() > expUnix {
		return "", "", errors.New("state expired")
	}
	return parts[0], parts[1], nil
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// ErrOtherBrowser is the callback refusal for a state that was issued to a
// different user than the one signed in to the browser finishing the flow.
var ErrOtherBrowser = errors.New("this connection was started by a different TRIMS user; sign in as that user in this browser and start again")

// peekUserID is auth.PeekUserID, indirected for tests.
var peekUserID = auth.PeekUserID

// SameUser reports whether the browser that reached an OAuth callback is
// signed in as the user the state was issued to.
//
// A valid signature alone only proves that someone started this flow. Without
// this check an attacker could start an install on their own workspace, send
// the provider's consent link to a victim, and the victim's Slack / HubSpot /
// Bitly account would be linked into the attacker's workspace. The callback is
// a top-level GET navigation from the provider, so the SameSite=Lax auth_token
// cookie is sent with it.
func SameUser(r *http.Request, stateUserID string) bool {
	stateUserID = strings.TrimSpace(stateUserID)
	if r == nil || stateUserID == "" {
		return false
	}
	uid := strings.TrimSpace(peekUserID(r))
	return uid != "" && hmac.Equal([]byte(uid), []byte(stateUserID))
}

// Secret resolves the signing secret for integration OAuth state.
//
// Preference order:
//  1. INTEGRATIONS_STATE_SECRET: a dedicated, independently rotatable secret.
//  2. A key *derived* from JWT_SECRET via HMAC with a fixed label.
//
// JWT_SECRET itself is never used: sharing one key between session signing and
// OAuth-state signing would make a forgery weakness in one a forgery weakness in
// the other, and neither could be rotated independently. Deriving instead keeps
// zero-config deployments working while ensuring a state signature can never be
// replayed as a session signature (or vice versa).
//
// Deriving is a fallback, not a recommendation: set INTEGRATIONS_STATE_SECRET in
// production. warnIfDerived is logged once per process by MustSecret.
func Secret() (secret string, derived bool) {
	if s := strings.TrimSpace(os.Getenv("INTEGRATIONS_STATE_SECRET")); s != "" {
		return s, false
	}
	base := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if base == "" {
		return "", false
	}
	mac := hmac.New(sha256.New, []byte(base))
	mac.Write([]byte(derivationLabel))
	return hex.EncodeToString(mac.Sum(nil)), true
}

const derivationLabel = "trims:integrations-oauth-state:v1"

var warnOnce sync.Once

// MustSecret is Secret() with a one-time warning when the derived fallback is in
// play. Callers should use this.
func MustSecret() string {
	secret, derived := Secret()
	if derived {
		warnOnce.Do(func() {
			zap.L().Warn("INTEGRATIONS_STATE_SECRET is not set; deriving OAuth state key from JWT_SECRET. " +
				"Set a dedicated INTEGRATIONS_STATE_SECRET so integration state and sessions can be rotated independently.")
		})
	}
	return secret
}
