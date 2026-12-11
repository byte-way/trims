package bio

import (
	"os"
	"strings"
	"testing"
)

// Guards the JSON-LD serialiser against being "simplified" into an XSS.
//
// Why a source scan. The serialiser is TypeScript and this repo has no JavaScript test
// runner, so the alternative to this guard is no check at all. The vulnerability it protects
// against is completely silent: JSON.stringify produces valid JSON either way, the page
// renders, the structured data validates, and nothing fails until somebody sets their
// display name to a closing script tag.
//
// The attack. JSON-LD is embedded in <script type="application/ld+json">, and every value
// in it is user-authored: a creator's name, a bio, a product title, or AI output derived
// from a brief they wrote. JSON.stringify escapes quotes and backslashes but leaves `<`
// alone, so a name of
//
//     </script><img src=x onerror=alert(document.cookie)>
//
// terminates the script element and executes in the visitor's browser on the creator's own
// domain. The HTML parser never sees the JSON string; it only looks for the closing tag.
//
// So the replacements are asserted to exist. Anyone tidying this into a bare
// JSON.stringify fails here with an explanation, rather than shipping the hole.

func TestJSONLDSerialiserEscapesScriptBreakouts(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/lib/bio/structured-data.ts")
	if err != nil {
		t.Skipf("cannot read structured-data.ts: %v", err)
	}
	src := string(raw)

	start := strings.Index(src, "export function serializeJsonLd")
	if start < 0 {
		t.Fatal("serializeJsonLd not found; the JSON-LD serialiser has been renamed or " +
			"removed and this guard is no longer checking anything")
	}
	// The function body only. A replacement mentioned in a comment elsewhere in the file
	// must not count as an implementation.
	end := strings.Index(src[start:], "\n}")
	if end < 0 {
		t.Fatal("could not find the end of serializeJsonLd")
	}
	body := src[start : start+end]

	// The parser must have isolated something. A zero-length body would
	// make every assertion below pass by having nothing to search.
	if len(strings.TrimSpace(body)) < 40 {
		t.Fatalf("extracted a %d-character function body; the parser is broken, not the code", len(body))
	}
	if !strings.Contains(body, "JSON.stringify") {
		t.Error("serializeJsonLd does not call JSON.stringify; it is not serialising anything")
	}

	// Each character, with the specific harm of omitting it.
	required := []struct {
		escape string
		why    string
	}{
		{`\\u003c`, "`<` unescaped lets a value close the <script> element and execute"},
		{`\\u003e`, "`>` unescaped completes an injected tag"},
		{`\\u0026`, "`&` unescaped allows HTML entity tricks inside the script block"},
		{`\\u2028`, "U+2028 is legal in JSON but terminates a line in JavaScript, breaking the parser"},
		{`\\u2029`, "U+2029 has the same problem as U+2028"},
	}
	for _, r := range required {
		if !strings.Contains(body, r.escape) {
			t.Errorf("serializeJsonLd does not emit %s: %s", r.escape, r.why)
		}
	}
}

// The renderer must go through the serialiser, not stringify inline. An escape helper
// nobody calls is decoration.
func TestBioRenderUsesTheJSONLDSerialiser(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/app/bio-render/[slug]/page.tsx")
	if err != nil {
		t.Skipf("cannot read the render route: %v", err)
	}
	src := string(raw)

	if !strings.Contains(src, "serializeJsonLd(") {
		t.Error("the public render route does not call serializeJsonLd, so any JSON-LD it " +
			"emits is unescaped")
	}
	// dangerouslySetInnerHTML is unavoidable for a ld+json block, but it must be fed by
	// the serialiser rather than by JSON.stringify directly.
	if strings.Contains(src, "JSON.stringify") {
		t.Error("the render route calls JSON.stringify directly; ld+json content must go " +
			"through serializeJsonLd, which escapes the script-breakout characters")
	}
}
