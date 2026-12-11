package auth

import (
	"os"
	"strings"
	"testing"
)

// The Google callback's post-login routing depends on order: the oauth_redirect
// cookie is always set (HandleGoogleLogin writes it), so it must not be treated
// as an explicit destination that skips the first-run workspace check, or every
// Google sign-up would land in the app with no workspace.
//
// These pin the precedence.

func TestGoogleLoginDestinationFirstRunGoesToOnboarding(t *testing.T) {
	got := googleLoginDestination("https://trims.app", false)
	want := "https://trims.app/onboarding"
	if got != want {
		t.Fatalf("first-run destination = %q, want %q", got, want)
	}
}

func TestGoogleLoginDestinationReturningUserGoesToApp(t *testing.T) {
	got := googleLoginDestination("https://trims.app", true)
	want := "https://trims.app/?login=success"
	if got != want {
		t.Fatalf("returning-user destination = %q, want %q", got, want)
	}
}

// The cookie exists to return the user to whichever allowlisted frontend origin
// started the flow, so a non-default origin must be preserved in both branches.
func TestGoogleLoginDestinationPreservesOrigin(t *testing.T) {
	const alt = "https://app.staging.trims.app"
	if got := googleLoginDestination(alt, false); got != alt+"/onboarding" {
		t.Errorf("first run: got %q, want %q", got, alt+"/onboarding")
	}
	if got := googleLoginDestination(alt, true); got != alt+"/?login=success" {
		t.Errorf("returning: got %q, want %q", got, alt+"/?login=success")
	}
}

// A trailing slash on the origin must not produce a double slash, which some
// hosts serve as a different path (and which broke the magic-link redirect once
// already).
func TestGoogleLoginDestinationNormalisesTrailingSlash(t *testing.T) {
	if got := googleLoginDestination("https://trims.app/", false); got != "https://trims.app/onboarding" {
		t.Errorf("got %q, want %q", got, "https://trims.app/onboarding")
	}
	if strings.Contains(googleLoginDestination("https://trims.app/", true), "//?login") {
		t.Error("produced a double slash before the query")
	}
}

// An empty origin must fall back rather than emit a relative "/onboarding",
// which would resolve against the API host and 404.
func TestGoogleLoginDestinationFallsBackOnEmptyOrigin(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://fallback.example")
	got := googleLoginDestination("   ", false)
	if got != "https://fallback.example/onboarding" {
		t.Fatalf("got %q, want %q", got, "https://fallback.example/onboarding")
	}
	if strings.HasPrefix(got, "/") {
		t.Error("returned a relative path; it would resolve against the API host")
	}
}

// Guards the assumption the precedence rests on: the redirect allowlist holds
// origins, so a URL carrying a path is not an allowed redirect. That is why the
// cookie can never express a deep link, and therefore why it must not be treated
// as one.
func TestRedirectAllowlistRejectsPaths(t *testing.T) {
	origin := strings.TrimRight(os.Getenv("FRONTEND_URL"), "/")
	if origin == "" {
		t.Skip("FRONTEND_URL not set in this environment")
	}
	if isAllowedRedirect(origin + "/invite/abc") {
		t.Error("a redirect with a path was allowed; the callback's origin-only assumption no longer holds")
	}
}
