package bio

import "testing"

// The bio public origin is expected to move (trims.app -> trims.ee), and that move must
// be a configuration change. These tests pin the two properties that make it one:
//
//   1. No host is ever hardcoded. An unconfigured origin yields a relative path, not a
//      guessed domain: a hardcoded trims.app would survive the migration and
//      then send real visitors to the wrong place.
//   2. SharedNamespace is derived from the two origins, never configured separately, so
//      it cannot disagree with reality.

func TestPublicURLUsesConfiguredOrigin(t *testing.T) {
	Configure(Config{PublicOrigin: "https://trims.app"})
	if got := PublicURL("john"); got != "https://trims.app/john" {
		t.Errorf("PublicURL = %q", got)
	}

	// Changing one config value moves every bio URL.
	Configure(Config{PublicOrigin: "https://trims.ee"})
	if got := PublicURL("john"); got != "https://trims.ee/john" {
		t.Errorf("after origin change PublicURL = %q, want the new domain", got)
	}

	// A trailing slash must not produce a double slash.
	Configure(Config{PublicOrigin: "https://trims.ee/"})
	if got := PublicURL("john"); got != "https://trims.ee/john" {
		t.Errorf("trailing slash not handled: %q", got)
	}

	// Unconfigured must not invent a host.
	Configure(Config{PublicOrigin: ""})
	got := PublicURL("john")
	if got != "/john" {
		t.Errorf("unconfigured origin = %q, want a relative path", got)
	}
	// The specific failure this guards against.
	if contains(got, "trims.app") || contains(got, "trims.ee") {
		t.Errorf("a domain was hardcoded into the fallback: %q", got)
	}
}

func TestPublicHost(t *testing.T) {
	cases := []struct{ origin, want string }{
		{"https://trims.ee", "trims.ee"},
		{"https://trims.app/", "trims.app"},
		{"http://localhost:3000", "localhost"},
		{"", ""},
	}
	for _, c := range cases {
		Configure(Config{PublicOrigin: c.origin})
		if got := PublicHost(); got != c.want {
			t.Errorf("PublicHost(%q) = %q, want %q", c.origin, got, c.want)
		}
	}
}

// SharedNamespace decides whether the collision guard applies. Getting it wrong in the
// "not shared" direction lets a bio page and a short link claim the same path.
func TestSharedNamespaceIsDerived(t *testing.T) {
	// Same host -> shared. This is how the system ships.
	Configure(Config{PublicOrigin: "https://trims.app", ShortLinkOrigin: "https://trims.app"})
	if !SharedNamespace() {
		t.Error("same origin must be treated as a shared namespace")
	}

	// Different host -> independent. This is the trims.ee future.
	Configure(Config{PublicOrigin: "https://trims.ee", ShortLinkOrigin: "https://trims.app"})
	if SharedNamespace() {
		t.Error("different origins must NOT be treated as a shared namespace")
	}

	// www is not a separate namespace from the apex.
	Configure(Config{PublicOrigin: "https://www.trims.app", ShortLinkOrigin: "https://trims.app"})
	if !SharedNamespace() {
		t.Error("www and apex are the same namespace for this purpose")
	}

	// Case must not matter.
	Configure(Config{PublicOrigin: "https://TRIMS.APP", ShortLinkOrigin: "https://trims.app"})
	if !SharedNamespace() {
		t.Error("host comparison must be case-insensitive")
	}

	// Ports are part of the host in dev but not a different namespace here.
	Configure(Config{PublicOrigin: "http://localhost:3000", ShortLinkOrigin: "http://localhost:8080"})
	if !SharedNamespace() {
		t.Error("same host on different ports is still one namespace in development")
	}

	// Fail closed: unknown origins must enforce the guard, because over-enforcing is a
	// visible rejection while under-enforcing is a broken page.
	Configure(Config{PublicOrigin: "", ShortLinkOrigin: ""})
	if !SharedNamespace() {
		t.Error("unknown origins must default to shared (fail closed)")
	}
	Configure(Config{PublicOrigin: "https://trims.ee", ShortLinkOrigin: ""})
	if !SharedNamespace() {
		t.Error("a missing short-link origin must fail closed")
	}
}

// The AI model must never be defaulted, so an unset model reports
// what is missing instead of failing later at the provider's API boundary.
func TestAIModelHasNoDefault(t *testing.T) {
	Configure(Config{Enabled: true, AIEnabledFlag: true, AIAPIKey: "k", AIModel: ""})
	ok, reason := AIEnabled()
	if ok {
		t.Fatal("AI must not be enabled without a configured model")
	}
	if !contains(reason, "BIO_AI_MODEL") {
		t.Errorf("reason should name the missing variable, got %q", reason)
	}
	if AIModel() != "" {
		t.Errorf("AIModel() invented a default: %q", AIModel())
	}

	// Fully configured is enabled.
	Configure(Config{Enabled: true, AIEnabledFlag: true, AIAPIKey: "k", AIModel: "some-model"})
	if ok, reason := AIEnabled(); !ok {
		t.Errorf("fully configured AI should be enabled, got %q", reason)
	}

	// Each missing piece must be reported specifically rather than generically.
	Configure(Config{Enabled: true, AIEnabledFlag: true, AIModel: "m", AIAPIKey: ""})
	if _, reason := AIEnabled(); !contains(reason, "ANTHROPIC_API_KEY") {
		t.Errorf("missing key should be named, got %q", reason)
	}
	Configure(Config{Enabled: false})
	if _, reason := AIEnabled(); !contains(reason, "BIO_PAGES_ENABLED") {
		t.Errorf("disabled surface should be named, got %q", reason)
	}
}

func TestValidateSlugRules(t *testing.T) {
	SetReservedAliasChecker(func(s string) bool { return s == "login" })

	for _, bad := range []string{"", "ab", "has space", "has.dot", "has/slash", "emoji😀"} {
		if err := ValidateSlug(bad); err == nil {
			t.Errorf("invalid slug %q was accepted", bad)
		}
	}
	if err := ValidateSlug("login"); err == nil {
		t.Error("a reserved word was accepted")
	}
	for _, good := range []string{"abc", "my-page", "my_page", "Page123"} {
		if err := ValidateSlug(good); err != nil {
			t.Errorf("valid slug %q rejected: %v", good, err)
		}
	}
	// Slugs are compared lowercase, so storage must normalise.
	if NormalizeSlug("  MyPage  ") != "mypage" {
		t.Errorf("NormalizeSlug = %q", NormalizeSlug("  MyPage  "))
	}

	// With no checker wired, validation must fail rather than allow: permitting a
	// reserved slug creates a page that can never resolve.
	SetReservedAliasChecker(nil)
	if err := ValidateSlug("anything"); err == nil {
		t.Error("validation must fail closed when the reserved-word list is unavailable")
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
