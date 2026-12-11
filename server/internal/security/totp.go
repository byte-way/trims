package security

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"

	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

// 2Fa (totp)
//
// Implements Time-based One-Time Password (TOTP) per RFC 6238.
// - Generate secret -> QR code data for authenticator app
// - Store encrypted TOTP secret (AES-256) using existing encryptSecret
// - Verify 6-digit code (30s window + 1 step tolerance)
// - Recovery codes: 10 random, stored as bcrypt hashes
//
// We implement TOTP directly using HMAC-SHA1 (per RFC) to avoid adding
// an external dependency. The algorithm is straightforward:
// HMAC-SHA1(secret, time_step) -> dynamic truncation -> 6-digit code.

const (
	totpPeriod        = 30 // seconds
	totpDigits        = 6
	totpSkew          = 2  // ±2 steps (±60s) tolerance for clock drift
	totpSecretLen     = 20 // 160 bits
	recoveryCodeCount = 10
	recoveryCodeLen   = 8 // characters
)

// TOTPSetupResult contains the data needed to set up TOTP.
type TOTPSetupResult struct {
	Secret        string   `json:"secret"`         // Base32-encoded secret
	QRCodeURI     string   `json:"qr_code_uri"`    // otpauth:// URI for QR code
	RecoveryCodes []string `json:"recovery_codes"` // Plaintext recovery codes (show once)
}

// GenerateTOTPSetup creates a new TOTP secret and recovery codes for a user.
// The secret is returned in plaintext for QR code generation but should be
// encrypted before storage.
func GenerateTOTPSetup(email, issuer string) (TOTPSetupResult, error) {
	// Generate random secret
	secretBytes := make([]byte, totpSecretLen)
	if _, err := rand.Read(secretBytes); err != nil {
		return TOTPSetupResult{}, fmt.Errorf("generate secret: %w", err)
	}

	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(secretBytes)

	if issuer == "" {
		issuer = "Trims"
	}

	// Build otpauth URI
	uri := fmt.Sprintf("otpauth://totp/%s:%s?secret=%s&issuer=%s&digits=%d&period=%d",
		issuer, email, secret, issuer, totpDigits, totpPeriod)

	// Generate recovery codes
	codes := make([]string, recoveryCodeCount)
	for i := 0; i < recoveryCodeCount; i++ {
		code, err := generateRecoveryCode()
		if err != nil {
			return TOTPSetupResult{}, fmt.Errorf("generate recovery code: %w", err)
		}
		codes[i] = code
	}

	return TOTPSetupResult{
		Secret:        secret,
		QRCodeURI:     uri,
		RecoveryCodes: codes,
	}, nil
}

// VerifyTOTP verifies a 6-digit TOTP code against the given secret.
// Allows ±2 step tolerance (±60 seconds) to absorb minor clock drift between
// the server and the user's authenticator device.
func VerifyTOTP(secret, code string) bool {
	// Normalize the submitted code: authenticator apps display codes grouped
	// as "123 456", and users frequently type or paste the space. Strip all
	// whitespace so a correct code isn't rejected on a length check.
	code = strings.Join(strings.Fields(code), "")
	if len(code) != totpDigits {
		return false
	}

	secretBytes, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(
		strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return false
	}

	now := time.Now().Unix()

	// Check current period and ±1 step
	for i := -totpSkew; i <= totpSkew; i++ {
		timeStep := (now / int64(totpPeriod)) + int64(i)
		expected := generateTOTPCode(secretBytes, timeStep)
		if expected == code {
			return true
		}
	}

	return false
}

// generateTOTPCode computes a TOTP code for the given secret and time step.
func generateTOTPCode(secret []byte, timeStep int64) string {
	// Convert time step to big-endian 8-byte value
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, uint64(timeStep))

	// HMAC-SHA1
	mac := hmac.New(sha1.New, secret)
	mac.Write(msg)
	hash := mac.Sum(nil)

	// Dynamic truncation
	offset := hash[len(hash)-1] & 0x0f
	code := int64(hash[offset]&0x7f)<<24 |
		int64(hash[offset+1]&0xff)<<16 |
		int64(hash[offset+2]&0xff)<<8 |
		int64(hash[offset+3]&0xff)

	// Modulo to get the desired number of digits
	otp := code % int64(math.Pow10(totpDigits))

	return fmt.Sprintf("%0*d", totpDigits, otp)
}

