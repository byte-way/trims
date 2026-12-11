package auth

// twofa_challenge.go issues and consumes the short-lived token that carries a
// user across the "password accepted, now prove your second factor" boundary.
//
// The token is a self-contained HMAC-SHA256 construction, so correctness does
// not depend on Redis being up. A Redis-only token would turn a cache outage
// into a choice between skipping the second factor and failing every sign-in.
//
//	v1.<b64(userID)>.<expiryUnix>.<b64(nonce)>.<hexMAC>
//
// The signing key is derived from JWT_SECRET with a distinct label so a
// challenge token can never be confused with, or substituted for, a session
// token.
//
// Redis, when available, is still used as a replay guard: the nonce is recorded
// on first use so a token cannot be redeemed twice. When Redis is down we lose
// single-use semantics but keep authenticity and the 5-minute expiry, and the
// holder still has to produce a valid TOTP or recovery code. That is a far
// smaller concession than skipping the second factor outright.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
)

const (
	twoFactorChallengeTTL = 5 * time.Minute
	// v2 adds channel binding. See the comment on IssueTwoFactorChallenge.
	twoFactorChallengeVersion = "v2"
	twoFactorChallengeLabel   = "trims:2fa-challenge:v1"

	// TwoFactorChallengeCookie carries the challenge itself, so the token does not
	// have to travel in a URL at all.
	TwoFactorChallengeCookie = "twofa_challenge"
	// TwoFactorBindCookie carries the binding secret the token is tied to.
	TwoFactorBindCookie = "twofa_bind"
)

var errInvalidChallenge = errors.New("invalid or expired verification session")

// twoFactorChallengeKey derives the challenge signing key from the JWT secret.
// Domain separation means this key is useless for forging session tokens and
// vice versa.
func twoFactorChallengeKey() []byte {
	mac := hmac.New(sha256.New, JWTSecret())
	mac.Write([]byte(twoFactorChallengeLabel))
	return mac.Sum(nil)
}

