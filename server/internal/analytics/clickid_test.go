package analytics

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// The click id has to survive a round trip through a URL, because that is the entire
// mechanism: the value handed to the destination must be the value that resolves back
// to the stored click row. A lossy encoding here means every conversion is
// unattributed and nothing errors.
func TestClickIDRoundTrip(t *testing.T) {
	for i := 0; i < 200; i++ {
		id := NewClickID()
		enc := EncodeClickID(id)
		if len(enc) != 22 {
			t.Fatalf("encoded click id should be 22 chars, got %d (%q)", len(enc), enc)
		}
		// Must be URL-safe unpadded: a '+', '/' or '=' would be re-encoded by
		// url.Values and come back different.
		if strings.ContainsAny(enc, "+/=") {
			t.Fatalf("encoded click id is not URL-safe: %q", enc)
		}
		got, ok := DecodeClickID(enc)
		if !ok {
			t.Fatalf("failed to decode %q", enc)
		}
		if got != id {
			t.Fatalf("round trip changed the id: %s -> %s", id, got)
		}
	}
}

// Callers that already hold a raw uuid (integrations, support scripts, anything
// written before the short encoding existed) must keep working.
func TestDecodeClickIDAcceptsCanonicalUUID(t *testing.T) {
	id := NewClickID()
	got, ok := DecodeClickID(id.String())
	if !ok || got != id {
		t.Fatalf("canonical uuid form must decode: ok=%v got=%s want=%s", ok, got, id)
	}
	if _, ok := DecodeClickID("  " + id.String() + "  "); !ok {
		t.Error("surrounding whitespace should be tolerated: this value arrives from query strings and copy-paste")
	}
}

// Garbage must be rejected rather than resolving to something. A decoder that
// returned uuid.Nil as though it were valid would make every malformed clickId
// resolve against a real row if one ever had that id.
func TestDecodeClickIDRejectsGarbage(t *testing.T) {
	for _, bad := range []string{
		"", "   ", "not-a-uuid", "AAAAAAAAAAAAAAAAAAAAAA", // 22 chars decoding to all-zero
		"!!!!!!!!!!!!!!!!!!!!!!", strings.Repeat("a", 21), strings.Repeat("a", 23),
		uuid.Nil.String(),
	} {
		if id, ok := DecodeClickID(bad); ok {
			t.Errorf("DecodeClickID(%q) should fail, got %s", bad, id)
		}
	}
}

// AppendClickID runs on every redirect in the product. Its contract is that a
// reporting concern must never break the redirect, so each of these cases is a
// deliberate fail-open.
func TestAppendClickIDIsSafeOnEveryDestination(t *testing.T) {
	id := NewClickID()
	enc := EncodeClickID(id)

	t.Run("adds the parameter", func(t *testing.T) {
		got := AppendClickID("https://example.com/page", id)
		if !strings.Contains(got, ClickIDParam+"="+enc) {
			t.Fatalf("click id not appended: %s", got)
		}
	})

	t.Run("preserves existing query and fragment", func(t *testing.T) {
		got := AppendClickID("https://example.com/p?a=1&b=2#section", id)
		for _, want := range []string{"a=1", "b=2", "#section", ClickIDParam + "=" + enc} {
			if !strings.Contains(got, want) {
				t.Errorf("lost %q from destination: %s", want, got)
			}
		}
	})

	t.Run("does not double-append", func(t *testing.T) {
		// Chained short links, and destinations pasted complete with a parameter. The
		// first id is the one whose click row exists, so it must win.
		already := "https://example.com/p?" + ClickIDParam + "=EXISTINGVALUE00000000"
		if got := AppendClickID(already, id); got != already {
			t.Fatalf("an existing tr_id must be left alone, got %s", got)
		}
	})

	t.Run("unminted id is a no-op", func(t *testing.T) {
		// This is what makes the feature flag-able: no mint, no change.
		const dest = "https://example.com/p"
		if got := AppendClickID(dest, uuid.Nil); got != dest {
			t.Fatalf("uuid.Nil must not modify the destination, got %s", got)
		}
	})

	t.Run("non-http schemes are untouched", func(t *testing.T) {
		// Deep links and custom schemes frequently reject unknown parameters, and a
		// broken app-open is worse than a missing attribution row.
		for _, dest := range []string{
			"mailto:someone@example.com",
			"tel:+15551234567",
			"myapp://open/thing",
		} {
			if got := AppendClickID(dest, id); got != dest {
				t.Errorf("scheme should be left alone: %s -> %s", dest, got)
			}
		}
	})

	t.Run("existing query is kept byte for byte", func(t *testing.T) {
		// url.Values.Encode would rebuild the query: sort keys, re-escape values and
		// drop the semicolon pair entirely.
		const dest = "https://example.com/p?z=1&a=%2Fx&ids=1;2;3"
		want := dest + "&" + ClickIDParam + "=" + enc
		if got := AppendClickID(dest, id); got != want {
			t.Fatalf("query was rewritten:\n got %s\nwant %s", got, want)
		}
	})

	t.Run("signed URLs are untouched", func(t *testing.T) {
		// The signature covers the query, so any extra parameter breaks the link.
		for _, dest := range []string{
			"https://bucket.s3.amazonaws.com/f.pdf?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=abc",
			"https://storage.googleapis.com/b/f?X-Goog-Signature=abc",
			"https://d111.cloudfront.net/f.mp4?Expires=1&Signature=abc&Key-Pair-Id=K1",
			"https://acct.blob.core.windows.net/c/f?sv=2022-11-02&se=2030-01-01&sig=abc",
		} {
			if got := AppendClickID(dest, id); got != dest {
				t.Errorf("signed URL was modified: %s -> %s", dest, got)
			}
		}
	})

	t.Run("unparseable destination is returned unchanged", func(t *testing.T) {
		// A link that redirects without attribution is a reporting gap. A link that
		// stops redirecting is an outage.
		const bad = "http://[::1:80/bad"
		if got := AppendClickID(bad, id); got != bad {
			t.Fatalf("a malformed URL must pass through untouched, got %s", got)
		}
	})
}

// The context carrier is what lets all thirteen redirect branches attribute without
// any of them knowing the feature exists. If this returned uuid.Nil the
// whole chain would break with no compile error anywhere.
func TestClickIDTravelsOnRequestContext(t *testing.T) {
	id := NewClickID()
	r := httptest.NewRequest("GET", "/spring", nil)

	if got := ClickIDFromRequest(r); got != uuid.Nil {
		t.Errorf("a request with no minted id must report uuid.Nil, got %s", got)
	}

	r = r.WithContext(WithClickID(r.Context(), id))
	if got := ClickIDFromRequest(r); got != id {
		t.Fatalf("click id did not survive the context: got %s want %s", got, id)
	}
	if got := ClickIDFromRequest(nil); got != uuid.Nil {
		t.Error("a nil request must not panic and must report uuid.Nil")
	}
}

// clickIDOrNew exists because CopyFrom writes a fixed column list and cannot fall
// back to the column DEFAULT per row. A minted id must pass through untouched; an
// unminted one must still get a primary key.
func TestClickIDOrNew(t *testing.T) {
	id := NewClickID()
	if got := clickIDOrNew(id); got != id {
		t.Fatalf("a minted id must be preserved exactly: got %s want %s", got, id)
	}
	a, b := clickIDOrNew(uuid.Nil), clickIDOrNew(uuid.Nil)
	if a == uuid.Nil || b == uuid.Nil {
		t.Fatal("an unminted click must still receive a primary key")
	}
	if a == b {
		t.Fatal("generated ids must be distinct, otherwise a batch violates the primary key")
	}
}
