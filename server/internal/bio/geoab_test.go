package bio

import (
	"strconv"
	"strings"
	"testing"
)

// Country routing and split testing.
//
// Both resolve entirely from the schema plus the visitor context, so they are testable
// without a database, which is the point of resolving them there rather than in a query.
//
// The properties worth protecting are not "does it pick the right one". They are:
//   * a visitor whose country is unknown still sees something (that is a large minority)
//   * the same visitor always gets the same variant (or the measurement is meaningless)
//   * the realised split matches the configured one
//   * a tracked short link is preferred over the raw URL (or the test can never conclude)
//   * no resolved value can come from the stored schema, because it lands in an href

func geoSection(rules []any, fallbackTitle, fallbackURL string) Section {
	return Section{
		ID: "geo", Type: "geo_smart", Visible: true,
		Props: map[string]any{
			"rules":         rules,
			"fallbackTitle": fallbackTitle,
			"fallbackUrl":   fallbackURL,
		},
	}
}

func geoRule(countries []string, title, url, short string) map[string]any {
	cs := make([]any, 0, len(countries))
	for _, c := range countries {
		cs = append(cs, c)
	}
	m := map[string]any{"countries": cs, "title": title, "url": url}
	if short != "" {
		m["trimsShortUrl"] = short
	}
	return m
}

func TestGeoSmartPicksTheMatchingRule(t *testing.T) {
	s := geoSection([]any{
		geoRule([]string{"US", "CA"}, "Shop (US)", "https://us.example", "https://trims.app/us"),
		geoRule([]string{"DE", "FR"}, "Shop (EU)", "https://eu.example", "https://trims.app/eu"),
	}, "Shop", "https://global.example")

	cases := map[string]struct{ title, url, from string }{
		"US": {"Shop (US)", "https://trims.app/us", "US"},
		"CA": {"Shop (US)", "https://trims.app/us", "CA"},
		"DE": {"Shop (EU)", "https://trims.app/eu", "DE"},
		// No rule covers Japan.
		"JP": {"Shop", "https://global.example", "fallback"},
	}
	for country, want := range cases {
		sec := s
		sec.Props = copyProps(s.Props)
		resolveGeoSmart(&sec, VisitorContext{Country: country})

		if got := sec.StringProp(propResolvedTitle); got != want.title {
			t.Errorf("%s: title %q, want %q", country, got, want.title)
		}
		if got := sec.StringProp(propResolvedURL); got != want.url {
			t.Errorf("%s: url %q, want %q", country, got, want.url)
		}
		if got := sec.StringProp(propResolvedFrom); got != want.from {
			t.Errorf("%s: resolvedFrom %q, want %q", country, got, want.from)
		}
	}
}

// An unknown country is a large minority of real traffic: a VPN, a corporate network, a
// private range, a deployment with no GeoIP database. Those visitors must get the fallback,
// not an empty block.
func TestGeoSmartWithUnknownCountryUsesTheFallback(t *testing.T) {
	s := geoSection([]any{
		geoRule([]string{"US"}, "Shop (US)", "https://us.example", ""),
	}, "Shop", "https://global.example")

	resolveGeoSmart(&s, VisitorContext{Country: ""})
	if got := sGet(&s, propResolvedURL); got != "https://global.example" {
		t.Fatalf("an unknown country resolved to %q; that whole cohort would see nothing", got)
	}
}

// Country codes are compared normalised, so a creator who typed "us" gets the rule they
// meant rather than one that never fires.
func TestGeoSmartMatchesCountryCasing(t *testing.T) {
	s := geoSection([]any{
		geoRule([]string{" us ", "ca"}, "Shop (NA)", "https://na.example", ""),
	}, "Shop", "https://global.example")

	resolveGeoSmart(&s, VisitorContext{Country: "US"})
	if got := sGet(&s, propResolvedTitle); got != "Shop (NA)" {
		t.Errorf("a lowercase country code did not match: resolved %q", got)
	}
}

