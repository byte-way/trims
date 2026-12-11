package integrations

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/urlintel"
)

func TestCheckDestinationWithoutDNS(t *testing.T) {
	ctx := context.Background()
	for raw, wantOK := range map[string]bool{
		"https://example.com/page":      true,
		"http://example.com":            true,
		"javascript:alert(1)":           false,
		"data:text/html,<script>":       false,
		"ftp://example.com/file":        false,
		"https:///nohost":               false,
		"http://10.0.0.1/admin":         false,
		"http://169.254.169.254/latest": false,
		"http://[::1]/":                 false,
		"http://localhost:8080/":        false,
		"http://printer.local/":         false,
		"http://db.internal/":           false,
		"http://127.1/":                 false, // browsers read this as 127.0.0.1
		"http://2130706433/":            false,
		"http://0x7f000001/":            false,
		"http://example.com.":           true,
	} {
		err := CheckDestination(ctx, raw, false)
		if (err == nil) != wantOK {
			t.Errorf("CheckDestination(%q) error = %v, want ok=%v", raw, err, wantOK)
		}
	}
}

func TestCheckDestinationWithDNSRejectsPrivateLiterals(t *testing.T) {
	// IP literals resolve locally, so no network is needed.
	for _, raw := range []string{"http://127.0.0.1/", "http://10.1.2.3/", "javascript:alert(1)"} {
		if err := CheckDestination(context.Background(), raw, true); err == nil {
			t.Errorf("CheckDestination(%q, dns) must fail", raw)
		}
	}
}

func TestCheckDestinationUsesBlocklist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "malware.txt")
	if err := os.WriteFile(path, []byte("evil.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("URLINTEL_MALWARE_DOMAINS_FILE", path)
	urlintel.Default().Reload()

	if err := CheckDestination(context.Background(), "https://login.evil.example/x", false); err != ErrDangerousDestination {
		t.Fatalf("blocklisted destination: err = %v, want ErrDangerousDestination", err)
	}
	t.Setenv("SAFE_BROWSING_ENABLED", "false")
	if err := CheckDestination(context.Background(), "https://login.evil.example/x", false); err != nil {
		t.Fatalf("scan switched off must allow, got %v", err)
	}
}

func TestCreationPaused(t *testing.T) {
	orig := pauseSetting
	t.Cleanup(func() { pauseSetting = orig })

	pauseSetting = func(context.Context) platformflags.Setting { return platformflags.Setting{} }
	if _, paused := CreationPaused(context.Background()); paused {
		t.Fatal("not paused")
	}
	pauseSetting = func(context.Context) platformflags.Setting {
		return platformflags.Setting{Enabled: true, Reason: "Abuse wave, back soon"}
	}
	if msg, paused := CreationPaused(context.Background()); !paused || msg != "Abuse wave, back soon" {
		t.Fatalf("paused = %v, msg = %q", paused, msg)
	}
	pauseSetting = func(context.Context) platformflags.Setting { return platformflags.Setting{Enabled: true} }
	if msg, paused := CreationPaused(context.Background()); !paused || msg == "" {
		t.Fatalf("default message missing: %v %q", paused, msg)
	}
}