// ValidRecoveryCodeSet reports whether codes look exactly like a set this
// package generated: recoveryCodeCount distinct codes of recoveryCodeLen
// characters from the generator's alphabet. Used to refuse client-chosen codes
// such as ["a"], which would make the account's recovery path guessable.
func ValidRecoveryCodeSet(codes []string) bool {
	if len(codes) != recoveryCodeCount {
		return false
	}
	seen := map[string]bool{}
	for _, c := range codes {
		c = strings.ToUpper(strings.TrimSpace(c))
		if len(c) != recoveryCodeLen || seen[c] {
			return false
		}
		for _, ch := range c {
			if !(ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9') {
				return false
			}
		}
		seen[c] = true
	}
	return true
}

// generateRecoveryCode creates a random alphanumeric recovery code.
func generateRecoveryCode() (string, error) {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, recoveryCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = charset[int(b[i])%len(charset)]
	}
	// Format: XXXX-XXXX
	code := string(b[:4]) + "-" + string(b[4:])
	return code, nil
}

// Database operations

// EnableTOTP stores the encrypted TOTP secret and recovery codes for a user.
// Recovery codes are bcrypt-hashed in parallel before the DB transaction
// starts: each hash is ~300ms of CPU, so hashing 10 of them serially inside
// the standard 3-second query timeout races the deadline and 500s. Precompute
// the hashes without a DB context, then persist in one transaction.
func EnableTOTP(ctx context.Context, userID, encryptedSecret string, recoveryCodes []string) error {
	type hashResult struct {
		hash []byte
		err  error
	}
	results := make(chan hashResult, len(recoveryCodes))
	for _, code := range recoveryCodes {
		normalized := strings.ToUpper(strings.ReplaceAll(code, "-", ""))
		go func(input string) {
			h, err := bcrypt.GenerateFromPassword([]byte(input), bcrypt.DefaultCost)
			results <- hashResult{hash: h, err: err}
		}(normalized)
	}
	hashes := make([][]byte, 0, len(recoveryCodes))
	for range recoveryCodes {
		r := <-results
		if r.err != nil {
			return fmt.Errorf("hash recovery code: %w", r.err)
		}
		hashes = append(hashes, r.hash)
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(dbCtx)

	// Store encrypted TOTP secret. Only while 2FA is off: replacing a live
	// authenticator must go through Disable, which asks for a current code. The
	// condition sits in the UPDATE so two racing enables cannot both pass a
	// separate check.
	tag, err := tx.Exec(dbCtx, `
		UPDATE users SET
			totp_secret = $2,
			totp_enabled = TRUE,
			totp_verified_at = NOW(),
			updated_at = NOW()
		WHERE id = $1 AND NOT COALESCE(totp_enabled, false)`, userID, encryptedSecret)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTOTPAlreadyEnabled
	}

	// Delete any existing recovery codes
	_, err = tx.Exec(dbCtx, `DELETE FROM totp_recovery_codes WHERE user_id = $1`, userID)
	if err != nil {
		return err
	}

	// Persist the precomputed recovery-code hashes
	for _, hash := range hashes {
		_, err = tx.Exec(dbCtx, `
			INSERT INTO totp_recovery_codes (user_id, code_hash)
			VALUES ($1, $2)`, userID, string(hash))
		if err != nil {
			return err
		}
	}

	return tx.Commit(dbCtx)
}

// DisableTOTP removes TOTP from a user's account.
func DisableTOTP(ctx context.Context, userID string) error {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return err
	}
	defer tx.Rollback(dbCtx)

	_, err = tx.Exec(dbCtx, `
		UPDATE users SET
			totp_secret = NULL,
			totp_enabled = FALSE,
			totp_verified_at = NULL,
			updated_at = NOW()
		WHERE id = $1`, userID)
	if err != nil {
		return err
	}

	_, _ = tx.Exec(dbCtx, `DELETE FROM totp_recovery_codes WHERE user_id = $1`, userID)

	if commitErr := tx.Commit(dbCtx); commitErr != nil {
		return commitErr
	}

	_ = CreateSecurityAlert(ctx, &userID, "totp_disabled", "medium",
		"Two-factor authentication disabled",
		"TOTP has been disabled on your account",
		map[string]any{"user_id": userID})

	return nil
}

// GetTOTPSecret retrieves the encrypted TOTP secret for a user.
func GetTOTPSecret(ctx context.Context, userID string) (string, bool, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var secret *string
	var enabled bool
	err := db.Pool.QueryRow(dbCtx, `
		SELECT totp_secret, totp_enabled FROM users WHERE id = $1`,
		userID).Scan(&secret, &enabled)
	if err != nil {
		return "", false, err
	}
	if secret == nil {
		return "", enabled, nil
	}
	return *secret, enabled, nil
}