// A rule with no destination must not shadow the fallback. Otherwise a half-filled rule
// blanks the block for an entire country and nothing reports it.
func TestGeoSmartSkipsAnIncompleteRule(t *testing.T) {
	s := geoSection([]any{
		geoRule([]string{"US"}, "Coming soon", "", ""),
	}, "Shop", "https://global.example")

	resolveGeoSmart(&s, VisitorContext{Country: "US"})
	if got := sGet(&s, propResolvedURL); got != "https://global.example" {
		t.Errorf("an empty rule shadowed the fallback: resolved %q", got)
	}
}

// With no fallback and no match there is nothing correct to render.
func TestGeoSmartWithNothingToShowResolvesToNothing(t *testing.T) {
	s := geoSection(nil, "", "")
	resolveGeoSmart(&s, VisitorContext{Country: "US"})
	if got := sGet(&s, propResolvedURL); got != "" {
		t.Errorf("resolved to %q with no rules and no fallback", got)
	}
}

// The section-level tracked link wins over the raw fallback URL, for the reason the whole
// feature exists: an untracked destination is the one part of the page generating no data.
func TestGeoSmartFallbackPrefersTheTrackedLink(t *testing.T) {
	s := geoSection(nil, "Shop", "https://global.example")
	s.TrimsShortURL = "https://trims.app/glob"

	resolveGeoSmart(&s, VisitorContext{Country: "US"})
	if got := sGet(&s, propResolvedURL); got != "https://trims.app/glob" {
		t.Errorf("fallback resolved to %q rather than the tracked short link", got)
	}
}

// A/B test

func abSection(splitPercent int, winnerID string) Section {
	props := map[string]any{
		"variants": []any{
			map[string]any{"title": "Book a call", "url": "https://a.example",
				"trimsShortUrl": "https://trims.app/aaa"},
			map[string]any{"title": "Get a quote", "url": "https://b.example",
				"trimsShortUrl": "https://trims.app/bbb"},
		},
		"splitPercent": float64(splitPercent),
	}
	if winnerID != "" {
		props["winnerId"] = winnerID
	}
	return Section{ID: "ab", Type: "ab_test", Visible: true, Props: props}
}

// The realised split must match the configured one. A 70/30 that runs 50/50 gives
// a result that looks fine and is wrong.
func TestABTestSplitIsHonoured(t *testing.T) {
	for _, split := range []int{50, 70, 90, 10} {
		countA := 0
		for b := 0; b < BucketCount; b++ {
			s := abSection(split, "")
			resolveABTest(&s, VisitorContext{Bucket: b})
			if sGet(&s, propResolvedFrom) == "a" {
				countA++
			}
		}
		want := split * BucketCount / 100
		if countA != want {
			t.Errorf("split %d%%: %d of %d buckets went to A, want %d",
				split, countA, BucketCount, want)
		}
	}
}

// Same visitor, same variant, every time. A variant that changes between page loads is a
// page changing under the visitor and a measurement of nothing.
func TestABTestAssignmentIsStable(t *testing.T) {
	const hash = "b6a1c4f0d9e2" // stands in for a salted visitor digest
	bucket := BucketFromVisitorHash(hash)
	for i := 0; i < 25; i++ {
		if got := BucketFromVisitorHash(hash); got != bucket {
			t.Fatalf("the same visitor hash produced bucket %d then %d", bucket, got)
		}
	}

	first := ""
	for i := 0; i < 25; i++ {
		s := abSection(50, "")
		resolveABTest(&s, VisitorContext{Bucket: bucket})
		got := sGet(&s, propResolvedURL)
		if i == 0 {
			first = got
			continue
		}
		if got != first {
			t.Fatalf("the same visitor was assigned %q then %q", first, got)
		}
	}
}

// A declared winner goes to everyone. That is applying the winner (one field, applied at
// serve time, and reversible) rather than a background job rewriting a published page.
func TestABTestWinnerOverridesTheSplit(t *testing.T) {
	for _, winner := range []string{"a", "b"} {
		want := "https://trims.app/aaa"
		if winner == "b" {
			want = "https://trims.app/bbb"
		}
		for b := 0; b < BucketCount; b++ {
			s := abSection(50, winner)
			resolveABTest(&s, VisitorContext{Bucket: b})
			if got := sGet(&s, propResolvedURL); got != want {
				t.Fatalf("winner %q, bucket %d: resolved %q, want %q", winner, b, got, want)
			}
		}
	}
}

