package bio

import (
	"context"
	"errors"
	"testing"
)

// Custom domains.
//
// Two distinct dangers, tested separately because they fail independently:
//
//   1. A hostname that is ours. Somebody who gets "api.trims.app" attached to a bio page
//      serves arbitrary content on the origin where visitors' auth cookies live. Refused by
//      shape, before ownership is considered at all.
//   2. A hostname somebody ELSE owns. Attaching a domain verified by another workspace
//      would let one tenant publish on another tenant's domain, which is as bad as it
//      sounds and is caught by the ownership subquery rather than by a separate check.

// §20's allowlist requirement, as a table.
func TestValidateCustomDomainRefusesOurOwnHosts(t *testing.T) {
	Configure(Config{
		Enabled:      true,
		PublicOrigin: "https://trims.app", ShortLinkOrigin: "https://trims.app",
	})

	ours := []string{
		"trims.app",
		"www.trims.app",
		"api.trims.app",
		"app.trims.app",
		// A subdomain nobody has thought of yet. Suffix matching is why this is covered.
		"whatever.deeply.nested.trims.app",
		"trims.ee",
		"pages.dev",
		"some-preview.pages.dev",
		// Has a dot, so it reaches the reserved check rather than the shape check.
		"api.localhost",
	}
	for _, h := range ours {
		if _, err := ValidateCustomDomain(h); !errors.Is(err, ErrDomainReserved) {
			t.Errorf("ValidateCustomDomain(%q) = %v, want ErrDomainReserved. Serving a page "+
				"on one of our own hostnames puts attacker content on a same-site origin.", h, err)
		}
	}

	malformed := []string{
		"", "   ",
		"nodots", // a single label is unreachable
		// Refused for its shape rather than as a reserved name, which is the real
		// reason: it has no dot, so a visitor could never reach it either way.
		"localhost",
		"https://brand.example", // a URL, not a hostname; stripping it would be a guess
		"brand.example/path",
		"brand.example:8443",
		"brand example.com",
		"brand..example.com",
		".brand.example",
		"brand.example.",
		"-brand.example",
		"brand-.example",
		"brand.exa_mple.com",
		"203.0.113.10", // an IP cannot hold a certificate for a name
		"user@brand.example",
	}
	for _, h := range malformed {
		if _, err := ValidateCustomDomain(h); err == nil {
			t.Errorf("ValidateCustomDomain(%q) accepted it", h)
		}
	}

	// A genuine third-party hostname is accepted and normalised, so the rejections
	// above are about the specific inputs and not a validator that refuses everything.
	for raw, want := range map[string]string{
		"links.yourbrand.com":   "links.yourbrand.com",
		"  Links.YourBrand.COM": "links.yourbrand.com",
		"my-shop.co.uk":         "my-shop.co.uk",
	} {
		got, err := ValidateCustomDomain(raw)
		if err != nil {
			t.Errorf("CONTROL FAILED: ValidateCustomDomain(%q) rejected a valid domain: %v", raw, err)
			continue
		}
		if got != want {
			t.Errorf("ValidateCustomDomain(%q) = %q, want %q", raw, got, want)
		}
	}
}

// The deployment's own configured origin is refused even when it is not in the static list,
// which is what protects a self-hosted install.
func TestValidateCustomDomainRefusesTheConfiguredOrigin(t *testing.T) {
	Configure(Config{
		Enabled:      true,
		PublicOrigin: "https://links.selfhosted.test", ShortLinkOrigin: "https://links.selfhosted.test",
	})
	t.Cleanup(func() {
		Configure(Config{Enabled: true, PublicOrigin: "https://trims.app", ShortLinkOrigin: "https://trims.app"})
	})

	for _, h := range []string{"links.selfhosted.test", "deep.links.selfhosted.test"} {
		if _, err := ValidateCustomDomain(h); !errors.Is(err, ErrDomainReserved) {
			t.Errorf("ValidateCustomDomain(%q) = %v, want ErrDomainReserved on a self-hosted "+
				"deployment whose own origin is not in the static list", h, err)
		}
	}
}

// seedVerifiedDomain inserts a domain as the given workspace would after verification.
func seedVerifiedDomain(t *testing.T, h *harness, workspaceID, domain string, verified bool) {
	t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`INSERT INTO domains (workspace_id, domain, verified) VALUES ($1::uuid, $2, $3)`,
		workspaceID, domain, verified); err != nil {
		t.Fatalf("seed domain %s: %v", domain, err)
	}
}