// VerifyRecoveryCode checks a recovery code and marks it as used.
func VerifyRecoveryCode(ctx context.Context, userID, code string) (bool, error) {
	normalized := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", ""))
	if normalized == "" {
		return false, nil
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	rows, err := db.Pool.Query(dbCtx, `
		SELECT id, code_hash FROM totp_recovery_codes
		WHERE user_id = $1 AND used_at IS NULL`, userID)
	if err != nil {
		return false, err
	}
	defer rows.Close()

	for rows.Next() {
		var id, hash string
		if err := rows.Scan(&id, &hash); err != nil {
			continue
		}
		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(normalized)) == nil {
			_, err = db.Pool.Exec(dbCtx, `
				UPDATE totp_recovery_codes SET used_at = NOW() WHERE id = $1`, id)
			if err != nil {
				zap.L().Warn("failed to mark recovery code as used", zap.Error(err))
			}
			return true, nil
		}
	}

	return false, nil
}

// RegenerateRecoveryCodes replaces every recovery code of a user who has 2FA
// on with a fresh set and returns the new plaintext codes (shown once). Old
// codes, used or not, stop working. Returns ErrTOTPNotEnabled when 2FA is off.
func RegenerateRecoveryCodes(ctx context.Context, userID string) ([]string, error) {
	codes := make([]string, recoveryCodeCount)
	for i := range codes {
		c, err := generateRecoveryCode()
		if err != nil {
			return nil, fmt.Errorf("generate recovery code: %w", err)
		}
		codes[i] = c
	}
	hashes, err := hashRecoveryCodes(codes)
	if err != nil {
		return nil, err
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	tx, err := db.Pool.Begin(dbCtx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(dbCtx)

	var enabled bool
	if err := tx.QueryRow(dbCtx,
		`SELECT COALESCE(totp_enabled, false) FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&enabled); err != nil {
		return nil, err
	}
	if !enabled {
		return nil, ErrTOTPNotEnabled
	}
	if _, err := tx.Exec(dbCtx, `DELETE FROM totp_recovery_codes WHERE user_id = $1`, userID); err != nil {
		return nil, err
	}
	for _, h := range hashes {
		if _, err := tx.Exec(dbCtx,
			`INSERT INTO totp_recovery_codes (user_id, code_hash) VALUES ($1, $2)`, userID, string(h)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(dbCtx); err != nil {
		return nil, err
	}
	_ = CreateSecurityAlert(ctx, &userID, "totp_recovery_codes_regenerated", "medium",
		"Two-factor recovery codes regenerated",
		"New recovery codes were generated for your account. The previous codes no longer work.",
		map[string]any{"user_id": userID})
	return codes, nil
}

// ErrTOTPNotEnabled is returned when an operation needs 2FA to be on.
var ErrTOTPNotEnabled = errors.New("2FA is not enabled")

// ErrTOTPAlreadyEnabled is returned by EnableTOTP when 2FA is already on (or
// the user does not exist): a new secret is never written over a live one.
var ErrTOTPAlreadyEnabled = errors.New("2FA is already enabled")

// hashRecoveryCodes bcrypt-hashes codes in parallel (see EnableTOTP for why).
func hashRecoveryCodes(codes []string) ([][]byte, error) {
	type hashResult struct {
		hash []byte
		err  error
	}
	results := make(chan hashResult, len(codes))
	for _, code := range codes {
		normalized := strings.ToUpper(strings.ReplaceAll(code, "-", ""))
		go func(input string) {
			h, err := bcrypt.GenerateFromPassword([]byte(input), bcrypt.DefaultCost)
			results <- hashResult{hash: h, err: err}
		}(normalized)
	}
	hashes := make([][]byte, 0, len(codes))
	for range codes {
		r := <-results
		if r.err != nil {
			return nil, fmt.Errorf("hash recovery code: %w", r.err)
		}
		hashes = append(hashes, r.hash)
	}
	return hashes, nil
}

// RemainingRecoveryCodes returns the count of unused recovery codes.
func RemainingRecoveryCodes(ctx context.Context, userID string) (int, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var count int
	err := db.Pool.QueryRow(dbCtx, `
		SELECT COUNT(*) FROM totp_recovery_codes
		WHERE user_id = $1 AND used_at IS NULL`, userID).Scan(&count)
	return count, err
}
