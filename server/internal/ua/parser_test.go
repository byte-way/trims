package ua

import (
	"strings"
	"testing"
)

// A User-Agent whose lower-case form is longer than itself must not panic
// extractModel (slice bounds out of range): the analytics click workers have no
// recover, so a panic would take the whole process down.
func TestParseFullDoesNotPanicOnLengthChangingLowercase(t *testing.T) {
	// U+023A lower-cases from 2 bytes to 3; U+0130 from 2 bytes to 3 ("i̇").
	prefixes := []string{"Ⱥ", "ȺȺȺȺ", "İ", "Ⱥİ", "\u212a"}
	tokens := []string{"poco", "redmi", "pixel", "oneplus", "huawei", "sm-", "samsung"}
	for _, p := range prefixes {
		for _, tok := range tokens {
			for _, ua := range []string{
				p + tok,
				p + tok + " 7",
				p + "x " + tok + "; Build",
				strings.Repeat(p, 200) + tok,
			} {
				func() {
					defer func() {
						if r := recover(); r != nil {
							t.Fatalf("parseFull(%q) panicked: %v", ua, r)
						}
					}()
					_ = parseFull(ua)
					_ = ParseFull(ua)
				}()
			}
		}
	}
}

func TestExtractModelCaseInsensitiveFallback(t *testing.T) {
	cases := []struct{ ua, token, want string }{
		{"Mozilla/5.0 (Linux; Android 14; Pixel 8 Pro)", "Pixel", "8 Pro"},
		{"Mozilla/5.0 (Linux; Android 13; poco F5)", "POCO", "F5"},
		{"Mozilla/5.0 (Linux; Android 12; SM-G991B)", "SM-", "G991B"},
		{"Ⱥpoco X3", "POCO", "X3"},
		{"no match here", "POCO", ""},
	}
	for _, c := range cases {
		if got := extractModel(c.ua, c.token); got != c.want {
			t.Errorf("extractModel(%q, %q) = %q, want %q", c.ua, c.token, got, c.want)
		}
	}
}

func TestParseFullKnownDevices(t *testing.T) {
	r := ParseFull("Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36")
	if r.DeviceName != "Pixel 8" || r.OS != "Android" || r.Browser != "Chrome" {
		t.Fatalf("unexpected parse: %+v", r)
	}
}
