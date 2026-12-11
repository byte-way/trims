package bio

import (
	"encoding/json"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Money handling.
//
// The zero-decimal currency list exists twice (once in Go for storage and reporting,
// once in TypeScript for rendering) because the renderer must format a price without a
// round trip to the server. Duplication across a language boundary is a drift risk, and
// the consequence of drift here is specific and bad: a currency present in one list and
// not the other is a price advertised at a hundredth or a hundred times its real value.
//
// So the lists are compared by parsing the TypeScript, rather than trusted.

func TestZeroDecimalCurrencyListsMatchAcrossLanguages(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/components/bio/blocks/commerce-blocks.tsx")
	if err != nil {
		t.Skipf("cannot read the renderer: %v", err)
	}
	src := string(raw)

	start := strings.Index(src, "const ZERO_DECIMAL")
	if start < 0 {
		t.Fatal("ZERO_DECIMAL not found in commerce-blocks.tsx; the renderer's currency " +
			"list has been renamed and this guard is no longer checking anything")
	}
	open := strings.Index(src[start:], "[")
	close := strings.Index(src[start:], "]")
	if open < 0 || close < 0 || close < open {
		t.Fatal("could not locate the ZERO_DECIMAL array body")
	}
	body := src[start+open : start+close]

	fromTS := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z]{3})"`).FindAllStringSubmatch(body, -1) {
		fromTS[m[1]] = true
	}
	// A parser that returned nothing would make every assertion below
	// pass regardless of what the renderer contains.
	if len(fromTS) == 0 {
		t.Fatal("parsed zero currencies from the renderer; the parser is broken, not the list")
	}

	for c := range zeroDecimalCurrencies {
		if !fromTS[c] {
			t.Errorf("%q has no minor unit in Go but the renderer will divide it by 100, "+
				"showing every price in it at a hundredth of its real value", c)
		}
	}
	for c := range fromTS {
		if !zeroDecimalCurrencies[c] {
			t.Errorf("the renderer treats %q as having no minor unit but Go does not, so "+
				"stored and displayed amounts disagree by a factor of 100", c)
		}
	}
}

func TestCurrencyExponentAndConversion(t *testing.T) {
	cases := []struct {
		currency string
		minor    int64
		wantExp  int
		wantMaj  float64
	}{
		{"usd", 1999, 2, 19.99},
		{"USD", 1999, 2, 19.99}, // case-insensitive
		{" eur ", 500, 2, 5},
		// The whole reason the columns are named _minor: 1000 JPY is ¥1000, not ¥10.
		{"jpy", 1000, 0, 1000},
		{"KRW", 25000, 0, 25000},
		{"clp", 9990, 0, 9990},
		// Unknown codes default to two decimals, which is the common case and the safer
		// guess: understating a price is worse than overstating the precision.
		{"zzz", 1000, 2, 10},
		{"", 1000, 2, 10},
	}
	for _, c := range cases {
		if got := CurrencyExponent(c.currency); got != c.wantExp {
			t.Errorf("CurrencyExponent(%q) = %d, want %d", c.currency, got, c.wantExp)
		}
		if got := MinorToMajor(c.minor, c.currency); got != c.wantMaj {
			t.Errorf("MinorToMajor(%d, %q) = %v, want %v", c.minor, c.currency, got, c.wantMaj)
		}
	}
}

// A price is a claim about money made to a stranger, so bad ones are refused rather than
// rendered as whatever arrived.
func TestProductPriceValidation(t *testing.T) {
	SetReservedAliasChecker(func(string) bool { return false })

	newProduct := func(props map[string]any) PageSchema {
		s := DefaultSchema("Shop")
		sec := Section{Type: "product", Visible: true, Props: map[string]any{
			"name": "Preset pack", "checkoutUrl": "https://store.example.com/p/1",
		}}
		for k, v := range props {
			sec.Props[k] = v
		}
		s.Sections = append(s.Sections, sec)
		return s
	}

	// Valid prices, including free and absent.
	for _, ok := range []map[string]any{
		{},                         // no price at all
		{"priceMinor": float64(0)}, // free
		{"priceMinor": float64(1999), "currency": "usd"},
		{"priceMinor": float64(1000), "currency": "JPY"},
	} {
		s := newProduct(ok)
		if err := s.Validate(currentPhase); err != nil {
			t.Errorf("rejected a valid product %v: %v", ok, err)
		}
	}

	// Invalid ones, each with the reason it matters.
	bad := map[string]map[string]any{
		"negative":              {"priceMinor": float64(-100)},
		"fractional minor unit": {"priceMinor": float64(199.5)},
		"implausibly large":     {"priceMinor": float64(MaxPriceMinor + 1)},
		"currency too long":     {"priceMinor": float64(100), "currency": "dollars"},
		"currency not letters":  {"priceMinor": float64(100), "currency": "u5d"},
		"price not a number":    {"priceMinor": "1999"},
	}
	for name, props := range bad {
		s := newProduct(props)
		if err := s.Validate(currentPhase); err == nil {
			t.Errorf("%s: accepted, so a public page would advertise it", name)
		}
	}
}

// The product block must be sellable and trackable: its checkout URL is a urlProp, which
// is what makes it a TRIMS short link and closes the attribution loop without TRIMS ever
// processing a payment. If this regresses, the feature loses its entire justification.
func TestProductBlockIsTrackedAndAvailable(t *testing.T) {
	if !KnownBlockType("product") {
		t.Fatal("product is not a known block type")
	}
	if got := BlockURLProp("product"); got != "checkoutUrl" {
		t.Errorf("BlockURLProp(product) = %q, want checkoutUrl. Without a URL prop the "+
			"checkout link is not turned into a TRIMS short link, so the click is "+
			"untracked and the sale cannot be attributed.", got)
	}
	available := AvailableBlockTypes(currentPhase)
	sort.Strings(available)
	found := false
	for _, b := range available {
		if b == "product" {
			found = true
		}
	}
	if !found {
		t.Errorf("product is not available at phase %d, so it cannot be used: %v", currentPhase, available)
	}
}

// A product's checkout URL is user-supplied and lands in an href, so it goes through the
// same scheme screening as every other destination.
func TestProductCheckoutURLIsScreened(t *testing.T) {
	SetReservedAliasChecker(func(string) bool { return false })
	s := DefaultSchema("Shop")
	s.Sections = append(s.Sections, Section{
		Type: "product", Visible: true,
		Props: map[string]any{
			"name": "Bad", "checkoutUrl": "javascript:alert(1)",
		},
	})
	if err := s.Validate(currentPhase); err == nil {
		t.Fatal("a javascript: checkout URL was accepted; it renders straight into an href")
	}
}

// Round-tripping must preserve the money fields exactly. A price that survives a save as
// a float with a rounding error is a price that changes on its own.
func TestProductRoundTripPreservesPrice(t *testing.T) {
	s := DefaultSchema("Shop")
	s.Sections = append(s.Sections, Section{
		Type: "product", Visible: true,
		Props: map[string]any{
			"name": "Pack", "checkoutUrl": "https://store.example.com/p/1",
			"priceMinor": float64(1999), "currency": "usd",
		},
	})
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back PageSchema
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	got := back.Sections[len(back.Sections)-1]
	if v, _ := got.Props["priceMinor"].(float64); v != 1999 {
		t.Errorf("priceMinor round-tripped to %v, want 1999", v)
	}
	if got.StringProp("currency") != "usd" {
		t.Errorf("currency round-tripped to %q", got.StringProp("currency"))
	}
}
