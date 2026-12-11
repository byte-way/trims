package app

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Alias validation on reflected/queried paths

func TestValidateAliasRejectsHostileInput(t *testing.T) {
	bad := []string{
		`"><script>alert(1)</script>`,
		"../../etc/passwd",
		"has space",
		"semi;colon",
		"",
	}
	for _, b := range bad {
		if err := validateAlias(b, true); err == nil {
			t.Errorf("validateAlias(%q) should have failed", b)
		}
	}
	for _, good := range []string{"abc123", "A-b_9"} {
		if err := validateAlias(good, true); err != nil {
			t.Errorf("validateAlias(%q) unexpectedly failed: %v", good, err)
		}
	}
}

func resetRedirectPolicy(t *testing.T) {
	t.Helper()
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.RedirectDomainBlacklist = nil
	cfg.RedirectWhitelistOnly = false
}

// Every destination validator refuses the ranges the SSRF dial guard refuses.
// A/B, rotation, device, geo and expired URLs go through validateRedirectURL* only.
func TestRedirectValidationRefusesReservedAndTransitionRanges(t *testing.T) {
	resetRedirectPolicy(t)
	for _, bad := range []string{
		"http://100.64.0.1/",            // CGNAT
		"http://100.100.100.200/latest", // a cloud metadata service inside CGNAT
		"http://0.1.2.3/",               // 0.0.0.0/8
		"http://198.18.0.1/",            // benchmarking
		"http://240.0.0.1/",             // reserved
		"http://[64:ff9b::a9fe:a9fe]/",  // NAT64 -> 169.254.169.254
		"http://[2002:7f00:1::1]/",      // 6to4 -> 127.0.0.1
		"http://[fec0::1]/",             // site-local
		"http://[::ffff:10.0.0.1]/",     // IPv4-mapped private
	} {
		if _, err := validateRedirectURL(bad); err == nil {
			t.Errorf("validateRedirectURL(%q) should have been rejected", bad)
		}
	}
	for _, ok := range []string{"https://example.com/x", "http://8.8.8.8/", "http://[2606:4700:4700::1111]/"} {
		if _, err := validateRedirectURL(ok); err != nil {
			t.Errorf("validateRedirectURL(%q) should pass, got %v", ok, err)
		}
	}
}

// Trailing dots and the IPv4 spellings browsers accept do not slip past the
// destination checks.
func TestRedirectValidationNormalisesHosts(t *testing.T) {
	resetRedirectPolicy(t)
	cfg.RedirectDomainBlacklist = []string{"blocked.example"}
	for _, bad := range []string{
		"http://localhost./",
		"http://app.internal./",
		"https://blocked.example./phish",
		"https://www.blocked.example./phish",
		"http://127.1/",
		"http://2130706433/",
		"http://0x7f000001/",
		"http://0x7f.0.0.1/",
		"http://0177.0.0.1/",
		"http://127.0.0.1./",
		"http://169.254.43518/",
	} {
		if _, err := validateRedirectURL(bad); err == nil {
			t.Errorf("validateRedirectURL(%q) should have been rejected", bad)
		}
	}
	for _, ok := range []string{"https://example.com./", "https://1password.com/", "https://x.123abc/", "http://93.184.216.34/"} {
		if _, err := validateRedirectURL(ok); err != nil {
			t.Errorf("validateRedirectURL(%q) should pass, got %v", ok, err)
		}
	}
}

func TestHostEndsInNumber(t *testing.T) {
	for host, want := range map[string]bool{
		"127.1": true, "2130706433": true, "0x7f000001": true, "a.0x": true, "example.123": true, "1.2.3.4.": true,
		"example.com": false, "1password.com": false, "x.123abc": false, "0xg": false, "": false,
	} {
		if got := hostEndsInNumber(host); got != want {
			t.Errorf("hostEndsInNumber(%q) = %v, want %v", host, got, want)
		}
	}
}

// A short link on a platform-owned path can never resolve. web/src/middleware.ts asks
// shortCodeFor() whether a path is a short code, and that returns null for anything in
// RESERVED_SEGMENTS, so the request is served as an app page and no lookup happens.
//
// So validateAlias must reserve every one of those segments. A shorter Go list would
// let check-alias answer "available" for /blog, the create path store it, and the user
// hold a link that is never served.
//
// Two lists in two languages cannot be kept in step by good intentions, so this test
// reads the TypeScript one and fails when it gains a segment Go does not reserve.

var tsStringLiteral = regexp.MustCompile(`"([^"]+)"`)

