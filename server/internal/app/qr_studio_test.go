package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCleanQRDesignDropsUnknownAndURL(t *testing.T) {
	in := map[string]any{
		"dot_style": "rounded", "url": "https://evil.example", "data": "x",
		"verify": false, "dot_color": "#000000", "nonsense": 1, "logo_size": nil,
	}
	out := cleanQRDesign(in)
	for _, k := range []string{"url", "data", "verify", "nonsense", "logo_size"} {
		if _, ok := out[k]; ok {
			t.Errorf("%s must be dropped", k)
		}
	}
	if out["dot_style"] != "rounded" || out["dot_color"] != "#000000" {
		t.Errorf("allowed fields lost: %v", out)
	}
}

func TestQRScanURL(t *testing.T) {
	old := cfg.BaseURL
	cfg.BaseURL = "https://trims.app/"
	defer func() { cfg.BaseURL = old }()
	if got := (&qrLink{Slug: "spring"}).ScanURL(); got != "https://trims.app/q/spring" {
		t.Fatalf("platform scan url = %q", got)
	}
	if got := (&qrLink{Slug: "spring", Host: "go.acme.com"}).ScanURL(); got != "https://go.acme.com/q/spring" {
		t.Fatalf("custom domain scan url = %q", got)
	}
}

func TestQRPayloadHashIsStable(t *testing.T) {
	a := map[string]any{"dot_style": "rounded", "size": 300, "url": "u"}
	b := map[string]any{"url": "u", "size": 300, "dot_style": "rounded"}
	if qrPayloadHash(a) != qrPayloadHash(b) {
		t.Fatal("hash must not depend on map order")
	}
	b["size"] = 301
	if qrPayloadHash(a) == qrPayloadHash(b) {
		t.Fatal("hash must change with the design")
	}
}

func TestResolveQRLogoRefusesNonHTTPSAndPrivate(t *testing.T) {
	ctx := context.Background()
	for _, raw := range []string{"http://example.com/a.png", "file:///etc/passwd", "ftp://x/y", "javascript:alert(1)"} {
		if _, err := resolveQRLogo(ctx, raw); err == nil {
			t.Errorf("expected refusal for %q", raw)
		}
	}
	// A loopback https server is refused by the SSRF-guarded dialer.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n"))
	}))
	defer srv.Close()
	if _, err := resolveQRLogo(ctx, srv.URL+"/logo.png"); err == nil {
		t.Fatal("loopback logo URL must be refused")
	}
	if got, err := resolveQRLogo(ctx, "data:image/png;base64,AAAA"); err != nil || !strings.HasPrefix(got, "data:image/png") {
		t.Fatalf("data URI must pass through: %q %v", got, err)
	}
}
