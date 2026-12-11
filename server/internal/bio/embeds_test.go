package bio

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Embed derivation.
//
// An embed URL goes into an iframe src, which loads a document INTO the page rather than
// navigating away from it. So the thing being tested here is not "does a good URL work":
// it is "can anything that is not the provider's own address get through". A hostile embed
// on a creator's page can cover the viewport and imitate a sign-in form on a hostname the
// visitor already trusts.
//
// Every rejection case below is a real technique, not a hypothetical.

func TestSpotifyEmbedURLDerivesFromTheId(t *testing.T) {
	cases := map[string]string{
		// The plain share link.
		"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT": "https://open.spotify.com/embed/track/4cOdK2wGLETKBW3PvgPWqT",
		// With the ?si= code the Share menu appends. It identifies the person who copied
		// the link, so forwarding it would attach the creator's identity to every
		// visitor's playback.
		"https://open.spotify.com/album/1DFixLWuPkv3KT3TnV35m3?si=abc123&utm_source=copy-link": "https://open.spotify.com/embed/album/1DFixLWuPkv3KT3TnV35m3",
		// Locale-prefixed links, which Spotify serves to non-English users.
		"https://open.spotify.com/intl-de/track/4cOdK2wGLETKBW3PvgPWqT": "https://open.spotify.com/embed/track/4cOdK2wGLETKBW3PvgPWqT",
		// Already an embed: must be idempotent, or re-saving a page doubles the prefix.
		"https://open.spotify.com/embed/playlist/37i9dQZF1DXcBWIGoYBM5M": "https://open.spotify.com/embed/playlist/37i9dQZF1DXcBWIGoYBM5M",
		// A legacy host is accepted as input but never appears in the output.
		"https://play.spotify.com/show/4rOoJ6Egrf8K2IrywzwOMk": "https://open.spotify.com/embed/show/4rOoJ6Egrf8K2IrywzwOMk",
		// Fragment and trailing slash noise.
		"  https://open.spotify.com/episode/512ojhOuo1ktJprKbVcKyQ/#t=30  ": "https://open.spotify.com/embed/episode/512ojhOuo1ktJprKbVcKyQ",
	}
	for in, want := range cases {
		got, err := SpotifyEmbedURL(in)
		if err != nil {
			t.Errorf("%q: unexpected error %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("%q\n  got  %q\n  want %q", in, got, want)
		}
	}
}

func TestSpotifyEmbedURLRejectsAnythingElse(t *testing.T) {
	bad := map[string]string{
		"lookalike host": "https://open.spotify.com.attacker.test/track/4cOdK2wGLETKBW3PvgPWqT",
		// The one a suffix check lets through, which is why the comparison is exact.
		"suffix host":       "https://notopen.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT",
		"subdomain of ours": "https://spotify.com.evil.test/track/abc",
		"unrelated host":    "https://attacker.test/track/4cOdK2wGLETKBW3PvgPWqT",
		// userinfo makes a hostname read as something else in any UI that shows the
		// beginning of a URL.
		"userinfo prefix": "https://open.spotify.com@attacker.test/track/abc",
		// http would be blocked as mixed content anyway, so storing it guarantees a
		// player that can never render.
		"plain http":        "http://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT",
		"javascript":        "javascript:alert(1)",
		"data url":          "data:text/html,<script>alert(1)</script>",
		"protocol relative": "//open.spotify.com/track/abc",
		"unknown kind":      "https://open.spotify.com/user/somebody",
		"no id":             "https://open.spotify.com/track",
		"root":              "https://open.spotify.com/",
		"empty":             "",
	}
	for name, in := range bad {
		got, err := SpotifyEmbedURL(in)
		if err == nil {
			t.Errorf("%s: accepted %q and produced %q, which would become an iframe src", name, in, got)
		}
		if got != "" {
			t.Errorf("%s: returned a URL alongside an error, which a careless caller would use", name)
		}
	}
}

// The rejection table above proves nothing unless a good URL passes through the
// same function. Without this, a SpotifyEmbedURL that returned an error unconditionally
// would make every assertion above succeed.
func TestSpotifyRejectionControl(t *testing.T) {
	if _, err := SpotifyEmbedURL("https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"); err != nil {
		t.Fatalf("the control URL was rejected (%v), so the rejection tests prove nothing", err)
	}
}

// Path trickery is neutralised rather than rejected, and that distinction is the whole
// design. Nothing the creator typed reaches the iframe: the kind and id are extracted and
// the URL is rebuilt, so extra segments and traversal sequences end up producing an embed
// for a track that does not exist: a broken player, not a hosted attack.
//
// A validate-and-pass-through implementation would have to get every one of these right.
func TestSpotifyPathTrickeryIsNeutralised(t *testing.T) {
	for _, in := range []string{
		"https://open.spotify.com/track/..%2f..%2fetc",
		"https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT/extra/segments",
		"https://open.spotify.com/./track/./4cOdK2wGLETKBW3PvgPWqT",
	} {
		got, err := SpotifyEmbedURL(in)
		if err != nil {
			continue // Refusing outright is also an acceptable outcome.
		}
		if !strings.HasPrefix(got, "https://open.spotify.com/embed/") {
			t.Errorf("%q produced %q, which is not an address we built", in, got)
			continue
		}
		// Exactly /embed/<kind>/<id>: no extra segments survived.
		tail := strings.TrimPrefix(got, "https://open.spotify.com/embed/")
		if parts := strings.Split(tail, "/"); len(parts) != 2 {
			t.Errorf("%q produced %q, which has %d path segments after /embed/ instead of 2",
				in, got, len(parts))
		}
		if strings.ContainsAny(got, "%?#") {
			t.Errorf("%q produced %q, which still carries escaped or query content", in, got)
		}
	}
}

func TestSoundCloudEmbedURLIsBuiltFromHostAndPathOnly(t *testing.T) {
	got, err := SoundCloudEmbedURL("https://soundcloud.com/artist/some-track?in=someone/sets/mix&utm_source=x#pastedfragment")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.HasPrefix(got, "https://w.soundcloud.com/player/?") {
		t.Fatalf("not a player URL: %q", got)
	}
	// The forwarded url parameter must be the clean path, with the creator's query and
	// fragment discarded.
	if !strings.Contains(got, "url=https%3A%2F%2Fsoundcloud.com%2Fartist%2Fsome-track") {
		t.Errorf("the forwarded url is not the cleaned address: %q", got)
	}
	// Distinct tokens: a substring that also occurs in a player default ("comment" inside
	// "show_comments") would make this assertion fire on correct output.
	for _, leak := range []string{"utm_source", "pastedfragment", "sets%2Fmix"} {
		if strings.Contains(got, leak) {
			t.Errorf("pasted query/fragment content %q survived into the player URL: %q", leak, got)
		}
	}
	// Defaults pinned explicitly so an upstream change cannot restyle a published page.
	for _, want := range []string{"auto_play=false", "visual=false", "show_comments=false"} {
		if !strings.Contains(got, want) {
			t.Errorf("player default %q missing from %q", want, got)
		}
	}

	// Subdomains people paste from.
	for _, in := range []string{
		"https://www.soundcloud.com/artist/track",
		"https://m.soundcloud.com/artist/track",
	} {
		out, err := SoundCloudEmbedURL(in)
		if err != nil {
			t.Errorf("%q rejected: %v", in, err)
			continue
		}
		// Whatever host was pasted, the forwarded address is the canonical one.
		if !strings.Contains(out, "url=https%3A%2F%2Fsoundcloud.com%2Fartist%2Ftrack") {
			t.Errorf("%q did not canonicalise the host: %q", in, out)
		}
	}
}

func TestSoundCloudEmbedURLRejectsAnythingElse(t *testing.T) {
	bad := map[string]string{
		// The exact reason host matching is not a suffix check.
		"lookalike host":  "https://soundcloud.com.attacker.test/artist/track",
		"suffix host":     "https://notsoundcloud.com/artist/track",
		"unrelated host":  "https://attacker.test/artist/track",
		"userinfo prefix": "https://soundcloud.com@attacker.test/artist/track",
		"plain http":      "http://soundcloud.com/artist/track",
		"javascript":      "javascript:alert(1)",
		"root only":       "https://soundcloud.com/",
		"empty":           "",
	}
	for name, in := range bad {
		got, err := SoundCloudEmbedURL(in)
		if err == nil {
			t.Errorf("%s: accepted %q and produced %q", name, in, got)
		}
	}
	// Control, for the same reason as the Spotify one.
	if _, err := SoundCloudEmbedURL("https://soundcloud.com/artist/track"); err != nil {
		t.Fatalf("the control URL was rejected (%v), so the rejection tests prove nothing", err)
	}
}

// Schema integration

func newEmbedPage(sections ...Section) PageSchema {
	p := DefaultSchema("Test")
	p.Sections = append(p.Sections, sections...)
	return p
}

func TestValidateScreensEmbedSections(t *testing.T) {
	ok := newEmbedPage(
		Section{ID: "a", Type: "spotify", Visible: true,
			Props: map[string]any{"spotifyUrl": "https://open.spotify.com/track/4cOdK2wGLETKBW3PvgPWqT"}},
		Section{ID: "b", Type: "soundcloud", Visible: true,
			Props: map[string]any{"soundcloudUrl": "https://soundcloud.com/artist/track"}},
		Section{ID: "c", Type: "countdown", Visible: true,
			Props: map[string]any{"targetDate": "2026-12-31T23:59:00Z"}},
	)
	if err := ok.Validate(currentPhase); err != nil {
		t.Fatalf("a valid page with the three new blocks was rejected: %v", err)
	}

	bad := map[string]Section{
		"hostile spotify host": {ID: "x", Type: "spotify", Visible: true,
			Props: map[string]any{"spotifyUrl": "https://open.spotify.com.attacker.test/track/abc"}},
		"hostile soundcloud host": {ID: "x", Type: "soundcloud", Visible: true,
			Props: map[string]any{"soundcloudUrl": "https://soundcloud.com.attacker.test/a/b"}},
		// A date the timer cannot parse renders NaN in every digit.
		"unparseable date": {ID: "x", Type: "countdown", Visible: true,
			Props: map[string]any{"targetDate": "31/12/2026"}},
		// No offset means the deadline is whatever the reader's clock says, which for a
		// "doors close" timer is a different moment in every timezone.
		"date without a zone": {ID: "x", Type: "countdown", Visible: true,
			Props: map[string]any{"targetDate": "2026-12-31T23:59:00"}},
	}
	for name, s := range bad {
		p := newEmbedPage(s)
		if err := p.Validate(currentPhase); err == nil {
			t.Errorf("%s: accepted, so it would be stored and reach a public page", name)
		}
	}
}

// Embeds must not be registered as URL-bearing blocks.
//
// provisionLinks turns every urlProp into a TRIMS short link. Doing that to an embed would
// point an iframe at a redirect: the player renders nothing, and the redirect records a
// click on page load that no visitor made: inflating the click count on the one number
// the whole product sells.
func TestEmbedBlocksAreNotShortened(t *testing.T) {
	for _, typ := range []string{"spotify", "soundcloud", "countdown"} {
		if !KnownBlockType(typ) {
			t.Errorf("%s is not in the block registry", typ)
			continue
		}
		if got := BlockURLProp(typ); got != "" {
			t.Errorf("%s registers urlProp %q, so its embed address would be replaced with a "+
				"short link and the iframe would load a redirect", typ, got)
		}
	}
	// A block that is a destination must still be shortened, or the assertion
	// above would pass on a BlockURLProp that always returned "".
	if BlockURLProp("link") == "" {
		t.Fatal("link has no urlProp, so BlockURLProp is broken and the check above proves nothing")
	}
}

// Cross-language drift.
//
// The host allowlists, the renderer's dispatch table and the builder's block library all
// live in TypeScript, and the block registry lives in Go. Each pair can disagree:
//   * hosts:    a block that saves and then renders as a plain link, or vice versa
//   * renderer: the builder offers a block that draws nothing on the public page
//   * library:  a block the AI can produce but a human cannot add or edit
// None of those raise an error anywhere, so they are asserted here.

// tsArray extracts the quoted string members of a named TypeScript array literal.
func tsArray(t *testing.T, src, name string) map[string]bool {
	t.Helper()
	start := strings.Index(src, name)
	if start < 0 {
		t.Fatalf("%s not found; it has been renamed and this guard is checking nothing", name)
	}
	open := strings.Index(src[start:], "[")
	end := strings.Index(src[start:], "]")
	if open < 0 || end < 0 || end < open {
		t.Fatalf("could not locate the body of %s", name)
	}
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(src[start+open:start+end], -1) {
		out[m[1]] = true
	}
	return out
}

func compareSets(t *testing.T, what string, goSet, tsSet map[string]bool) {
	t.Helper()
	if len(tsSet) == 0 {
		t.Fatalf("parsed nothing for %s; the parser is broken, not the list", what)
	}
	for v := range goSet {
		if !tsSet[v] {
			t.Errorf("%s: Go accepts %q but TypeScript does not, so a saved block renders as a plain link", what, v)
		}
	}
	for v := range tsSet {
		if !goSet[v] {
			t.Errorf("%s: TypeScript accepts %q but Go does not, so the renderer would build a player "+
				"from an address the validator refuses", what, v)
		}
	}
}

func TestEmbedHostAllowlistsMatchAcrossLanguages(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/lib/bio/embeds.ts")
	if err != nil {
		t.Skipf("cannot read the TypeScript embed module: %v", err)
	}
	src := string(raw)
	compareSets(t, "spotify hosts", spotifyHosts, tsArray(t, src, "SPOTIFY_HOSTS"))
	compareSets(t, "soundcloud hosts", soundcloudHosts, tsArray(t, src, "SOUNDCLOUD_HOSTS"))

	// The kind list also goes into a constructed path, so it must agree too.
	compareSets(t, "spotify kinds", spotifyKinds, tsArray(t, src, "SPOTIFY_KINDS"))
}

// tsBlock returns the section of a TypeScript file between a marker and a line starting
// with the given terminator at column zero.
func tsSlice(t *testing.T, src, marker, terminator string) string {
	t.Helper()
	start := strings.Index(src, marker)
	if start < 0 {
		t.Fatalf("%q not found; it has been renamed and this guard is checking nothing", marker)
	}
	rest := src[start:]
	end := strings.Index(rest, "\n"+terminator)
	if end < 0 {
		t.Fatalf("could not find the end of %q", marker)
	}
	return rest[:end]
}

// Every Phase 1 block must have a renderer component, an entry in the builder's block
// library, and a place in the frontend's own phase list.
func TestFrontendCoversEveryPhase1Block(t *testing.T) {
	goBlocks := map[string]bool{}
	for _, b := range AvailableBlockTypes(currentPhase) {
		goBlocks[b] = true
	}
	if len(goBlocks) == 0 {
		t.Fatal("the Go registry reported no available blocks; the lookup is broken, not the frontend")
	}

	// The renderer's dispatch table
	rendererSrc, err := os.ReadFile("../../../web/src/components/bio/schema-renderer.tsx")
	if err != nil {
		t.Skipf("cannot read the renderer: %v", err)
	}
	table := tsSlice(t, string(rendererSrc), "const BLOCKS: Record<string, BlockComponent> = {", "};")
	rendered := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^\s+([a-z_]+):\s*[A-Za-z]+,`).FindAllStringSubmatch(table, -1) {
		rendered[m[1]] = true
	}
	compareSets(t, "renderer dispatch table", goBlocks, rendered)

	// The frontend's phase list
	schemaSrc, err := os.ReadFile("../../../web/src/lib/bio/schema.ts")
	if err != nil {
		t.Skipf("cannot read the TypeScript schema: %v", err)
	}
	phase1 := tsSlice(t, string(schemaSrc), "export const PHASE_1_BLOCKS", "]);")
	fromTS := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z_]+)"`).FindAllStringSubmatch(phase1, -1) {
		fromTS[m[1]] = true
	}
	compareSets(t, "PHASE_1_BLOCKS", goBlocks, fromTS)

	// The builder's block library
	//
	// This one is one-directional: a block may legitimately exist without a hand-editable
	// entry, but a library entry for a block Go rejects means the add menu offers something
	// that fails to save.
	editorSrc, err := os.ReadFile("../../../web/src/lib/bio/editor.ts")
	if err != nil {
		t.Skipf("cannot read the editor model: %v", err)
	}
	library := tsSlice(t, string(editorSrc), "export const BLOCK_LIBRARY: BlockSpec[] = [", "];")
	inLibrary := map[string]bool{}
	for _, m := range regexp.MustCompile(`type:\s*"([a-z_]+)"`).FindAllStringSubmatch(library, -1) {
		inLibrary[m[1]] = true
	}
	if len(inLibrary) == 0 {
		t.Fatal("parsed no block types from BLOCK_LIBRARY; the parser is broken, not the library")
	}
	for typ := range inLibrary {
		if !goBlocks[typ] {
			t.Errorf("the builder offers %q, which Go does not allow at phase %d, so adding it "+
				"produces a page that will not save", typ, currentPhase)
		}
	}
	missing := []string{}
	for typ := range goBlocks {
		if !inLibrary[typ] {
			missing = append(missing, typ)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("these blocks exist and render but cannot be added or edited by hand, so they "+
			"are AI-only: %v", missing)
	}
}
