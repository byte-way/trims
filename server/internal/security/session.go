package security

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
)

// ErrSessionNotFound is returned by RevokeSession when no matching active
// session exists for the user, letting handlers respond 404 instead of 500.
var ErrSessionNotFound = errors.New("session not found")

// Session Security
//
// Enhanced session management:
// - Token: 32-byte random, stored as SHA-256 hash
// - HTTP-only cookie + Authorization header
// - New device login -> email alert with device + IP + time
// - Session revocation via Redis (instant)

const (
	sessionRevokeKeyPrefix = "trims:session:revoked:"
	sessionRevokeTTL       = 30 * 24 * time.Hour // Match session max age
)

// SessionInfo represents a user session with device/location info.
type SessionInfo struct {
	ID         string `json:"id"`
	DeviceName string `json:"device_name"`
	DeviceType string `json:"device_type"`
	Browser    string `json:"browser"`
	OS         string `json:"os"`
	IPAddress  string `json:"ip_address"`
	Country    string `json:"country"`
	City       string `json:"city"`
	IsCurrent  bool   `json:"is_current"`
	LastActive string `json:"last_active"`
	CreatedAt  string `json:"created_at"`
}

// UpdateSessionActivity updates the last_active_at timestamp.
func UpdateSessionActivity(ctx context.Context, tokenHash string) {
	if db.Pool == nil {
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// expires_at slides with activity, like the refresh token behind the session,
	// which is re-issued for 30 days on every rotation. A fixed expiry would hide
	// devices that are still signed in.
	_, _ = db.Pool.Exec(dbCtx, `
		UPDATE sessions SET last_active_at = NOW(),
		       expires_at = GREATEST(expires_at, NOW() + INTERVAL '30 days')
		WHERE token_hash = $1 AND revoked_at IS NULL`, tokenHash)
}

// GetUserSessions returns all active sessions for a user.
func GetUserSessions(ctx context.Context, userID, currentTokenHash string) ([]SessionInfo, error) {
	if db.Pool == nil {
		return nil, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	rows, err := db.Pool.Query(dbCtx, `
		SELECT id, COALESCE(device_name, ''), COALESCE(device_type, ''),
			COALESCE(browser, ''), COALESCE(os, ''),
			COALESCE(host(ip_address), ''),
			COALESCE(country, ''), COALESCE(city, ''),
			token_hash, last_active_at, created_at
		FROM sessions
		WHERE user_id = $1 AND revoked_at IS NULL AND expires_at > NOW()
		ORDER BY last_active_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []SessionInfo
	for rows.Next() {
		var s SessionInfo
		var tokenHash string
		var lastActive, createdAt time.Time
		if err := rows.Scan(&s.ID, &s.DeviceName, &s.DeviceType, &s.Browser, &s.OS,
			&s.IPAddress, &s.Country, &s.City, &tokenHash, &lastActive, &createdAt); err != nil {
			continue
		}
		s.IsCurrent = tokenHash == currentTokenHash
		s.LastActive = lastActive.UTC().Format(time.RFC3339)
		s.CreatedAt = createdAt.UTC().Format(time.RFC3339)

		// Mask IP for privacy
		if s.IPAddress != "" {
			parts := strings.Split(s.IPAddress, ".")
			if len(parts) == 4 {
				s.IPAddress = parts[0] + "." + parts[1] + ".*.*"
			}
		}

		sessions = append(sessions, s)
	}
	return sessions, nil
}

// RevokeSession revokes a specific session by ID.
func RevokeSession(ctx context.Context, userID, sessionID string) error {
	if db.Pool == nil {
		return nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	// Get the token hash before revoking (for Redis invalidation)
	var tokenHash string
	err := db.Pool.QueryRow(dbCtx, `
		SELECT token_hash FROM sessions
		WHERE id = $1 AND user_id = $2 AND revoked_at IS NULL`,
		sessionID, userID).Scan(&tokenHash)
	if err != nil {
		return ErrSessionNotFound
	}

	_, err = db.Pool.Exec(dbCtx, `
		UPDATE sessions SET revoked_at = NOW()
		WHERE id = $1 AND user_id = $2`, sessionID, userID)
	if err != nil {
		return err
	}

	// Instant revocation via Redis
	_ = revokeSessionInRedis(ctx, tokenHash)

	return nil
}

// IsSessionRevoked checks if a session has been revoked (instant check via Redis).
func IsSessionRevoked(ctx context.Context, tokenHash string) bool {
	if cache.Client == nil {
		return false
	}

	key := sessionRevokeKeyPrefix + tokenHash
	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	val, err := cache.Client.Exists(rCtx, key).Result()
	if err != nil {
		return false
	}
	return val > 0
}

// MarkSessionRevoked records a session (keyed by its sessions.token_hash, which
// is the refresh-token family id) as revoked in Redis so IsSessionRevoked sees
// it immediately on every replica. Callers that revoke sessions rows directly
// (logout, "sign out other devices", password change) use this; RevokeSession
// and RevokeAllSessions already do it themselves.
func MarkSessionRevoked(ctx context.Context, tokenHash string) error {
	return revokeSessionInRedis(ctx, tokenHash)
}

func revokeSessionInRedis(ctx context.Context, tokenHash string) error {
	if cache.Client == nil || tokenHash == "" {
		return nil
	}

	key := sessionRevokeKeyPrefix + tokenHash
	rCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()

	return cache.Client.Set(rCtx, key, "1", sessionRevokeTTL).Err()
}