func TestPGSetCustomDomainRequiresAVerifiedOwnedDomain(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "domainpage")

	// Not in the domains table at all.
	if _, err := SetCustomDomain(ctx, h.ws, pageID, "unknown.example"); !errors.Is(err, ErrDomainNotVerified) {
		t.Errorf("an unknown domain returned %v, want ErrDomainNotVerified", err)
	}

	// Present but not verified. DNS and the certificate are not in place, so serving on it
	// would fail for visitors.
	seedVerifiedDomain(t, h, h.ws, "pending.example", false)
	if _, err := SetCustomDomain(ctx, h.ws, pageID, "pending.example"); !errors.Is(err, ErrDomainNotVerified) {
		t.Errorf("an unverified domain returned %v, want ErrDomainNotVerified", err)
	}

	// Verified, but by somebody else. This is the cross-tenant case.
	seedVerifiedDomain(t, h, h.other, "theirs.example", true)
	if _, err := SetCustomDomain(ctx, h.ws, pageID, "theirs.example"); !errors.Is(err, ErrDomainNotVerified) {
		t.Errorf("another workspace's verified domain returned %v, want ErrDomainNotVerified. "+
			"One tenant must never publish on another tenant's hostname.", err)
	}

	// Nothing was attached by any of that.
	got, err := CustomDomainFor(ctx, h.ws, pageID)
	if err != nil {
		t.Fatalf("CustomDomainFor: %v", err)
	}
	if got != "" {
		t.Fatalf("a domain was attached despite every attempt being invalid: %q", got)
	}

	// Our own verified domain works, and is normalised.
	seedVerifiedDomain(t, h, h.ws, "mine.example", true)
	domain, err := SetCustomDomain(ctx, h.ws, pageID, "  MINE.example ")
	if err != nil {
		t.Fatalf("CONTROL FAILED: a verified owned domain was refused: %v", err)
	}
	if domain != "mine.example" {
		t.Errorf("stored domain = %q, want normalised", domain)
	}
}

// A page in another workspace cannot be targeted, even with a domain the caller owns.
func TestPGSetCustomDomainChecksPageOwnership(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID := publishPageForEvents(t, h, "mypage")
	seedVerifiedDomain(t, h, h.other, "attacker.example", true)

	if _, err := SetCustomDomain(ctx, h.other, pageID, "attacker.example"); err == nil {
		t.Fatal("another workspace attached its own domain to a page it does not own")
	}
	if got, _ := CustomDomainFor(ctx, h.ws, pageID); got != "" {
		t.Errorf("the page has domain %q after a cross-workspace attempt", got)
	}
}

// Two pages cannot claim one hostname: the root can only serve one of them.
func TestPGCustomDomainIsExclusive(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	first := publishPageForEvents(t, h, "firstpage")
	second := publishPageForEvents(t, h, "secondpage")
	seedVerifiedDomain(t, h, h.ws, "shared.example", true)

	if _, err := SetCustomDomain(ctx, h.ws, first, "shared.example"); err != nil {
		t.Fatalf("first attach: %v", err)
	}
	if _, err := SetCustomDomain(ctx, h.ws, second, "shared.example"); !errors.Is(err, ErrDomainInUse) {
		t.Errorf("second attach returned %v, want ErrDomainInUse", err)
	}

	// Releasing it frees the hostname, and leaves the domain record intact so short links
	// on it keep working.
	if err := RemoveCustomDomain(ctx, h.ws, first); err != nil {
		t.Fatalf("RemoveCustomDomain: %v", err)
	}
	var stillVerified bool
	h.pool.QueryRow(ctx, `SELECT verified FROM domains WHERE lower(domain) = 'shared.example'`).Scan(&stillVerified)
	if !stillVerified {
		t.Error("detaching the page altered the domain record; short links on it would break")
	}
	if _, err := SetCustomDomain(ctx, h.ws, second, "shared.example"); err != nil {
		t.Errorf("the hostname was not freed: %v", err)
	}
}

// Resolution serves only a page that can render, and only when the fallback is on.
func TestPGResolveCustomDomain(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	// The fallback must be live for resolution to happen at all; the harness in
	// service_pg_test.go does not configure it.
	ConfigureFallback(FallbackConfig{Enabled: true, RenderOrigin: "https://frontend.test"})
	t.Cleanup(func() { ConfigureFallback(FallbackConfig{}) })

	pageID := publishPageForEvents(t, h, "resolvepage")
	seedVerifiedDomain(t, h, h.ws, "resolve.example", true)
	if _, err := SetCustomDomain(ctx, h.ws, pageID, "resolve.example"); err != nil {
		t.Fatalf("SetCustomDomain: %v", err)
	}

	page, err := ResolveCustomDomain(ctx, "Resolve.Example")
	if err != nil {
		t.Fatalf("ResolveCustomDomain: %v", err)
	}
	if page.Slug != "resolvepage" {
		t.Errorf("resolved slug = %q, want resolvepage", page.Slug)
	}

	// Unknown hosts, and shapes that must not reach the database.
	for _, h2 := range []string{"", "   ", "nodots", "other.example", "bad host.example"} {
		if _, err := ResolveCustomDomain(ctx, h2); !errors.Is(err, ErrNoBioPage) {
			t.Errorf("ResolveCustomDomain(%q) = %v, want ErrNoBioPage", h2, err)
		}
	}

	// Taken offline: the domain must stop serving rather than show a draft.
	if err := Unpublish(ctx, h.ws, pageID); err != nil {
		t.Fatalf("Unpublish: %v", err)
	}
	if _, err := ResolveCustomDomain(ctx, "resolve.example"); !errors.Is(err, ErrNoBioPage) {
		t.Errorf("an unpublished page still resolved on its domain (%v)", err)
	}

	// And with the kill switch off, nothing resolves at all.
	if err := Publish(ctx, h.ws, pageID); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	ConfigureFallback(FallbackConfig{})
	if _, err := ResolveCustomDomain(ctx, "resolve.example"); !errors.Is(err, ErrNoBioPage) {
		t.Errorf("resolution happened with the fallback disabled (%v)", err)
	}
}
