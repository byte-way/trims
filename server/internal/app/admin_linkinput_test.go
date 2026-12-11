package app

import "testing"

// parseLinkInput has to accept whatever an operator pastes out of an abuse
// report. A pasted URL carries the alias, which differs from the short code for
// custom aliases, so resolving on short_code alone would answer "not found" on
// exactly the links most worth removing.
func TestParseLinkInput(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		wantHost string
		wantSlug string
	}{
		{"full https url", "https://trims.app/scam", "trims.app", "scam"},
		{"http url", "http://trims.app/scam", "trims.app", "scam"},
		{"no scheme", "trims.app/scam", "trims.app", "scam"},
		{"custom domain", "https://go.acme.com/promo", "go.acme.com", "promo"},
		{"custom domain no scheme", "go.acme.com/promo", "go.acme.com", "promo"},
		{"bare slug", "scam", "", "scam"},
		{"slug with leading slash", "/scam", "", "scam"},
		{"trailing slash", "https://trims.app/scam/", "trims.app", "scam"},
		{"query string ignored", "https://trims.app/scam?utm_source=x", "trims.app", "scam"},
		{"fragment ignored", "https://trims.app/scam#top", "trims.app", "scam"},
		{"host with port", "https://trims.app:8080/scam", "trims.app", "scam"},
		{"uppercase host normalised", "https://TRIMS.APP/Scam", "trims.app", "Scam"},
		{"surrounding whitespace", "  https://trims.app/scam  ", "trims.app", "scam"},
		{"nested path takes last segment", "https://trims.app/a/b/c", "trims.app", "c"},
		{"empty", "", "", ""},
		{"only whitespace", "   ", "", ""},
		{"url with no path", "https://trims.app", "", "https://trims.app"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			host, slug := parseLinkInput(c.in)
			if host != c.wantHost {
				t.Errorf("host = %q, want %q", host, c.wantHost)
			}
			if slug != c.wantSlug {
				t.Errorf("slug = %q, want %q", slug, c.wantSlug)
			}
		})
	}
}

// The slug's case is preserved, because an alias may be case-sensitive in
// presentation even though lookup is case-insensitive. Lowercasing here would
// throw away information the audit log should record.
func TestParseLinkInputPreservesSlugCase(t *testing.T) {
	_, slug := parseLinkInput("https://trims.app/MyPromo")
	if slug != "MyPromo" {
		t.Fatalf("slug = %q, want %q", slug, "MyPromo")
	}
}
