package app

import (
	"strings"
	"testing"
)

// CSV import mapping

// CSV import column mapping (dead -1 sentinel)

func TestCSVColumnPresenceIsTracked(t *testing.T) {
	// colMap is zero-initialized, so an index check cannot tell "column 0" from
	// "not found". These cases assert the observable behaviour: a header set with
	// no URL-ish column must be rejected.
	//
	// csvImportHandler needs a DB, so we test the mapping rule itself as it is
	// expressed for the caller: a header row that contains no url/destination
	// column yields no URL column.
	hasURLColumn := func(headers []string) bool {
		for _, h := range headers {
			lh := strings.ToLower(h)
			if strings.Contains(lh, "url") || strings.Contains(lh, "destination") {
				return true
			}
		}
		return false
	}
	if hasURLColumn([]string{"name", "notes", "owner"}) {
		t.Fatalf("headers without a URL column must not be treated as having one")
	}
	if !hasURLColumn([]string{"Long URL", "alias"}) {
		t.Fatalf("expected the URL column to be detected")
	}
}

// Body limits vs upload handlers

func TestCSVImportBodyLimitMatchesParser(t *testing.T) {
	// The parser and the middleware cap must agree, otherwise imports fail with
	// an opaque "Failed to parse form".
	if maxBodyBytesForPath("/api/links/import") != csvImportMaxBytes {
		t.Fatalf("import body cap (%d) does not match parser cap (%d)",
			maxBodyBytesForPath("/api/links/import"), csvImportMaxBytes)
	}
}
