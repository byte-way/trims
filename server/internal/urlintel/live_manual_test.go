package urlintel

import (
	"os"
	"strings"
	"testing"

	"go.uber.org/zap"
)

// Loads the real downloaded blocklists and reports what they contain.
//
// Skipped unless URLINTEL_MALWARE_DOMAINS_FILE points at a real file, so it never
// runs in CI. Its job is to answer the question a unit test cannot: does the actual
// upstream file parse into a usable set, or has the format drifted?
//
//	go test ./internal/urlintel/ -run TestLiveBlocklists -v
func TestLiveBlocklists(t *testing.T) {
	malware := strings.TrimSpace(os.Getenv("URLINTEL_MALWARE_DOMAINS_FILE"))
	phishing := strings.TrimSpace(os.Getenv("URLINTEL_PHISHING_DOMAINS_FILE"))
	if malware == "" && phishing == "" {
		t.Skip("set URLINTEL_MALWARE_DOMAINS_FILE / URLINTEL_PHISHING_DOMAINS_FILE to run")
	}

	c := New(zap.NewNop())
	if !c.Enabled() {
		t.Fatal("no lists loaded - the files exist but parsed to nothing, so the " +
			"upstream format has probably changed")
	}
	stats := c.Stats()
	t.Logf("loaded: malware=%v phishing=%v", stats["malware_domains"], stats["phishing_domains"])

	// A real list is large. A few hundred entries means we parsed a fragment.
	for _, k := range []string{"malware_domains", "phishing_domains"} {
		if n, ok := stats[k].(int); ok && n > 0 && n < 1000 {
			t.Errorf("%s = %d, suspiciously small for a real feed", k, n)
		}
	}

	// Domains we must never block. If any of these match, the parent-domain walk
	// or the list itself is broken, and blocking them would be catastrophic.
	for _, safe := range []string{
		"https://google.com/", "https://www.google.com/search?q=x",
		"https://github.com/user/repo", "https://docs.google.com/document/d/abc",
		"https://youtube.com/watch?v=x", "https://amazon.com/", "https://trims.app/",
		"https://apple.com/", "https://microsoft.com/", "https://wikipedia.org/",
	} {
		if v := c.Check(safe); v.Blocked {
			t.Errorf("FALSE POSITIVE: %s blocked by %q (%v)", safe, v.MatchedHost, v.Categories)
		}
	}

	// Sanity-check that matching works at all, using an entry taken from the list
	// itself. Without this the test would pass on an empty set.
	c.mu.RLock()
	set := c.malware
	if !set.loaded() {
		set = c.phishing
	}
	c.mu.RUnlock()
	var sample string
	for h := range set.hosts {
		sample = h
		break
	}
	if sample == "" {
		t.Fatal("no sample entry available")
	}
	if v := c.Check("http://" + sample + "/some/path"); !v.Blocked {
		t.Errorf("listed host %q was not blocked - matching is broken", sample)
	} else {
		t.Logf("sample entry %q correctly blocked as %v", sample, v.Categories)
	}
	// And a subdomain of it, which is the case that matters in practice.
	if v := c.Check("http://login." + sample + "/verify"); !v.Blocked {
		t.Errorf("subdomain of listed host %q was not blocked", sample)
	}
}
