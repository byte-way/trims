package bio

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Custom domains for bio pages.
//
// No second verification flow.
// TRIMS already verifies custom domains for short links: DNS check, SSL provisioning, a
// verified flag on the domains table. Attaching a bio page to a domain therefore requires
// an existing, verified domain owned by the same workspace, and adds no verification of
// its own.
//
// That is the whole design. A separate bio-domain verification would be a second source of
// truth about who owns a hostname, and the two could disagree: at which point one of them
// is letting somebody serve content on a domain they do not control. Reusing the existing
// record makes that impossible by construction, and means a domain already set up for short
// links needs no further work: brand.example/ serves the bio page, brand.example/abc still
// resolves the short link.
//
// The allowlist is a deny-by-shape check.
// Even with ownership proven, a hostname has to be refused if it is one of ours. Somebody
// who managed to get "api.trims.app" into the domains table could otherwise point a bio
// page at it and serve arbitrary content on the API origin, where visitors' auth cookies
// live. So platform hosts are rejected outright, before ownership is even considered.

// Errors the HTTP layer maps to status codes.
var (
	// ErrDomainNotVerified means the hostname is not a verified domain on this workspace.
	ErrDomainNotVerified = errors.New("that domain is not verified on this workspace")
	// ErrDomainReserved means the hostname is one of ours.
	ErrDomainReserved = errors.New("that domain cannot be used")
	// ErrDomainInUse means another bio page already has it.
	ErrDomainInUse = errors.New("another page is already using that domain")
)

// platformSuffixes are hostnames this product serves from. A bio page may never claim one.
//
// Suffix matching, not equality: "api.trims.app" and "anything.trims.app" are equally ours,
// and an attacker who can create a subdomain record is otherwise handed a same-site origin.
// pages.dev is included because the frontend is deployed there and its preview hostnames
// cannot be enumerated.
var platformSuffixes = []string{
	"trims.app",
	"trims.ee",
	"pages.dev",
	"vercel.app",
	"localhost",
}

// ValidateCustomDomain checks the shape of a hostname and refuses our own.
//
// Returns the normalised host. Strict: this value ends up in a Host comparison
// on every request to an unknown origin, and anything that is not plainly a hostname has no
// legitimate reason to be here.
func ValidateCustomDomain(raw string) (string, error) {
	h := strings.ToLower(strings.TrimSpace(raw))
	// A scheme or a path means somebody pasted a URL. Stripping it would accept
	// "https://evil.test/path" as the domain "evil.test", which is probably what they
	// meant but is a guess about a security-relevant value.
	if h == "" || strings.ContainsAny(h, "/\\ :?#@") {
		return "", errors.New("enter a bare hostname, for example links.yourbrand.com")
	}
	if len(h) > 253 {
		return "", errors.New("that hostname is too long")
	}
	// Must be a dotted name. A single label is either a local name or a TLD, and neither
	// is something a visitor can reach.
	if !strings.Contains(h, ".") || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") ||
		strings.Contains(h, "..") {
		return "", errors.New("that does not look like a domain name")
	}
	// An IP address is not a hostname a certificate can be issued for.
	if net.ParseIP(h) != nil {
		return "", errors.New("enter a domain name, not an IP address")
	}
	for _, label := range strings.Split(h, ".") {
		if label == "" || len(label) > 63 {
			return "", errors.New("that does not look like a domain name")
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return "", errors.New("a domain can only contain letters, numbers, dots and hyphens")
			}
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("a domain label cannot start or end with a hyphen")
		}
	}

	// Ours. Checked after the shape so the message is about the right problem.
	for _, suffix := range platformSuffixes {
		if h == suffix || strings.HasSuffix(h, "."+suffix) {
			return "", ErrDomainReserved
		}
	}
	// The configured origins, whatever they happen to be on this deployment. Belt and
	// braces over the static list above, which cannot know about a self-hosted host.
	for _, own := range []string{PublicHost(), hostOf(current().ShortLinkOrigin)} {
		if own != "" && (h == own || strings.HasSuffix(h, "."+own)) {
			return "", ErrDomainReserved
		}
	}
	return h, nil
}

