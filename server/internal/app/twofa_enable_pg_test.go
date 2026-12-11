package app

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/auth/authtest"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/security"
)

// totpNow computes the current RFC 6238 code for a base32 secret, so tests can
// answer a 2FA prompt without an authenticator app.
func totpNow(t *testing.T, secret string) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(secret))
	if err != nil {
		t.Fatalf("decode secret: %v", err)
	}
	msg := make([]byte, 8)
	binary.BigEndian.PutUint64(msg, uint64(time.Now().Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg)
	h := mac.Sum(nil)
	off := h[len(h)-1] & 0x0f
	v := (uint32(h[off]&0x7f)<<24 | uint32(h[off+1])<<16 | uint32(h[off+2])<<8 | uint32(h[off+3])) % 1000000
	return fmt.Sprintf("%06d", v)
}

// testEncryptionKey installs a throwaway AES key for encryptSecret.
func testEncryptionKey(t *testing.T) {
	t.Helper()
	prevKey, prevID, prevRing := cfg.EncryptionKey, cfg.EncryptionKeyID, cfg.EncryptionKeyRing
	key := []byte(strings.Repeat("k", 32))
	cfg.EncryptionKey, cfg.EncryptionKeyID = key, "test"
	cfg.EncryptionKeyRing = map[string][]byte{"test": key}
	t.Cleanup(func() { cfg.EncryptionKey, cfg.EncryptionKeyID, cfg.EncryptionKeyRing = prevKey, prevID, prevRing })
}

func quietLogger(t *testing.T) {
	t.Helper()
	prev := logger
	logger = zap.NewNop()
	t.Cleanup(func() { logger = prev })
}

var testRecoveryCodes = []string{"ABCDEFGH", "BCDEFGHA", "CDEFGHAB", "DEFGHABC", "EFGHABCD",
	"FGHABCDE", "GHABCDEF", "HABCDEFG", "A1B2C3D4", "E5F6G7H8"}

func enableTOTP(t *testing.T, userID, secret string) *httptest.ResponseRecorder {
	t.Helper()
	body := fmt.Sprintf(`{"secret":%q,"code":%q,"recovery_codes":["%s"]}`,
		secret, totpNow(t, secret), strings.Join(testRecoveryCodes, `","`))
	r := httptest.NewRequest(http.MethodPost, "/api/security/2fa/enable", strings.NewReader(body))
	r = r.WithContext(context.WithValue(r.Context(), auth.UserIDKey, userID))
	rec := httptest.NewRecorder()
	totpEnableHandler(rec, r)
	return rec
}

// A stolen session must not be able to swap in its own authenticator on an
// account that already has 2FA. That needs no current code, locks the owner
// out, and for an operator passes every later step-up.
func TestTOTPEnableRefusesToReplaceLiveAuthenticator(t *testing.T) {
	authtest.PG(t)
	quietLogger(t)
	testEncryptionKey(t)
	t.Setenv("JWT_SECRET", strings.Repeat("t3st-secret-", 6))
	prevCache := cache.Client
	cache.Client = nil
	t.Cleanup(func() { cache.Client = prevCache })

	uid := authtest.User(t, "twofa@example.test", true)
	owner, err := security.GenerateTOTPSetup("twofa@example.test", "Trims")
	if err != nil {
		t.Fatal(err)
	}
	if rec := enableTOTP(t, uid, owner.Secret); rec.Code != http.StatusOK {
		t.Fatalf("first enable: %d %s", rec.Code, rec.Body.String())
	}
	var stored string
	authtest.Scalar(t, &stored, `SELECT totp_secret FROM users WHERE id = $1`, uid)

	attacker, _ := security.GenerateTOTPSetup("twofa@example.test", "Trims")
	rec := enableTOTP(t, uid, attacker.Secret)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "already enabled") {
		t.Fatalf("second enable: %d %s; want 400 already enabled", rec.Code, rec.Body.String())
	}
	var after string
	authtest.Scalar(t, &after, `SELECT totp_secret FROM users WHERE id = $1`, uid)
	if after != stored {
		t.Fatal("the live authenticator secret was replaced")
	}
	plain, err := decryptSecret(after)
	if err != nil || plain != owner.Secret {
		t.Fatalf("stored secret is not the owner's (err %v)", err)
	}

	// The storage layer refuses too, for two enables that race past the
	// handler's check.
	if err := security.EnableTOTP(context.Background(), uid, "x", testRecoveryCodes); err != security.ErrTOTPAlreadyEnabled {
		t.Fatalf("EnableTOTP over a live secret: %v, want ErrTOTPAlreadyEnabled", err)
	}
}
