package app

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These tests keep src/lib/shortlink-routes.ts in step with the Next app.
// middleware.ts treats any single-segment path missing from RESERVED_SEGMENTS as
// a short code, so a page at src/app/foo/page.tsx without "foo" in that list
// redirects to /link/not-found instead of rendering. Builds and type checks still
// pass in that case, so the test reads the route directories from disk and fails
// when one is not registered.

// reservedSegmentsFromTS extracts the string literals in the RESERVED_SEGMENTS
// array. Parsed rather than duplicated, so this test cannot drift from the real
// list the way a hardcoded copy would.
func reservedSegmentsFromTS(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web", "src", "lib", "shortlink-routes.ts"))
	if err != nil {
		t.Skipf("cannot read shortlink-routes.ts: %v", err)
	}
	src := string(raw)

	start := strings.Index(src, "RESERVED_SEGMENTS")
	if start < 0 {
		t.Fatal("RESERVED_SEGMENTS not found; the routing guard may have been renamed")
	}
	open := strings.Index(src[start:], "[")
	close := strings.Index(src[start:], "]")
	if open < 0 || close < 0 || close < open {
		t.Fatal("could not locate the RESERVED_SEGMENTS array body")
	}
	body := src[start+open : start+close]

	// Strip line comments so a segment mentioned in prose is not counted as declared.
	lines := strings.Split(body, "\n")
	var kept []string
	for _, ln := range lines {
		if i := strings.Index(ln, "//"); i >= 0 {
			ln = ln[:i]
		}
		kept = append(kept, ln)
	}

	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(strings.Join(kept, "\n"), -1) {
		out[m[1]] = true
	}
	if len(out) == 0 {
		t.Fatal("parsed zero reserved segments; the parser is broken, not the list")
	}
	return out
}

// ownsSingleSegmentRoute reports whether a directory serves its own path, i.e.
// has a page or route handler directly inside it.
//
// This distinction matters and the first version of this test got it wrong. It
// flagged src/app/link, which contains only not-found/route.ts. middleware.ts
// classifies a path as a short code only when it is a single segment
// (`if (segments.length !== 1) return null`), so /link/not-found can never be
// mistaken for one, and /link owns no page at all. Requiring "link" to be
// reserved would be demanding registration for a URL that does not exist.
func ownsSingleSegmentRoute(dir string) bool {
	for _, f := range []string{"page.tsx", "page.ts", "page.jsx", "page.js", "route.ts", "route.js"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// routeDirs lists the single-segment URLs the Next app owns.
//
// Route groups like "(dashboard)" contribute nothing to the URL, so their
// children are hoisted. Dynamic segments ("[id]") and private folders ("_foo")
// are skipped: neither is a fixed top-level path a short code could collide with.
// A directory that only contains nested routes is skipped too: see
// ownsSingleSegmentRoute.
func routeDirs(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("cannot read %s: %v", dir, err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(dir, name)
		switch {
		case strings.HasPrefix(name, "(") && strings.HasSuffix(name, ")"):
			// Route group: its children are top-level URLs.
			out = append(out, routeDirs(t, full)...)
		case strings.HasPrefix(name, "["), strings.HasPrefix(name, "_"),
			strings.HasPrefix(name, "@"), name == "api":
			continue
		default:
			if ownsSingleSegmentRoute(full) {
				out = append(out, name)
			}
		}
	}
	return out
}

// TestEveryAppRouteIsReserved is the guard. Every top-level route the app serves
// must be registered, or that page becomes a short-code lookup.
func TestEveryAppRouteIsReserved(t *testing.T) {
	reserved := reservedSegmentsFromTS(t)
	routes := routeDirs(t, filepath.Join("..", "..", "..", "web", "src", "app"))
	if len(routes) == 0 {
		t.Fatal("found no route directories; the walk is broken, not the app")
	}

	var missing []string
	for _, r := range routes {
		if !reserved[strings.ToLower(r)] {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		t.Errorf("these routes exist under src/app but are NOT in RESERVED_SEGMENTS, so "+
			"trims.app/<route> will resolve as a short code and 404: %v\n"+
			"Add them to RESERVED_SEGMENTS in src/lib/shortlink-routes.ts.", missing)
	}
}

// This test proves the guard above can fail. If the parser
// returned everything, TestEveryAppRouteIsReserved would pass no matter what, so
// a name that is definitely not a real route must be reported as unreserved.
func TestReservedSegmentsParserRejectsUnknown(t *testing.T) {
	reserved := reservedSegmentsFromTS(t)
	for _, notARoute := range []string{"definitely-not-a-route", "zzz-fake", "attribution-x"} {
		if reserved[notARoute] {
			t.Errorf("parser claims %q is reserved; it matches too eagerly and the guard is useless", notARoute)
		}
	}
	// And the two routes named below must be present, so removing them is caught
	// explicitly rather than only by the walk.
	for _, added := range []string{"attribution", "connect"} {
		if !reserved[added] {
			t.Errorf("%q is missing from RESERVED_SEGMENTS; trims.app/%s will 404", added, added)
		}
	}
}
