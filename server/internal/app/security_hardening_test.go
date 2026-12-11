package app

import (
	"github.com/byte-way/trims/server/internal/security"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// TestValidateLinkPassword pins the contract: a link password is a shared secret,
// not a credential, so nothing about its shape is rejected.
//
// This replaces TestValidatePasswordComplexity, which asserted the opposite,
// that "weak" must fail. It failed for being under 12 characters and lacking a
// digit and a symbol, rules that only ever applied to link passwords and were
// stricter than the ones guarding a Trims account.
func TestValidateLinkPassword(t *testing.T) {
	accepted := []struct{ name, secret string }{
		{"short and lowercase", "abc"},
		{"single character", "x"},
		{"a real campaign name", "spring2026"},
		{"digits only", "0000"},
		{"no symbol, no upper", "letmein"},
		{"spaces preserved", "  two words  "},
		{"quotes and ampersands", `a b "c" 'd' &e=f?g#h`},
		{"non-latin script", "\u795e\u6a23\u306e\u30d1\u30b9"},
		{"emoji", "\U0001F510\U0001F510"},
		{"71 bytes, under bcrypt's limit", "A1!" + strings.Repeat("x", 68)},
		{"72 bytes, exactly at it", "A1!" + strings.Repeat("x", 69)},
		{"73 bytes, past it", "A1!" + strings.Repeat("x", 70)},
		{"512 bytes", strings.Repeat("p", 512)},
		{"at the abuse ceiling", strings.Repeat("q", maxLinkPasswordBytes)},
	}
	for _, tc := range accepted {
		if err := validateLinkPassword(tc.secret); err != nil {
			t.Errorf("%s: expected acceptance, got %v", tc.name, err)
		}
	}

	if err := validateLinkPassword(""); err == nil {
		t.Error("empty password should be rejected: absent means unprotected")
	}
	if err := validateLinkPassword(strings.Repeat("q", maxLinkPasswordBytes+1)); err == nil {
		t.Error("past the abuse ceiling should be rejected")
	}
}

// TestLinkPasswordRoundTripsAnyShape checks the hasher agrees with the validator:
// every secret the validator accepts must also verify against its own hash. The
// long cases exercise bcryptSecret's SHA-256 pre-hash, which has to take the same
// branch when hashing and when verifying or the password would never match.
func TestLinkPasswordRoundTripsAnyShape(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.PasswordPepper = "pepper-value"

	secrets := []string{
		"x",
		"spring2026",
		"  two words  ",
		"\u795e\u6a23\u306e\u30d1\u30b9",
		"\U0001F510",
		"A1!" + strings.Repeat("x", 69), // 72 bytes
		"A1!" + strings.Repeat("x", 70), // 73 bytes, pre-hashed
		strings.Repeat("\u795e", 100),   // 300 bytes of multi-byte runes
		strings.Repeat("z", maxLinkPasswordBytes),
	}
	for _, algo := range []string{"bcrypt", "argon2id"} {
		cfg.PasswordHashAlgorithm = algo
		for _, secret := range secrets {
			hash, err := hashPasswordSecure(secret)
			if err != nil {
				t.Fatalf("%s: hash %d-byte secret: %v", algo, len(secret), err)
			}
			if err := verifyPasswordSecure(hash, secret); err != nil {
				t.Errorf("%s: %d-byte secret did not verify against its own hash: %v", algo, len(secret), err)
			}
			// Pre-hashing must not collapse distinct secrets into one hash.
			if err := verifyPasswordSecure(hash, secret+"Z"); err == nil {
				t.Errorf("%s: %d-byte secret verified against a different password", algo, len(secret))
			}
		}
	}
}

func TestHashAndVerifyPasswordArgon2(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.PasswordHashAlgorithm = "argon2id"
	cfg.PasswordPepper = "pepper-value"

	hash, err := hashPasswordSecure("StrongPass1!")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if err := verifyPasswordSecure(hash, "StrongPass1!"); err != nil {
		t.Fatalf("verify password: %v", err)
	}
	if err := verifyPasswordSecure(hash, "WrongPass1!"); err == nil {
		t.Fatalf("expected mismatched password to fail")
	}
}

func TestIPBlacklistMiddleware(t *testing.T) {
	original := cfg
	originalLogger := logger
	t.Cleanup(func() {
		cfg = original
		logger = originalLogger
	})
	logger = zap.NewNop()
	cfg.IPBlacklistCIDRs = security.ParseCIDRList("203.0.113.5/32")

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := ipBlacklistMiddleware(next)

	req := httptest.NewRequest(http.MethodGet, "/api/links", nil)
	req.RemoteAddr = "203.0.113.5:12345"
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected forbidden, got %d", rr.Code)
	}
}

func TestCORSPreflightRejectsDisallowedMethod(t *testing.T) {
	original := cfg
	originalLogger := logger
	t.Cleanup(func() {
		cfg = original
		logger = originalLogger
	})
	logger = zap.NewNop()
	cfg.CORSOrigins = []string{"https://app.example.com"}
	cfg.CORSAllowedMethods = []string{"GET", "POST"}
	cfg.CORSAllowedHeaders = []string{"Content-Type"}
	cfg.CORSAllowCredentials = true
	cfg.Env = "production"

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := corsMiddleware(next)

	req := httptest.NewRequest(http.MethodOptions, "/api/links", nil)
	req.Header.Set("Origin", "https://app.example.com")
	req.Header.Set("Access-Control-Request-Method", "DELETE")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	if rr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected %d, got %d", http.StatusMethodNotAllowed, rr.Code)
	}
}
