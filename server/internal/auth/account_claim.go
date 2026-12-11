package auth

import (
	"context"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// claimUnverifiedAccount runs when someone proves they control an account's
// email address (Google sign-in, a magic link, a password-reset link) while
// that address was never verified on the account.
//
// Registration does not require verification before sign-in, so anyone can
// create an account with somebody else's address and a password of their
// choosing. Without this, Google sign-in or a magic link would put the real
// owner inside an account whose password, sessions, 2FA device and API
// credentials still belong to whoever created it ("pre-account takeover").
//
// Nothing set on the row before the address was proven can be trusted, so it
// is all revoked here in one transaction: every session and refresh family, the
// 2FA secret and recovery codes, API keys, developer and embed tokens, pending
// OAuth codes, and (when clearPassword is set) the password. The address is
// then marked verified.
//
// It also drops anyone the account added to workspaces it owns, and any
// invitation it sent. The dashboard refuses unverified accounts, so a real
// sign-up that never verified has no co-members or invites to lose; but an
// attacker who registered a victim's address can call the API directly to add
// an outside admin or invite one, and that co-member would otherwise survive
// the victim's first real sign-in. The verification/HandleVerifyEmail path does
// not come through here, so the ordinary "register then click the link" flow is
// untouched.
//
// Real users are barely affected: a real sign-up that never clicked its
// verification link has no 2FA or API credentials to lose, keeps its own
// workspace, and can set a password again with "Forgot password".
//
// Returns true when the account was unverified and has been claimed.
func claimUnverifiedAccount(ctx context.Context, userID string, clearPassword bool, via string) (bool, error) {
	if db.Pool == nil || userID == "" {
		return false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(dbCtx)

	// The row lock taken here also makes concurrent claims safe: the second one
	// sees email_verified = true and changes nothing.
	tag, err := tx.Exec(dbCtx, `
		UPDATE users
		   SET email_verified = true,
		       email_verified_at = COALESCE(email_verified_at, NOW()),
		       password_hash = CASE WHEN $2::boolean THEN NULL ELSE password_hash END,
		       totp_secret = NULL, totp_enabled = false, totp_verified_at = NULL,
		       token_version = token_version + 1,
		       updated_at = NOW()
		 WHERE id = $1 AND NOT COALESCE(email_verified, false)`, userID, clearPassword)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil // already verified: nothing to claim
	}
	for _, q := range []string{
		`DELETE FROM totp_recovery_codes WHERE user_id = $1`,
		`UPDATE auth_refresh_tokens SET revoked_at = NOW(), updated_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`,
		`UPDATE api_keys SET revoked_at = NOW() WHERE user_id = $1 AND revoked_at IS NULL`,
		`DELETE FROM api_tokens WHERE user_id = $1`,
		`DELETE FROM embed_tokens WHERE user_id = $1`,
		`DELETE FROM oauth_codes WHERE user_id = $1`,
		// Untrusted co-members and invitations on workspaces this account owns:
		// the owner's own membership row is kept (user_id <> $1).
		`DELETE FROM workspace_members wm USING workspaces w
		   WHERE wm.workspace_id = w.id AND w.owner_id = $1 AND wm.user_id <> $1`,
		`DELETE FROM invitations i USING workspaces w
		   WHERE i.workspace_id = w.id AND w.owner_id = $1`,
	} {
		if _, err := tx.Exec(dbCtx, q, userID); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(dbCtx); err != nil {
		return false, err
	}
	// The version bump must be visible before the caller mints the new session,
	// or the fresh token would carry the stale cached version and be refused.
	InvalidateTokenVersionCache(userID)
	if _, err := markSessionsRevoked(ctx, userID, ""); err != nil {
		zap.L().Warn("[AUTH] claim: mark sessions revoked failed", zap.Error(err))
	}
	zap.L().Warn("[AUTH] unverified account claimed by proof of email ownership; earlier credentials revoked",
		zap.String("user", userID), zap.String("via", via))
	return true, nil
}