// frontendReservedSegments extracts RESERVED_SEGMENTS from src/lib/shortlink-routes.ts.
func frontendReservedSegments(t *testing.T) []string {
	t.Helper()

	raw, err := os.ReadFile("../../../web/src/lib/shortlink-routes.ts")
	if os.IsNotExist(err) {
		// The backend deploys from a repo without the frontend (byte-way/test-trims).
		// The check runs wherever both halves are checked out together.
		t.Skip("src/lib/shortlink-routes.ts is not in this checkout")
	}
	if err != nil {
		t.Fatalf("cannot read the frontend route table: %v", err)
	}
	src := string(raw)

	const marker = "RESERVED_SEGMENTS = ["
	start := strings.Index(src, marker)
	if start < 0 {
		t.Fatal("RESERVED_SEGMENTS not found; if it was renamed, this test must follow")
	}
	start += len(marker)
	end := strings.Index(src[start:], "]")
	if end < 0 {
		t.Fatal("could not find the end of the RESERVED_SEGMENTS array")
	}
	body := src[start : start+end]

	// Drop // comments first: the array is commented per group, and those comments
	// contain quoted words ("warning", "password") that would otherwise be read as
	// entries. Harmless here, since both are reserved, but it would make the
	// test check something other than it claims.
	var cleaned strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		cleaned.WriteString(line)
		cleaned.WriteString("\n")
	}

	var out []string
	for _, m := range tsStringLiteral.FindAllStringSubmatch(cleaned.String(), -1) {
		out = append(out, m[1])
	}
	if len(out) < 20 {
		t.Fatalf("only parsed %d segments, which suggests the parse is wrong, not that the list shrank", len(out))
	}
	return out
}

func TestReservedAliasesCoverFrontendRoutes(t *testing.T) {
	for _, seg := range frontendReservedSegments(t) {
		// Anything the length or charset rule already rejects can never be created, so
		// it does not need to be in the reserved set. "d" and "s" are the real cases;
		// "_next" and "cdn-cgi" pass the charset rule and do need to be listed.
		if len(seg) < 3 || len(seg) > 50 || !aliasRegex.MatchString(seg) {
			continue
		}
		if err := validateAlias(seg, true); err == nil {
			t.Errorf("the frontend routes /%s to an app page, but validateAlias accepts it "+
				"as an alias, so a link created there could never resolve. Add it to "+
				"reservedAliasSegments.", seg)
		}
	}
}

// Common app routes, plus a spread of others.
func TestReservedAliasesRejectAppPages(t *testing.T) {
	for _, seg := range []string{
		"blog", "docs", "pricing", "features", "signup", "login", "settings",
		"billing", "campaigns", "dashboard", "analytics", "reports", "team",
		"webhooks", "integrations", "warning", "password", "onboarding", "security",
	} {
		if err := validateAlias(seg, true); err == nil {
			t.Errorf("/%s is an app page but was accepted as an alias", seg)
		}
		// Case must not be a way around it: the edge lowercases before comparing.
		if err := validateAlias(strings.ToUpper(seg), true); err == nil {
			t.Errorf("/%s was accepted in upper case; the edge compares case-insensitively",
				strings.ToUpper(seg))
		}
	}
}

// On a customer's own domain the app serves nothing but their short links, so
// reserving our page names there would be an arbitrary restriction on something they
// pay for.
func TestReservedAliasesApplyOnlyToThePlatformDomain(t *testing.T) {
	for _, seg := range []string{"blog", "docs", "pricing", "dashboard"} {
		if err := validateAlias(seg, false); err != nil {
			t.Errorf("/%s should be usable on a custom domain, got %v", seg, err)
		}
	}
}

// Ordinary aliases must still be accepted. A reserved list that over-matches refuses
// work the user is entitled to do.
func TestReservedAliasesDoNotOverMatch(t *testing.T) {
	for _, seg := range []string{
		"blogging", "my-blog", "blog2026", "docs-v2", "pricing-page", "teams",
		"q4-launch", "spring-sale", "hcbhdh", "nw73pev",
	} {
		if err := validateAlias(seg, true); err != nil {
			t.Errorf("validateAlias(%q) should be allowed, got %v", seg, err)
		}
	}
}

// The message has to say why, since the user picked the alias deliberately and a bare
// "invalid" would read as a bug.
func TestReservedAliasErrorExplainsItself(t *testing.T) {
	err := validateAlias("blog", true)
	if err == nil {
		t.Fatal("expected /blog to be rejected")
	}
	msg := err.Error()
	if !strings.Contains(msg, "blog") {
		t.Errorf("the message should name the alias that was refused: %q", msg)
	}
	if !strings.Contains(strings.ToLower(msg), "reserved") {
		t.Errorf("the message should say the alias is reserved: %q", msg)
	}
}