// A test needs two sides. One is a link with extra machinery, and rendering it would report
// a comparison that is not happening.
func TestABTestWithOneVariantResolvesToNothing(t *testing.T) {
	s := Section{ID: "ab", Type: "ab_test", Visible: true, Props: map[string]any{
		"variants": []any{
			map[string]any{"title": "Only one", "url": "https://a.example"},
		},
	}}
	resolveABTest(&s, VisitorContext{Bucket: 3})
	if got := sGet(&s, propResolvedURL); got != "" {
		t.Errorf("a one-sided test resolved to %q", got)
	}
}

// Variants must serve their tracked links. Per-variant click counts are the entire basis of
// the result, and they come from the links.
func TestABTestServesTrackedLinks(t *testing.T) {
	for b := 0; b < BucketCount; b++ {
		s := abSection(50, "")
		resolveABTest(&s, VisitorContext{Bucket: b})
		if got := sGet(&s, propResolvedURL); !strings.HasPrefix(got, "https://trims.app/") {
			t.Fatalf("bucket %d resolved to the raw destination %q, so its clicks would not be "+
				"counted and the test could never conclude", b, got)
		}
	}
}

// Bucket mapping

func TestVariantForBucketEdges(t *testing.T) {
	// A paused test puts everyone on one side, which is how a test is stopped without
	// losing its history.
	for b := 0; b < BucketCount; b++ {
		if VariantForBucket(b, 100) != 0 {
			t.Errorf("split 100 sent bucket %d to variant B", b)
		}
		if VariantForBucket(b, 0) != 1 {
			t.Errorf("split 0 sent bucket %d to variant A", b)
		}
	}
	// A 50/50 split must be exactly even, not five-four.
	a := 0
	for b := 0; b < BucketCount; b++ {
		if VariantForBucket(b, 50) == 0 {
			a++
		}
	}
	if a != BucketCount/2 {
		t.Errorf("a 50/50 split gave %d buckets to A out of %d", a, BucketCount)
	}
}

// An unidentifiable visitor must get a stable bucket, not a random one. A random draw flips
// the variant on every reload, which the visitor sees as the page changing under them.
func TestBucketForUnknownVisitorIsStable(t *testing.T) {
	if a, b := BucketFromVisitorHash(""), BucketFromVisitorHash(""); a != b {
		t.Fatal("an empty visitor hash produced different buckets")
	}
	if b := BucketFromVisitorHash(""); b < 0 || b >= BucketCount {
		t.Errorf("bucket %d is out of range", b)
	}
}

// Different visitors must land across the range. A fold that collapsed every digest to one
// bucket would make every test single-sided while looking like it worked.
func TestBucketsSpreadAcrossTheRange(t *testing.T) {
	seen := map[int]bool{}
	for i := 0; i < 400; i++ {
		seen[BucketFromVisitorHash("visitor-digest-"+strconv.Itoa(i))] = true
	}
	if len(seen) < BucketCount {
		t.Errorf("400 distinct visitors landed in only %d of %d buckets; the assignment is "+
			"not spreading and one side of every test would starve", len(seen), BucketCount)
	}
}

