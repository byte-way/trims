package app

import (
	"net/url"
	"strings"
	"testing"
)

// UTM rewrite on PATCH

func TestRewriteDestinationUTMs(t *testing.T) {
	s := func(v string) *string { return &v }
	in := "https://shop.example/p?id=7&utm_source=old&utm_medium=email&x=%2F"
	got := rewriteDestinationUTMs(in, map[string]*string{
		"utm_source": s("news"), "utm_medium": s(""), "utm_campaign": nil, "utm_term": s("shoes"), "utm_content": nil,
	})
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("utm_source") != "news" || q.Has("utm_medium") || q.Get("utm_term") != "shoes" {
		t.Errorf("UTMs not rewritten: %s", got)
	}
	if q.Get("id") != "7" || !strings.Contains(got, "x=%2F") {
		t.Errorf("other params must be kept verbatim: %s", got)
	}
	if out := rewriteDestinationUTMs("mailto:a@b.c", map[string]*string{"utm_source": s("x")}); out != "mailto:a@b.c" {
		t.Error("non-http URLs must be untouched")
	}
}

// Geo rule edits evict every per-country cache entry they touch.
func TestGeoRedirectCacheKeys(t *testing.T) {
	got := geoRedirectCacheKeys("Ab3dE9x", []string{"us", "US", " gb ", "", "DE"})
	want := []string{"geo:Ab3dE9x:US", "geo:Ab3dE9x:GB", "geo:Ab3dE9x:DE"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// Preview media URLs must be absolute http(s) URLs.
func TestValidatePreviewMediaURL(t *testing.T) {
	for _, ok := range []string{"", "  ", "https://cdn.example.com/og.png", "HTTP://example.com/v.mp4"} {
		if _, err := validatePreviewMediaURL("Preview image", ok); err != nil {
			t.Errorf("%q should be accepted, got %v", ok, err)
		}
	}
	for _, bad := range []string{
		"javascript:alert(document.cookie)",
		"data:image/svg+xml;base64,PHN2Zz4=",
		"/relative/og.png",
		"//cdn.example.com/og.png",
		"ftp://example.com/og.png",
		"https://" + strings.Repeat("a", maxPreviewMediaURLLength) + ".example/x.png",
	} {
		if _, err := validatePreviewMediaURL("Preview image", bad); err == nil {
			t.Errorf("%q should be refused", bad)
		}
	}
}

// Free-text fields have a size limit on create and PATCH.
func TestCheckLinkTextFields(t *testing.T) {
	s := func(v string) *string { return &v }
	if err := checkLinkTextFields(linkTextFieldsFor(s("ok"), s(""), nil, s("newsletter"), nil, nil, nil, nil)...); err != nil {
		t.Fatalf("normal values should pass, got %v", err)
	}
	// Characters, not bytes: 2000 three-byte runes are within the description limit.
	if err := checkLinkTextFields(linkTextFieldsFor(s(strings.Repeat("ア", maxLinkDescriptionRunes)), nil, nil, nil, nil, nil, nil, nil)...); err != nil {
		t.Fatalf("a description at the limit should pass, got %v", err)
	}
	cases := map[string][]linkTextField{
		"Description":  linkTextFieldsFor(s(strings.Repeat("a", maxLinkDescriptionRunes+1)), nil, nil, nil, nil, nil, nil, nil),
		"Comments":     linkTextFieldsFor(nil, s(strings.Repeat("a", maxLinkCommentsRunes+1)), nil, nil, nil, nil, nil, nil),
		"External ID":  linkTextFieldsFor(nil, nil, s(strings.Repeat("a", maxLinkExternalIDRunes+1)), nil, nil, nil, nil, nil),
		"utm_campaign": linkTextFieldsFor(nil, nil, nil, nil, nil, s(strings.Repeat("a", maxLinkUTMRunes+1)), nil, nil),
		"utm_content":  linkTextFieldsFor(nil, nil, nil, nil, nil, nil, nil, s(strings.Repeat("a", maxLinkUTMRunes+1))),
	}
	for label, fields := range cases {
		err := checkLinkTextFields(fields...)
		if err == nil || !strings.HasPrefix(err.Error(), label) {
			t.Errorf("%s over its limit: got %v", label, err)
		}
	}
}
