package app

import (
	"net/url"
	"strings"
	"testing"
)

// QR Studio -> /qr list mapping

func TestQRDesignToListFields(t *testing.T) {
	logo := "data:image/png;base64,AAAA"
	f := qrDesignToListFields(map[string]any{
		"dot_style":           "rounded",
		"corner_square_style": "extra-rounded",
		"dot_gradient": map[string]any{"type": "linear", "colorStops": []any{
			map[string]any{"offset": 0, "color": "#111111"}, map[string]any{"offset": 1, "color": "#222222"},
		}},
		"background_color": "#ffffff",
		"error_correction": "h",
	}, &logo, false)
	if *f.DotStyle != "rounded" || *f.EyeStyle != "extra-rounded" || *f.Foreground != "#111111" {
		t.Errorf("style mapping wrong: %+v", f)
	}
	if !f.GradientEnabled || *f.GradientStart != "#111111" || *f.GradientEnd != "#222222" {
		t.Error("gradient mapping wrong")
	}
	if *f.ECLevel != "H" || !f.SetLogo || f.LogoURL == nil {
		t.Error("ec level / logo mapping wrong")
	}
	big := "data:image/png;base64," + strings.Repeat("A", qrListLogoMaxBytes)
	if g := qrDesignToListFields(map[string]any{"dot_color": "#000"}, &big, false); g.SetLogo {
		t.Error("a logo over 256KB must be left as stored")
	}
	if g := qrDesignToListFields(map[string]any{}, nil, true); g.SetLogo {
		t.Error("keepLogo must leave the stored logo")
	}
}

// Format and size are canonical before they reach the QR image cache key.
func TestApplyQRPublicParamsCanonicalises(t *testing.T) {
	keyFor := func(raw string) (string, error) {
		q, _ := url.ParseQuery(raw)
		d := map[string]any{"url": "https://trims.app/q/abc", "scale": 1}
		if err := applyQRPublicParams(d, q); err != nil {
			return "", err
		}
		if _, ok := d["format"]; !ok {
			d["format"] = "png"
		}
		return qrPayloadHash(d), nil
	}
	same := func(a, b string) {
		t.Helper()
		ka, errA := keyFor(a)
		kb, errB := keyFor(b)
		if errA != nil || errB != nil || ka != kb {
			t.Errorf("%q and %q should share a cache key (%v, %v)", a, b, errA, errB)
		}
	}
	same("size=2001", "size=2000")
	same("size=999999", "size=2000")
	same("size=-5", "size=100")
	same("format=PNG", "format=png")
	same("format=png", "")
	if k1, _ := keyFor("size=300"); k1 == "" {
		t.Fatal("expected a key")
	} else if k2, _ := keyFor("size=301"); k1 == k2 {
		t.Error("sizes inside the range must stay distinct")
	}
	if _, err := keyFor("format=gif"); err == nil {
		t.Error("an unknown format should be refused before rendering")
	}
}