func TestNormalizeCountry(t *testing.T) {
	ok := map[string]string{"us": "US", " De ": "DE", "GB": "GB"}
	for in, want := range ok {
		if got := NormalizeCountry(in); got != want {
			t.Errorf("NormalizeCountry(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "U", "USA", "1A", "u1", "--", "us-CA"} {
		if got := NormalizeCountry(bad); got != "" {
			t.Errorf("NormalizeCountry(%q) = %q, want empty", bad, got)
		}
	}
}

func TestGeoSmartValidation(t *testing.T) {
	ok := DefaultSchema("Test")
	ok.Sections = append(ok.Sections, geoSection([]any{
		geoRule([]string{"US"}, "US shop", "https://us.example", ""),
		geoRule([]string{"DE"}, "EU shop", "https://eu.example", ""),
	}, "Shop", "https://global.example"))
	if err := ok.Validate(currentPhase); err != nil {
		t.Fatalf("a valid geo block was rejected: %v", err)
	}

	bad := map[string][]any{
		// A javascript: destination inside a rule. The top-level urlProp check cannot see
		// into the list, so this is the only place it can be caught.
		"hostile rule url": {geoRule([]string{"US"}, "x", "javascript:alert(1)", "")},
		"bad country code": {geoRule([]string{"USA"}, "x", "https://a.example", "")},
		"no countries":     {geoRule(nil, "x", "https://a.example", "")},
		// The same country in two rules means one of them can never fire, and the creator
		// cannot tell which by looking.
		"duplicate country": {
			geoRule([]string{"US"}, "one", "https://a.example", ""),
			geoRule([]string{"US"}, "two", "https://b.example", ""),
		},
	}
	for name, rules := range bad {
		p := DefaultSchema("Test")
		p.Sections = append(p.Sections, geoSection(rules, "Shop", "https://global.example"))
		if err := p.Validate(currentPhase); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestABTestValidation(t *testing.T) {
	ok := DefaultSchema("Test")
	ok.Sections = append(ok.Sections, abSection(70, ""))
	if err := ok.Validate(currentPhase); err != nil {
		t.Fatalf("a valid A/B block was rejected: %v", err)
	}

	bad := map[string]map[string]any{
		// Assignment comes from ten buckets, so a 55% split would be served as
		// 50% and the creator comparing configured against realised would conclude the
		// assignment is broken.
		"unrepresentable split": {"splitPercent": float64(55)},
		"split out of range":    {"splitPercent": float64(150)},
		"fractional split":      {"splitPercent": 50.5},
		"one variant": {"variants": []any{
			map[string]any{"title": "a", "url": "https://a.example"},
		}},
		"variant with no url": {"variants": []any{
			map[string]any{"title": "a", "url": "https://a.example"},
			map[string]any{"title": "b"},
		}},
		"hostile variant url": {"variants": []any{
			map[string]any{"title": "a", "url": "https://a.example"},
			map[string]any{"title": "b", "url": "javascript:alert(1)"},
		}},
		"conversions metric": {"winnerMetric": "conversions"},
		// Anything but a or b falls through resolveABTest's switch and would put every
		// visitor on variant B.
		"invented winner": {"winnerId": "c"},
	}
	for name, override := range bad {
		s := abSection(50, "")
		for k, v := range override {
			s.Props[k] = v
		}
		p := DefaultSchema("Test")
		p.Sections = append(p.Sections, s)
		if err := p.Validate(currentPhase); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Resolved props land in an href, so a stored schema must never supply its own.
func TestValidateStripsResolvedPropsOnGeoAndAB(t *testing.T) {
	for _, typ := range []string{"geo_smart", "ab_test"} {
		var s Section
		if typ == "geo_smart" {
			s = geoSection(nil, "Shop", "https://global.example")
		} else {
			s = abSection(50, "")
		}
		s.Props[propResolvedURL] = "javascript:alert(1)"
		s.Props[propResolvedTitle] = "Injected"

		p := DefaultSchema("Test")
		p.Sections = append(p.Sections, s)
		if err := p.Validate(currentPhase); err != nil {
			t.Fatalf("%s: Validate: %v", typ, err)
		}
		if v, present := p.Sections[1].Props[propResolvedURL]; present {
			t.Errorf("%s: a stored resolvedUrl survived validation as %v, and it goes straight "+
				"into an href", typ, v)
		}
	}
}

// Both blocks provision links per list entry, not on the section. A shared link would make
// "did the US destination outperform the EU one" and "did variant B win" unanswerable while
// the block still looked like it was working.
func TestGeoAndABProvisionPerEntry(t *testing.T) {
	// geo_smart's fallback is a section-level destination and does get a urlProp.
	if got := BlockURLProp("geo_smart"); got != "fallbackUrl" {
		t.Errorf("geo_smart urlProp is %q, want fallbackUrl; the everyone-else destination "+
			"would be untracked", got)
	}
	// ab_test has no section-level destination at all.
	if got := BlockURLProp("ab_test"); got != "" {
		t.Errorf("ab_test registers urlProp %q; both sides live in the variants list", got)
	}
}

// helpers

func copyProps(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func sGet(s *Section, key string) string { return s.StringProp(key) }
