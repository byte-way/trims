package app

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Rotation / variant destinations go through URL validation

func TestRotationDestinationsRejectInternalTargets(t *testing.T) {
	original := cfg
	t.Cleanup(func() { cfg = original })
	cfg.RedirectDomainBlacklist = nil
	cfg.RedirectWhitelistOnly = false

	// Rotation and A/B destinations go through validateRedirectURL like every
	// other link destination. These are the inputs its SSRF/private-IP guard must
	// reject.
	for _, bad := range []string{
		"http://localhost/admin",
		"http://127.0.0.1:8080/",
		"http://169.254.169.254/latest/meta-data/",
		"javascript:alert(1)",
		"file:///etc/passwd",
		"http://something.internal/",
	} {
		if _, err := validateRedirectURL(bad); err == nil {
			t.Errorf("validateRedirectURL(%q) should have been rejected", bad)
		}
	}
	if _, err := validateRedirectURL("https://example.com/ok"); err != nil {
		t.Errorf("a normal https URL should validate, got: %v", err)
	}
}

// Link rotation: POST /api/links/:id/rotation stores links.rotation_enabled plus the
// ordered rows in link_rotation_urls, and the redirect handler must read both, or
// every visitor to a rotating link goes to the link's own original_url.
//
// These tests pin the parts that can be checked without a database. Behaviour
// against real Postgres (that successive calls cycle one/two/three/one, that a
// rotation-enabled link with no URLs returns no rows without advancing the cursor,
// and that an unknown code returns no rows) needs a database and is not covered
// here.

func TestLinkRotationSQLPlaceholders(t *testing.T) {
	// nextRotationURL passes exactly one argument: the short code.
	const argCount = 1

	found := map[int]bool{}
	highest := 0
	for _, m := range regexp.MustCompile(`\$(\d+)`).FindAllStringSubmatch(linkRotationNextSQL, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("unparseable placeholder %q", m[0])
		}
		found[n] = true
		if n > highest {
			highest = n
		}
	}
	if highest != argCount {
		t.Errorf("highest placeholder is $%d but the call site passes %d argument(s); "+
			"an unreferenced parameter makes Postgres fail with 42P18", highest, argCount)
	}
	for n := 1; n <= argCount; n++ {
		if !found[n] {
			t.Errorf("$%d is never referenced", n)
		}
	}
}

// The increment must be atomic with the read. A select followed by a separate UPDATE
// would let two concurrent redirects observe the same cursor and serve the same URL,
// which defeats the only thing round-robin promises.
func TestLinkRotationSQLIsAtomic(t *testing.T) {
	sql := linkRotationNextSQL

	if !strings.Contains(sql, "UPDATE links") || !strings.Contains(sql, "RETURNING rotation_cursor") {
		t.Error("the cursor must be advanced and returned by the same statement")
	}
	if !strings.Contains(sql, "rotation_cursor = rotation_cursor + 1") {
		t.Error("the cursor must be incremented relative to its stored value, not to a value read earlier")
	}
	// Guard against the cursor advancing for a link with rotation on but no URLs.
	if !strings.Contains(sql, "EXISTS (SELECT 1 FROM urls)") {
		t.Error("the increment must be gated on there being at least one URL")
	}
	// Ordering has to be stable, or "round-robin" would reshuffle between requests
	// and could repeat or skip destinations.
	if !strings.Contains(sql, "ORDER BY position, id") {
		t.Error("rotation order must be deterministic, matching the write and display order")
	}
	// Soft-deleted links must not resolve.
	if !strings.Contains(sql, "deleted_at IS NULL") {
		t.Error("a deleted link must not rotate")
	}
}

// A/B variant assignment

// The same client must always land on the same variant, for any variant set.
func TestSelectABVariantIsStableForOneClient(t *testing.T) {
	variants := []abVariant{
		{ID: "a", DestinationURL: "https://example.com/a", Weight: 50},
		{ID: "b", DestinationURL: "https://example.org/b", Weight: 50},
	}
	for _, ip := range []string{"127.0.0.1", "203.0.113.7", "2001:db8::1", ""} {
		first := selectABVariant(variants, ip)
		for i := 0; i < 25; i++ {
			if got := selectABVariant(variants, ip); got.ID != first.ID {
				t.Fatalf("ip %q was assigned %q then %q; assignment is not stable", ip, first.ID, got.ID)
			}
		}
	}
}

// Assignment must always land inside the configured set, never fall through to an
// empty result, for every weight split that sums to 100.
func TestSelectABVariantAlwaysPicksAConfiguredVariant(t *testing.T) {
	splits := [][]int{{100}, {50, 50}, {1, 99}, {99, 1}, {34, 33, 33}, {25, 25, 25, 25}}
	for _, split := range splits {
		var variants []abVariant
		for i, w := range split {
			variants = append(variants, abVariant{
				ID:             strconv.Itoa(i),
				DestinationURL: "https://example.com/" + strconv.Itoa(i),
				Weight:         w,
			})
		}
		for n := 0; n < 300; n++ {
			ip := "198.51.100." + strconv.Itoa(n%256) + ":" + strconv.Itoa(n)
			got := selectABVariant(variants, ip)
			if got.ID == "" {
				t.Fatalf("split %v: ip %q fell through to no variant", split, ip)
			}
			if got.DestinationURL == "" {
				t.Fatalf("split %v: ip %q produced an empty destination", split, ip)
			}
		}
	}
}

// A different order is a different assignment, which is exactly why the query has to
// pin one. This documents the dependency rather than accepting it.
func TestSelectABVariantDependsOnSliceOrder(t *testing.T) {
	forward := []abVariant{
		{ID: "a", DestinationURL: "https://example.com/a", Weight: 50},
		{ID: "b", DestinationURL: "https://example.org/b", Weight: 50},
	}
	reversed := []abVariant{forward[1], forward[0]}

	differs := false
	for n := 0; n < 200; n++ {
		ip := "192.0.2." + strconv.Itoa(n)
		if selectABVariant(forward, ip).ID != selectABVariant(reversed, ip).ID {
			differs = true
			break
		}
	}
	if !differs {
		t.Skip("no order sensitivity observed; if selection stops depending on order, " +
			"the ORDER BY in abDestination can be relaxed")
	}
}
