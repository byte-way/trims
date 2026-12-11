package analytics

import (
	"net/url"
	"testing"
)

func TestIsQRScannerUA(t *testing.T) {
	yes := []string{
		"ZXing (Android)",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) QRReader/4.2",
		"QR Code Reader by Scan 2.1",
		"QRbot/3.0 CFNetwork/1474",
	}
	no := []string{
		"",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/126.0 Mobile Safari/537.36",
		"Nessus vulnerability scanner",
		"WhatsApp/2.23.20.0",
	}
	for _, ua := range yes {
		if !IsQRScannerUA(ua) {
			t.Errorf("expected scanner: %q", ua)
		}
	}
	for _, ua := range no {
		if IsQRScannerUA(ua) {
			t.Errorf("expected NOT scanner: %q", ua)
		}
	}
}

func TestQRParam(t *testing.T) {
	if !HasQRParam(url.Values{"qr": {"1"}}) || HasQRParam(url.Values{"qr": {"0"}}) || HasQRParam(url.Values{}) {
		t.Fatal("HasQRParam mismatch")
	}
	got, removed := StripQRParam("qr=1&utm_source=flyer")
	if !removed || got != "utm_source=flyer" {
		t.Fatalf("StripQRParam = %q %v", got, removed)
	}
	if got, removed := StripQRParam("utm_source=qrcode"); removed || got != "utm_source=qrcode" {
		t.Fatalf("must not touch unrelated params: %q %v", got, removed)
	}
}