// SetCustomDomain attaches a verified domain to a bio page.
//
// The domain must already exist in the workspace's verified domains. One statement does the
// ownership check and the write together, so there is no window between "we checked you own
// it" and "we assigned it".
func SetCustomDomain(ctx context.Context, workspaceID, pageID, rawDomain string) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	domain, err := ValidateCustomDomain(rawDomain)
	if err != nil {
		return "", err
	}

	// The EXISTS subquery is the ownership proof: verified, not deleted, and belonging to
	// this workspace. A domain verified by another workspace matches nothing here, which is
	// what stops one tenant serving content on another's hostname.
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_pages SET custom_domain = $3, updated_at = NOW()
		 WHERE id = $1::uuid
		   AND workspace_id = $2::uuid
		   AND deleted_at IS NULL
		   AND EXISTS (
			   SELECT 1 FROM domains d
			    WHERE lower(d.domain) = $3
			      AND d.workspace_id = $2::uuid
			      AND d.verified = TRUE
			      AND d.deleted_at IS NULL
		   )
	`, pageID, workspaceID, domain)
	if err != nil {
		if isUniqueViolation(err) {
			return "", ErrDomainInUse
		}
		return "", err
	}
	if tag.RowsAffected() == 0 {
		// Either the page is not ours or the domain is not verified here. Reported as the
		// domain problem, because that is the actionable one and the page id came from our
		// own UI.
		return "", ErrDomainNotVerified
	}
	return domain, nil
}

// RemoveCustomDomain detaches the domain from a page.
//
// The domain itself is untouched: it stays verified and keeps serving short links. Deleting
// the domain record here would break every short link on it.
func RemoveCustomDomain(ctx context.Context, workspaceID, pageID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_pages SET custom_domain = NULL, updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
	`, pageID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ResolveCustomDomain reports the published page served at a hostname's root.
//
// Called from the redirect handler for a request to "/" on a host that is not the platform
// origin, so it must be cheap and must fail closed. Returns ErrNoBioPage when the host
// serves no bio page, which is the overwhelmingly common answer.
//
// Requires published_version_id as well as the status, for the same reason the slug lookup
// does: a page with no version pointer renders nothing, and serving a blank page on a
// customer's own domain is worse than serving their 404.
func ResolveCustomDomain(ctx context.Context, host string) (*ResolvedPage, error) {
	if !FallbackEnabled() {
		return nil, ErrNoBioPage
	}
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	h := strings.ToLower(strings.TrimSpace(host))
	// Shape check before touching the database. This runs for every request to an
	// unrecognised Host header, which on a public origin includes a steady stream of junk.
	if h == "" || len(h) > 253 || !strings.Contains(h, ".") || strings.ContainsAny(h, "/\\ ") {
		return nil, ErrNoBioPage
	}

	var p ResolvedPage
	err := db.Pool.QueryRow(ctx, `
		SELECT id::text, slug
		  FROM bio_pages
		 WHERE lower(custom_domain) = $1
		   AND status = 'published'
		   AND published_version_id IS NOT NULL
		   AND deleted_at IS NULL
		 LIMIT 1
	`, h).Scan(&p.ID, &p.Slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNoBioPage
		}
		return nil, err
	}
	return &p, nil
}

// CustomDomainFor returns the domain attached to a page, or "".
func CustomDomainFor(ctx context.Context, workspaceID, pageID string) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	var d *string
	err := db.Pool.QueryRow(ctx,
		`SELECT custom_domain FROM bio_pages
		  WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL`,
		pageID, workspaceID).Scan(&d)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if d == nil {
		return "", nil
	}
	return *d, nil
}
