package urlintel

import (
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func writeList(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNormalizeHost(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Evil.COM", "evil.com"},
		{"evil.com.", "evil.com"},  // trailing dot is the same host
		{"*.evil.com", "evil.com"}, // wildcard-style entries appear in some lists
		{" evil.com ", "evil.com"},
		{"evil.com:8080", "evil.com"}, // port is not part of identity
		{"1.2.3.4", "1.2.3.4"},        // bare IPs are legitimate entries
		{"localhost", ""},             // single label cannot be a listed domain
		{"", ""},
		{"a..b.com", ""}, // empty label = malformed
		{".evil.com", ""},
		{"http://evil.com", ""}, // a URL is not a host; reject rather than mangle
		{"evil com", ""},
		{"evil.com/path", ""},
	}
	for _, tc := range cases {
		if got := normalizeHost(tc.in); got != tc.want {
			t.Errorf("normalizeHost(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHostOf(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://evil.com/malware.exe", "evil.com"},
		{"http://Sub.Evil.COM:8080/x?y=1", "sub.evil.com"},
		{"evil.com/path", "evil.com"}, // scheme-less input still gets checked
		{"https://1.2.3.4/x", "1.2.3.4"},
		{"", ""},
		{"not a url", ""},
	}
	for _, tc := range cases {
		if got := HostOf(tc.in); got != tc.want {
			t.Errorf("HostOf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDomainSetParentWalk(t *testing.T) {
	p := writeList(t, "malware.txt", `
# comment
evil.com
1.2.3.4
deep.nested.example.org
`)
	set, err := loadDomainSet(p)
	if err != nil {
		t.Fatal(err)
	}

	blocked := []string{
		"evil.com",
		"www.evil.com", // subdomains must match the parent entry
		"login-verify.secure.evil.com",
		"1.2.3.4",
		"deep.nested.example.org",
	}
	for _, h := range blocked {
		if _, ok := set.contains(h); !ok {
			t.Errorf("contains(%q) = false, want true", h)
		}
	}

	allowed := []string{
		"evil.com.au", // different domain that merely shares a prefix
		"notevil.com",
		"example.org", // parent of a listed host is not itself listed
		"nested.example.org",
		"1.2.3.5",
		"com",
		"",
	}
	for _, h := range allowed {
		if matched, ok := set.contains(h); ok {
			t.Errorf("contains(%q) = true (matched %q), want false", h, matched)
		}
	}
}

// A bad list entry of a bare TLD must not blackhole everything under it.
func TestDomainSetNeverMatchesBareTLD(t *testing.T) {
	p := writeList(t, "junk.txt", "com\nnet\nevil.com\n")
	set, err := loadDomainSet(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"google.com", "example.net", "anything.com"} {
		if _, ok := set.contains(h); ok {
			t.Errorf("contains(%q) = true; a bare TLD entry must never match", h)
		}
	}
	if _, ok := set.contains("evil.com"); !ok {
		t.Error("real entries should still match")
	}
}

func TestLoadDomainSetAcceptsHostsFormat(t *testing.T) {
	p := writeList(t, "hosts.txt", `
# hosts-file style, which is what several of these projects publish
0.0.0.0 evil.com
127.0.0.1 phish.example
0.0.0.0 with-comment.com # trailing note
`)
	set, err := loadDomainSet(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"evil.com", "phish.example", "with-comment.com"} {
		if _, ok := set.contains(h); !ok {
			t.Errorf("contains(%q) = false, want true", h)
		}
	}
	// The sinkhole addresses are syntax, not entries to block.
	if _, ok := set.contains("0.0.0.0"); ok {
		t.Error("hosts-file sinkhole address was loaded as a blocked entry")
	}
}

func TestLoadDomainSetRejectsEmptyList(t *testing.T) {
	p := writeList(t, "empty.txt", "# nothing but comments\n\n")
	if _, err := loadDomainSet(p); err == nil {
		t.Fatal("expected an error for a list with no usable domains")
	}
}

func TestClassifierCategoriesAndDisabledState(t *testing.T) {
	malware := writeList(t, "m.txt", "malware-host.com\n")
	phishing := writeList(t, "p.txt", "phish-host.com\nboth-host.com\n")

	// No files configured: the feature is off, and Check must not claim safety.
	os.Unsetenv("URLINTEL_MALWARE_DOMAINS_FILE")
	os.Unsetenv("URLINTEL_PHISHING_DOMAINS_FILE")
	off := New(zap.NewNop())
	if off.Enabled() {
		t.Fatal("Enabled() = true with no lists configured")
	}
	if off.Check("https://malware-host.com/x").Blocked {
		t.Fatal("Check blocked with no lists loaded")
	}

	t.Setenv("URLINTEL_MALWARE_DOMAINS_FILE", malware)
	t.Setenv("URLINTEL_PHISHING_DOMAINS_FILE", phishing)
	c := New(zap.NewNop())
	if !c.Enabled() {
		t.Fatal("Enabled() = false after loading lists")
	}

	if v := c.Check("https://sub.malware-host.com/payload"); !v.Blocked ||
		len(v.Categories) != 1 || v.Categories[0] != CategoryMalware {
		t.Fatalf("malware check = %+v", v)
	}
	if v := c.Check("https://phish-host.com/login"); !v.Blocked ||
		v.Categories[0] != CategoryPhishing {
		t.Fatalf("phishing check = %+v", v)
	}
	if v := c.Check("https://clean-host.com/"); v.Blocked {
		t.Fatalf("clean host was blocked: %+v", v)
	}
	if v := c.Check("https://sub.malware-host.com/x"); v.MatchedHost != "malware-host.com" {
		t.Errorf("MatchedHost = %q, want the listed parent", v.MatchedHost)
	}
}

// A failed reload must keep serving the list it already had. Clearing it would
// allow everything, and nothing in the request path would look wrong.
func TestReloadKeepsPreviousSetOnFailure(t *testing.T) {
	good := writeList(t, "good.txt", "evil.com\n")
	t.Setenv("URLINTEL_MALWARE_DOMAINS_FILE", good)
	c := New(zap.NewNop())
	if !c.Check("https://evil.com").Blocked {
		t.Fatal("setup: expected evil.com to be blocked")
	}

	t.Setenv("URLINTEL_MALWARE_DOMAINS_FILE", filepath.Join(t.TempDir(), "gone.txt"))
	c.Reload()

	if !c.Check("https://evil.com").Blocked {
		t.Fatal("blocklist was cleared by a failed reload")
	}
}

func TestStatsReportsLoadedCounts(t *testing.T) {
	t.Setenv("URLINTEL_MALWARE_DOMAINS_FILE", writeList(t, "m.txt", "a.com\nb.com\n"))
	os.Unsetenv("URLINTEL_PHISHING_DOMAINS_FILE")
	c := New(zap.NewNop())
	c.Check("https://a.com")
	c.Check("https://clean.com")

	s := c.Stats()
	if s["enabled"] != true {
		t.Errorf("enabled = %v", s["enabled"])
	}
	if s["malware_domains"] != 2 {
		t.Errorf("malware_domains = %v, want 2", s["malware_domains"])
	}
	if s["checks"].(uint64) != 2 || s["blocks"].(uint64) != 1 {
		t.Errorf("checks/blocks = %v/%v, want 2/1", s["checks"], s["blocks"])
	}
}
