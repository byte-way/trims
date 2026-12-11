package app

import (
	"testing"

	"github.com/byte-way/trims/server/internal/links"
)

// Anonymous creates may set only what the public shortener sends.
func TestAnonymousRequestUsesGatedSettings(t *testing.T) {
	days := 3
	plain := ShortenRequest{URL: "https://example.com", CustomCode: "my-link", Title: "t", UTMSource: "x", PublicStats: true}
	if anonymousRequestUsesGatedSettings(&plain) {
		t.Fatal("the homepage shortener's fields (url, customCode) and ungated ones must stay allowed")
	}
	gated := []ShortenRequest{
		{Password: "hunter2"},
		{ExpiresInDays: &days},
		{ExpiresAt: "2030-01-01T00:00:00Z"},
		{ExpiredURL: "https://example.com/gone"},
		{AndroidRedirect: "https://example.com/a"},
		{IOSRedirect: "https://example.com/i"},
		{MacOSRedirect: "https://example.com/m"},
		{WindowsRedirect: "https://example.com/w"},
		{LinuxRedirect: "https://example.com/l"},
		{Proxy: true},
		{Rewrite: true},
		{Image: "https://example.com/og.png"},
		{Video: "https://example.com/v.mp4"},
		{TrackConversion: true},
	}
	for i, req := range gated {
		req.URL = "https://example.com"
		if !anonymousRequestUsesGatedSettings(&req) {
			t.Errorf("case %d (%+v) should need a signed-in plan", i, req)
		}
	}
	geo := ShortenRequest{URL: "https://example.com"}
	geo.GeoRules = append(geo.GeoRules, struct {
		CountryCode    string `json:"countryCode"`
		DestinationURL string `json:"destinationUrl"`
	}{"US", "https://example.com/us"})
	if !anonymousRequestUsesGatedSettings(&geo) {
		t.Error("geo rules should need a signed-in plan")
	}
}

// The main binary installs the full destination check for packages that
// create links without createLinkHandler (the Slack command).
func TestCheckDestinationIsTheCreatePathCheck(t *testing.T) {
	resetRedirectPolicy(t)
	stubDeviceChecks(t, map[string]bool{"http://93.184.216.34/phish": true})

	if got, err := links.CheckDestination(t.Context(), " http://93.184.216.34/ok "); err != nil || got != "http://93.184.216.34/ok" {
		t.Fatalf("a public destination should pass, got %q, %v", got, err)
	}
	for _, bad := range []string{
		"http://93.184.216.34/phish", // flagged by the scanner
		"http://10.0.0.1/",           // private network
		"http://169.254.169.254/latest/meta-data/",
		"javascript:alert(1)",
		"http://localhost/",
	} {
		if _, err := links.CheckDestination(t.Context(), bad); err == nil {
			t.Errorf("CheckDestination(%q) should have failed", bad)
		}
	}
}
