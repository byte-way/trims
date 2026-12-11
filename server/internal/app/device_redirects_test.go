package app

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// stubDeviceChecks replaces the network-bound validator and scanner for one test.
//
// The real validator resolves DNS and the real scanner calls Safe Browsing, so tests that
// used them would pass or fail on the network rather than on this code.
func stubDeviceChecks(t *testing.T, flagged map[string]bool) {
	t.Helper()
	prevV, prevS := redirectURLValidator, redirectURLScanner
	t.Cleanup(func() { redirectURLValidator, redirectURLScanner = prevV, prevS })

	redirectURLValidator = func(_ context.Context, raw string) (string, error) {
		switch {
		case strings.HasPrefix(raw, "javascript:"), strings.HasPrefix(raw, "file:"):
			return "", errors.New("Only http and https URLs are allowed")
		case strings.Contains(raw, "127.0.0.1"), strings.Contains(raw, "localhost"):
			return "", errors.New("URLs pointing to private networks are not allowed")
		case !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://"):
			return "", errors.New("URL must start with http:// or https://")
		}
		return raw, nil
	}
	redirectURLScanner = func(_ context.Context, u string) (bool, []string) {
		if flagged[u] {
			return true, []string{"SOCIAL_ENGINEERING"}
		}
		return false, nil
	}
}

func fields(a, i, m, w, l string) (*string, *string, *string, *string, *string, []deviceRedirectField) {
	pa, pi, pm, pw, pl := a, i, m, w, l
	return &pa, &pi, &pm, &pw, &pl, deviceRedirectFields(&pa, &pi, &pm, &pw, &pl)
}

// A YouTube link with every device pointed at google.com.
//
// Every phone and desktop would be sent to Google, so youtube.com is never used by a
// person. That is never what someone means, so it must not save.
func TestDeviceRedirects_RejectsBlanketReplacementOfTheDestination(t *testing.T) {
	stubDeviceChecks(t, nil)
	g := "https://google.com"
	_, _, _, _, _, fs := fields(g, g, g, g, g)

	err := normalizeDeviceRedirects(context.Background(), "https://youtube.com/watch?v=x", false, fs)
	if err == nil {
		t.Fatal("every device redirected to one other site must be rejected: the destination would never be used")
	}
	msg := err.Error()
	if !strings.Contains(msg, "https://google.com") || !strings.Contains(msg, "destination") {
		t.Errorf("the error must name the URL and say the destination would be unused, got %q", msg)
	}
}

// Trailing slashes and host case must not let the same blanket replacement through.
func TestDeviceRedirects_BlanketReplacementIgnoresCosmeticDifferences(t *testing.T) {
	stubDeviceChecks(t, nil)
	_, _, _, _, _, fs := fields("https://google.com", "https://GOOGLE.com/", "https://google.com",
		"https://Google.com", "https://google.com/")
	if err := normalizeDeviceRedirects(context.Background(), "https://youtube.com", false, fs); err == nil {
		t.Fatal("cosmetically different spellings of one URL are still a blanket replacement")
	}
}

// Control for the rejection: a genuine per-OS setup fills all five with different URLs.
// That is the feature working as designed and must be accepted, or the check above is
// just "refuse when all five are filled".
func TestDeviceRedirects_AllowsDistinctPerOSDestinations(t *testing.T) {
	stubDeviceChecks(t, nil)
	_, _, _, _, _, fs := fields(
		"https://play.google.com/store/apps/details?id=app",
		"https://apps.apple.com/app/id1",
		"https://example.com/download/mac",
		"https://example.com/download/windows",
		"https://example.com/download/linux",
	)
	if err := normalizeDeviceRedirects(context.Background(), "https://example.com", false, fs); err != nil {
		t.Fatalf("distinct per-OS destinations are a legitimate setup, got %v", err)
	}
}

// One device class left empty means that device still reaches the destination.
func TestDeviceRedirects_AllowsPartialOverride(t *testing.T) {
	stubDeviceChecks(t, nil)
	g := "https://google.com"
	_, _, _, _, _, fs := fields(g, g, g, g, "")
	if err := normalizeDeviceRedirects(context.Background(), "https://youtube.com", false, fs); err != nil {
		t.Fatalf("Linux still reaches the destination, so this is not a blanket replacement: %v", err)
	}
}

