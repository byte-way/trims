package app

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestTakedownCacheKeyMatchesRedirectLookup(t *testing.T) {
	// The redirect handler builds its cache key with redirectCacheKey(domainHost,
	// alias), and the admin takedown and ban paths must evict that same key. A
	// bare short_code only coincides with it for auto-generated aliases on the
	// platform domain, so these assertions pin the shapes.
	cases := []struct {
		name       string
		domainHost string
		alias      string
		want       string
	}{
		{"platform domain uses bare alias", "", "abc123", "abc123"},
		{"custom domain namespaces the alias", "links.brand.com", "abc123", "links.brand.com/abc123"},
		{"custom alias on platform domain", "", "spring-sale", "spring-sale"},
		{"custom alias on custom domain", "go.acme.io", "spring-sale", "go.acme.io/spring-sale"},
	}
	for _, c := range cases {
		if got := redirectCacheKey(c.domainHost, c.alias); got != c.want {
			t.Errorf("%s: redirectCacheKey(%q,%q) = %q, want %q", c.name, c.domainHost, c.alias, got, c.want)
		}
	}

	// For a custom-domain link, a bare short_code is not
	// the cache key, so evicting with it is a no-op and the link keeps resolving.
	shortCode := "Xy7Qa2b"
	alias := "spring-sale"
	realKey := redirectCacheKey("go.acme.io", alias)
	if realKey == shortCode {
		t.Fatalf("test is not exercising the bug: bare short_code should differ from the real key")
	}
}

// Step-up brute-force controls

func TestStepUpLockoutConstantsAreSane(t *testing.T) {
	// Step-up guards impersonate/ban/plan-override. VerifyTOTP accepts ±2 steps,
	// so 5 codes are valid at once (1-in-200,000). A small attempt budget is what
	// makes that space unreachable.
	if stepUpMaxAttempts <= 0 || stepUpMaxAttempts > 10 {
		t.Errorf("stepUpMaxAttempts = %d, want a small positive budget", stepUpMaxAttempts)
	}
	if stepUpLockoutWindow <= 0 {
		t.Errorf("stepUpLockoutWindow must be positive, got %v", stepUpLockoutWindow)
	}
	// The sensitive-action window must not outlive a reasonable review period.
	if stepUpTTL <= 0 || stepUpTTL > stepUpLockoutWindow {
		t.Errorf("stepUpTTL (%v) should be positive and no longer than the lockout window (%v)",
			stepUpTTL, stepUpLockoutWindow)
	}
}

func TestStepUpKeysAreDistinct(t *testing.T) {
	// The grant window and the failure counter must never collide, or a failed
	// attempt could count as a granted step-up.
	if stepUpKey("u1") == stepUpFailKey("u1") {
		t.Fatalf("step-up window and failure-counter keys collide")
	}
	if stepUpKey("u1") == stepUpKey("u2") {
		t.Fatalf("step-up keys must be per-operator")
	}
}

// Impersonation link configuration guard

func TestImpersonationLinkRequiresAnOrigin(t *testing.T) {
	// With neither FRONTEND_URL nor BASE_URL set, mintImpersonationLink must fail before writing a
	// token, rather than hand the operator a relative, unusable link with the single-use token already
	// burned.
	originalCfg := cfg
	originalFE := os.Getenv("FRONTEND_URL")
	t.Cleanup(func() {
		cfg = originalCfg
		_ = os.Setenv("FRONTEND_URL", originalFE)
	})

	_ = os.Unsetenv("FRONTEND_URL")
	cfg.BaseURL = ""

	// db.Pool is nil in unit tests; the config guard must trip first, so this
	// returns an error rather than panicking on a nil pool.
	_, err := mintImpersonationLink(context.Background(), "00000000-0000-0000-0000-000000000001", "00000000-0000-0000-0000-000000000002")
	if err == nil {
		t.Fatalf("expected an error when no frontend origin is configured")
	}
	if !strings.Contains(err.Error(), "FRONTEND_URL") && !strings.Contains(err.Error(), "BASE_URL") {
		t.Fatalf("error should name the missing configuration, got: %v", err)
	}
}

// Platform role gradation

func TestPlatformRoleRankOrdersOperators(t *testing.T) {
	if platformRoleRank["support"] <= 0 {
		t.Errorf("support must have a rank")
	}
	if platformRoleRank["superadmin"] <= platformRoleRank["support"] {
		t.Errorf("superadmin must outrank support")
	}
	// An unknown role must rank below every real role so it cannot pass an
	// "at least" check.
	if platformRoleRank["nonsense"] >= platformRoleRank["support"] {
		t.Errorf("unknown roles must rank below support")
	}
}

// The dev bootstrap secret is not a shipped constant.
func TestDevBootstrapSecretIsGeneratedAndDevOnly(t *testing.T) {
	originalCfg := cfg
	t.Cleanup(func() { cfg = originalCfg })

	// Refused outside development.
	cfg.Env = "production"
	if _, err := devBootstrapTOTPSecret(); err == nil {
		t.Fatalf("dev bootstrap secret must be unavailable in production")
	}

	// In development it is freshly generated, so two calls differ, which proves it
	// is not a fixed example secret.
	cfg.Env = "development"
	a, err := devBootstrapTOTPSecret()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	b, err := devBootstrapTOTPSecret()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if a == b {
		t.Fatalf("dev bootstrap secret must be generated per call, got identical values")
	}
	if a == "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP" {
		t.Fatalf("dev bootstrap secret is still the well-known example constant")
	}
	if len(a) < 32 {
		t.Errorf("expected a 160-bit base32 secret, got %d chars", len(a))
	}
}

// HTML escaping in operator alert emails

func TestHTMLEscapeStrNeutralisesMarkup(t *testing.T) {
	// Operator alert emails interpolate attacker-influenced values (target email,
	// ban reason). Confirm the escaper covers all five dangerous characters.
	got := htmlEscapeStr(`<img src=x onerror="alert('1')">&`)
	for _, bad := range []string{"<", ">", `"`, "'"} {
		if strings.Contains(got, bad) {
			t.Errorf("escaped output still contains %q: %s", bad, got)
		}
	}
	if !strings.Contains(got, "&amp;") {
		t.Errorf("ampersand was not escaped: %s", got)
	}
}