func signChallenge(body string) string {
	mac := hmac.New(sha256.New, twoFactorChallengeKey())
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

// IssueTwoFactorChallenge mints a signed challenge token for userID and the
// binding secret it is tied to. The caller must put the secret in an HttpOnly
// cookie (TwoFactorBindCookie) on the same response.
//
// # Why binding exists
//
// An unbound token proves "first factor passed for user X" to anyone who holds
// it. Copied to another machine, only the 6-digit code would stand between an
// attacker and the account. That is not a full bypass, but it removes the
// assumption that whoever answers the challenge is the person who passed the
// first factor.
//
// Tokens leak in ways cookies do not: browser history (and history sync to the
// user's other devices), Referer headers, screenshots, screen shares, clipboard
// managers, and shared machines. Pair a leaked token with a phished or
// shoulder-surfed code and the password never mattered.
//
// So this uses the same channel-binding pattern as the OAuth state (see
// oauthBindingHash): the token carries a MAC of a secret held only in an HttpOnly
// cookie, so a token without its cookie is inert. The token embeds the MAC rather
// than the secret, so even a fully leaked token does not reveal the cookie value.
func IssueTwoFactorChallenge(userID string) (token string, bindSecret string, err error) {
	if strings.TrimSpace(userID) == "" {
		return "", "", errors.New("userID required")
	}
	nonceRaw := make([]byte, 16)
	if _, err := rand.Read(nonceRaw); err != nil {
		return "", "", err
	}
	bindRaw := make([]byte, 32)
	if _, err := rand.Read(bindRaw); err != nil {
		return "", "", err
	}
	bindSecret = base64.RawURLEncoding.EncodeToString(bindRaw)

	body := strings.Join([]string{
		twoFactorChallengeVersion,
		base64.RawURLEncoding.EncodeToString([]byte(userID)),
		strconv.FormatInt(time.Now().Add(twoFactorChallengeTTL).Unix(), 10),
		base64.RawURLEncoding.EncodeToString(nonceRaw),
		bindingMAC(bindSecret),
	}, ".")
	return body + "." + signChallenge(body), bindSecret, nil
}

// bindingMAC is the value embedded in the token for a given binding secret.
// Keyed with the challenge key so it cannot be computed without the server
// secret, and so a token from another deployment cannot be replayed here.
func bindingMAC(bindSecret string) string {
	mac := hmac.New(sha256.New, twoFactorChallengeKey())
	mac.Write([]byte("bind:"))
	mac.Write([]byte(bindSecret))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// maxTwoFactorAttempts bounds how many codes may be tried against one challenge.
//
// The threat is brute force over a 6-digit space, and the control for that is a
// bounded attempt count, not a strictly single-use challenge: a single-use
// challenge would end the sign-in on one mistyped digit. Five attempts inside a
// five-minute window permits a typo, leaves 10^6/5 odds, and is far tighter than
// the guessing rate an attacker would need.
const maxTwoFactorAttempts = 5

func challengeNonce(token string) string {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 6 {
		return ""
	}
	return parts[3]
}

// RegisterTwoFactorAttempt counts one verification attempt against a challenge and
// reports whether the challenge is now exhausted.
//
// Keyed on the nonce and expiring with the challenge, so the counter cannot
// outlive what it protects. When Redis is unavailable this is a no-op: authenticity
// and the five-minute expiry still hold, and failing closed here would mean a Redis
// outage locked every 2FA user out of their account.
func RegisterTwoFactorAttempt(ctx context.Context, token string) (exhausted bool) {
	nonce := challengeNonce(token)
	if nonce == "" || cache.Client == nil {
		return false
	}
	key := "trims:2fa_challenge_attempts:" + nonce
	n, err := cache.Client.Incr(ctx, key).Result()
	if err != nil {
		return false
	}
	if n == 1 {
		// Bound the counter to the challenge's own lifetime.
		_ = cache.Client.Expire(ctx, key, twoFactorChallengeTTL).Err()
	}
	return n > maxTwoFactorAttempts
}

// BurnTwoFactorChallenge marks a challenge as spent. Call this only once the code
// has verified: burning earlier is what made a wrong code fatal.
func BurnTwoFactorChallenge(ctx context.Context, token string) {
	nonce := challengeNonce(token)
	if nonce == "" || cache.Client == nil {
		return
	}
	_ = cache.Client.SetNX(ctx, "trims:2fa_challenge_used:"+nonce, "1", twoFactorChallengeTTL).Err()
}

// ConsumeTwoFactorChallenge validates a challenge token and returns the userID
// it was issued for. It is single-use whenever Redis is reachable.
// bindSecret must be the value of the TwoFactorBindCookie presented with the
// request. An empty or wrong value is refused: that is the "someone
// moved the URL to another device" case.
//
// Prefer ValidateTwoFactorChallenge plus BurnTwoFactorChallenge for the login
// path, so the challenge survives a mistyped code. This variant is kept for
// callers that want validate-and-spend in one step.
func ConsumeTwoFactorChallenge(ctx context.Context, token, bindSecret string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errInvalidChallenge
	}
	parts := strings.Split(token, ".")
	// v2: version.user.exp.nonce.bindMAC.signature
	if len(parts) != 6 || parts[0] != twoFactorChallengeVersion {
		// A v1 token is rejected outright rather than accepted unbound, because
		// accepting it would reopen a downgrade path. Tokens live five minutes, so
		// at most a sign-in in progress during a deploy has to start again.
		return "", errInvalidChallenge
	}
	body := strings.Join(parts[:5], ".")
	if subtle.ConstantTimeCompare([]byte(parts[5]), []byte(signChallenge(body))) != 1 {
		return "", errInvalidChallenge
	}
	// Channel binding, checked before expiry so a stolen token fails the same way
	// whether or not it has also expired.
	if strings.TrimSpace(bindSecret) == "" {
		return "", errInvalidChallenge
	}
	if subtle.ConstantTimeCompare([]byte(parts[4]), []byte(bindingMAC(bindSecret))) != 1 {
		return "", errInvalidChallenge
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || time.Now().After(time.Unix(expUnix, 0)) {
		return "", errInvalidChallenge
	}
	userIDRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(userIDRaw) == 0 {
		return "", errInvalidChallenge
	}

	// Replay guard. SetNX succeeds only the first time a nonce is presented.
	if cache.Client != nil {
		key := "trims:2fa_challenge_used:" + parts[3]
		stored, sErr := cache.Client.SetNX(ctx, key, "1", twoFactorChallengeTTL).Result()
		if sErr == nil && !stored {
			return "", errInvalidChallenge
		}
	}
	return string(userIDRaw), nil
}

// ValidateTwoFactorChallenge is ConsumeTwoFactorChallenge without the spend: it
// authenticates the token, checks the channel binding and the expiry, and refuses a
// challenge that has already been burned, but does not itself burn it.
//
// That is why these two are split. The login handler has to know who the
// challenge belongs to before it can look up their TOTP secret, and it can only
// know whether the code was right after that. Spending the challenge at the first
// step meant a wrong code destroyed a challenge that was still perfectly valid.
func ValidateTwoFactorChallenge(ctx context.Context, token, bindSecret string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", errInvalidChallenge
	}
	parts := strings.Split(token, ".")
	if len(parts) != 6 || parts[0] != twoFactorChallengeVersion {
		return "", errInvalidChallenge
	}
	body := strings.Join(parts[:5], ".")
	if subtle.ConstantTimeCompare([]byte(parts[5]), []byte(signChallenge(body))) != 1 {
		return "", errInvalidChallenge
	}
	if strings.TrimSpace(bindSecret) == "" {
		return "", errInvalidChallenge
	}
	if subtle.ConstantTimeCompare([]byte(parts[4]), []byte(bindingMAC(bindSecret))) != 1 {
		return "", errInvalidChallenge
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || time.Now().After(time.Unix(expUnix, 0)) {
		return "", errInvalidChallenge
	}
	userIDRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(userIDRaw) == 0 {
		return "", errInvalidChallenge
	}

	// Already spent? Read-only check: a successful earlier verification burned it,
	// and it must not be reusable. This does not write, so presenting the
	// token cannot spend it.
	if cache.Client != nil {
		if n, cErr := cache.Client.Exists(ctx, "trims:2fa_challenge_used:"+parts[3]).Result(); cErr == nil && n > 0 {
			return "", errInvalidChallenge
		}
	}
	return string(userIDRaw), nil
}