// An override that sends a device where it was already going is dropped. It added a
// branch to the redirect and disabled the redirect cache for nothing.
func TestDeviceRedirects_ClearsOverridesEqualToTheDestination(t *testing.T) {
	stubDeviceChecks(t, nil)
	a, i, _, _, _, fs := fields("https://youtube.com/", "https://apps.apple.com/app/id1", "", "", "")
	if err := normalizeDeviceRedirects(context.Background(), "https://youtube.com", false, fs); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if *a != "" {
		t.Errorf("Android override equal to the destination should be cleared, got %q", *a)
	}
	if *i != "https://apps.apple.com/app/id1" {
		t.Errorf("a real override must be kept, got %q", *i)
	}
}

// These are the values the main destination's validator refuses, and an
// override must refuse them too.
func TestDeviceRedirects_ValidatesLikeTheDestination(t *testing.T) {
	stubDeviceChecks(t, nil)
	for _, bad := range []string{
		"javascript:alert(1)",
		"http://127.0.0.1:8080/admin",
		"http://localhost/",
		"ftp-ish-garbage",
	} {
		_, _, _, _, _, fs := fields("", "", "", bad, "")
		err := normalizeDeviceRedirects(context.Background(), "https://example.com", false, fs)
		if err == nil {
			t.Errorf("override %q must be rejected", bad)
			continue
		}
		if !strings.HasPrefix(err.Error(), "Windows redirect:") {
			t.Errorf("the error must say which override failed, got %q", err.Error())
		}
	}
}

// An override is a destination, so it is scanned like one. Not scanning it made the
// overrides a way to put a flagged URL behind a link that passed the scanner.
func TestDeviceRedirects_ScansOverridesForMalware(t *testing.T) {
	bad := "https://phish.example/login"
	stubDeviceChecks(t, map[string]bool{bad: true})

	_, _, _, _, _, fs := fields("", bad, "", "", "")
	err := normalizeDeviceRedirects(context.Background(), "https://example.com", true, fs)
	if err == nil || !strings.Contains(err.Error(), "iOS redirect") {
		t.Fatalf("a flagged override must be refused and named, got %v", err)
	}

	// The same URL is allowed when the link has opted out of scanning, which is
	// the per-link toggle the main destination already honours.
	_, _, _, _, _, fs = fields("", bad, "", "", "")
	if err := normalizeDeviceRedirects(context.Background(), "https://example.com", false, fs); err != nil {
		t.Fatalf("scanning is off for this link, so the override must not be scanned: %v", err)
	}
}

// Whitespace-only is "no override", not a URL to validate.
func TestDeviceRedirects_BlankMeansNoOverride(t *testing.T) {
	stubDeviceChecks(t, nil)
	a, _, _, _, _, fs := fields("   ", "", "", "", "")
	if err := normalizeDeviceRedirects(context.Background(), "https://example.com", false, fs); err != nil {
		t.Fatalf("a blank override must be accepted as empty: %v", err)
	}
	if *a != "" {
		t.Errorf("a blank override must be normalised to empty, got %q", *a)
	}
}

// A PATCH sends only the fields it changes, so nil pointers are "untouched" and must not
// be treated as empty, or the blanket check could never fire on an edit.
func TestRejectFullOverride_NilIsNotEmptyButNotFilledEither(t *testing.T) {
	g := "https://google.com"
	if err := rejectFullOverride("https://youtube.com", deviceRedirectFields(&g, &g, &g, &g, nil)); err != nil {
		t.Fatalf("an unknown (nil) field must not count as filled: %v", err)
	}
}

func TestCanonicalTarget(t *testing.T) {
	cases := map[string]string{
		"https://Google.com/":       "https://google.com",
		"HTTPS://google.com":        "https://google.com",
		"https://google.com/Path/":  "https://google.com/Path",
		"https://google.com/a?b=C/": "https://google.com/a?b=C",
	}
	for in, want := range cases {
		if got := canonicalTarget(in); got != want {
			t.Errorf("canonicalTarget(%q) = %q, want %q", in, got, want)
		}
	}
	// Path case is significant on most servers and must be preserved.
	if sameRedirectTarget("https://a.com/Page", "https://a.com/page") {
		t.Error("path case is significant; these are different destinations")
	}
}
