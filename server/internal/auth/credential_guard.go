package auth

// credential_guard.go caps wrong credentials per account for checks the login
// lockout does not cover: the second factor and the current password.
//
// The per-challenge 2FA cap is not enough on its own, because every password
// login mints a new challenge with fresh tries, and a per-IP limit can be spread
// across many addresses. Without a cap on the current password, change-password
// would make a stolen session an unthrottled password oracle.
//
// Each check reserves an attempt before the credential is compared, so parallel
// guesses cannot all read the same count. A correct credential clears the
// counter. Each purpose has its own budget, separate from the login lockout, so
// a stolen session cannot lock the owner out of signing in.

import (
	"context"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
)

// Attempt budgets.
const (
	// AttemptSignIn2FA is the /api/auth/verify-2fa budget.
	AttemptSignIn2FA = "2fa_signin"
	// AttemptSettings2FA covers the signed-in code checks on /api/security/2fa/*.
	AttemptSettings2FA = "2fa_settings"
	// AttemptPasswordChange covers the current-password check on change-password.
	AttemptPasswordChange = "password_change"
)

const (
	// CredentialAttemptLimit is how many tries one account gets per budget and
	// window. Generous for typos; about 240 guesses a day for an attacker.
	CredentialAttemptLimit  = 10
	credentialAttemptWindow = time.Hour

	// SecondFactorLockedMessage is the refusal once a 2FA budget is spent.
	SecondFactorLockedMessage = "Too many incorrect codes. Two-factor verification is paused on this account for up to an hour."
	// PasswordCheckLockedMessage is the refusal once the change-password budget is spent.
	PasswordCheckLockedMessage = "Too many incorrect passwords. Try again in up to an hour, or reset your password by email."
)

func credentialSubject(userID, purpose string) loginFailureSubject {
	userID = strings.TrimSpace(userID)
	if userID == "" || purpose == "" {
		return loginFailureSubject{}
	}
	return loginFailureSubject{
		key:    "trims:cred_attempts:" + purpose + ":" + userID,
		limit:  CredentialAttemptLimit,
		window: credentialAttemptWindow,
	}
}

// ReserveCredentialAttempt counts one attempt for userID in the given budget and
// reports whether the caller may check the credential. Redis holds the count
// across replicas; when Redis fails, an in-process counter decides, so an outage
// weakens the cap to per node rather than removing it.
func ReserveCredentialAttempt(ctx context.Context, userID, purpose string) bool {
	s := credentialSubject(userID, purpose)
	if s.key == "" {
		return false
	}
	attempt := localRecordFailure(s.key, s.ttl())
	if cache.Client != nil {
		if n, err := cache.Client.Incr(ctx, s.key).Result(); err == nil {
			cache.Client.ExpireNX(ctx, s.key, s.ttl())
			attempt = int(n)
		}
	}
	return attempt <= s.limit
}

// ClearCredentialAttempts resets a budget after a correct credential.
func ClearCredentialAttempts(ctx context.Context, userID, purpose string) {
	clearLoginFailures(ctx, credentialSubject(userID, purpose))
}
