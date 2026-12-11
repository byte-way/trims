package app

import (
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/security"
)

func TestLikeContainsEscapesWildcards(t *testing.T) {
	cases := map[string]string{
		"bob":        "%bob%",
		"100%":       `%100\%%`,
		"a_b":        `%a\_b%`,
		`back\slash`: `%back\\slash%`,
		"  pad  ":    "%pad%",
	}
	for in, want := range cases {
		if got := likeContains(in); got != want {
			t.Errorf("likeContains(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsUUID(t *testing.T) {
	if !isUUID("3f1c2b8e-1d2a-4b9c-8e7f-0a1b2c3d4e5f") {
		t.Fatal("valid uuid rejected")
	}
	for _, bad := range []string{"", "x", "1 OR 1=1", "3f1c2b8e-1d2a-4b9c-8e7f"} {
		if isUUID(bad) {
			t.Errorf("isUUID(%q) = true", bad)
		}
	}
}

func TestMaskPromoCode(t *testing.T) {
	if got := maskPromoCode("LAUNCH50"); got != "LA••••••" {
		t.Errorf("got %q", got)
	}
	if got := maskPromoCode("AB"); got != "••" {
		t.Errorf("short code leaked: %q", got)
	}
}

func TestImpersonationBlocksSensitiveActions(t *testing.T) {
	blocked := [][2]string{
		{"/api/security/password", "POST"},
		{"/api/security/2fa/disable", "POST"},
		{"/api/keys", "POST"},
		{"/api/tokens/abc", "DELETE"},
		{"/api/billing/checkout", "POST"},
		{"/api/users/me", "PATCH"},
		{"/api/users/me/delete-code", "POST"},
		{"/api/admin/overview", "GET"},
	}
	for _, c := range blocked {
		if !auth.ImpersonationBlocked(c[0], c[1]) {
			t.Errorf("%s %s should be blocked while impersonating", c[1], c[0])
		}
	}
	allowed := [][2]string{
		{"/api/users/me", "GET"},
		{"/api/links", "GET"},
		{"/api/links", "POST"},
		{"/api/analytics/summary", "GET"},
	}
	for _, c := range allowed {
		if auth.ImpersonationBlocked(c[0], c[1]) {
			t.Errorf("%s %s should be allowed while impersonating", c[1], c[0])
		}
	}
}

func TestValidRecoveryCodeSetRejectsChosenCodes(t *testing.T) {
	if security.ValidRecoveryCodeSet([]string{"a"}) {
		t.Fatal("a single short code was accepted")
	}
	good := []string{"ABCDEFGH", "BCDEFGHA", "CDEFGHAB", "DEFGHABC", "EFGHABCD",
		"FGHABCDE", "GHABCDEF", "HABCDEFG", "A1B2C3D4", "E5F6G7H8"}
	if !security.ValidRecoveryCodeSet(good) {
		t.Fatal("a well-formed set was rejected")
	}
	dup := append([]string{}, good...)
	dup[9] = dup[0]
	if security.ValidRecoveryCodeSet(dup) {
		t.Fatal("duplicate codes accepted")
	}
}
