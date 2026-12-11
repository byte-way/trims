package app

import "testing"

// The platform's own hosts often resolve to our origin, so "points to us" would
// verify them for anyone. Custom domains and dashboard domains must refuse them.
func TestIsPlatformDomain(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.BaseURL = "https://api.trims.app"
	t.Setenv("FRONTEND_URL", "https://trims.app")
	t.Setenv("AUTOCERT_EXTRA_HOSTS", "status.example-platform.net")
	t.Setenv("CUSTOM_DOMAIN_CNAME_TARGET", "cname.trims-edge.net.")

	for host, want := range map[string]bool{
		"trims.app":                   true,
		"TRIMS.APP.":                  true,
		"api.trims.app":               true,
		"www.trims.app":               true,
		"login.trims.app":             true,
		"cname.trims-edge.net":        true,
		"x.cname.trims-edge.net":      true,
		"trims-edge.net":              true, // parent of the CNAME target
		"status.example-platform.net": true,
		"35.154.241.169":              true,
		"[2001:db8::1]":               true,
		"go.acme.com":                 false,
		"trims.app.acme.com":          false,
		"nottrims.app":                false,
		"edge.net":                    false,
		"other.example-platform.net":  false,
		"":                            false,
	} {
		if got := isPlatformDomain(host); got != want {
			t.Errorf("isPlatformDomain(%q) = %v, want %v", host, got, want)
		}
	}
}
