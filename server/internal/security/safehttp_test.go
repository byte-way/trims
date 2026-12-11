package security

import (
	"context"
	"net"
	"strings"
	"testing"
)

func TestIsUnsafeDialIP(t *testing.T) {
	cases := []struct {
		ip     string
		unsafe bool
	}{
		{"169.254.169.254", true}, // cloud metadata (link-local)
		{"127.0.0.1", true},       // loopback
		{"10.1.2.3", true},        // RFC1918
		{"172.16.5.4", true},      // RFC1918
		{"192.168.1.1", true},     // RFC1918
		{"100.64.0.1", true},      // CGNAT
		{"192.0.0.1", true},       // IETF protocol assignments
		{"198.18.0.1", true},      // benchmarking
		{"240.0.0.1", true},       // reserved
		{"0.0.0.0", true},         // unspecified
		{"::1", true},             // IPv6 loopback
		{"fc00::1", true},         // IPv6 ULA
		{"fe80::1", true},         // IPv6 link-local
		{"8.8.8.8", false},        // public
		{"1.1.1.1", false},        // public
		{"93.184.216.34", false},  // public (example.com)

		// Ranges the list must cover.
		{"0.1.2.3", true},                              // 0.0.0.0/8 "this network"
		{"::ffff:127.0.0.1", true},                     // IPv4-mapped loopback
		{"::ffff:100.64.0.1", true},                    // IPv4-mapped CGNAT
		{"64:ff9b::a9fe:a9fe", true},                   // NAT64 -> 169.254.169.254
		{"64:ff9b::7f00:1", true},                      // NAT64 -> 127.0.0.1
		{"64:ff9b::a00:1", true},                       // NAT64 -> 10.0.0.1
		{"64:ff9b::808:808", false},                    // NAT64 -> 8.8.8.8 stays reachable on DNS64 hosts
		{"64:ff9b:1::1", true},                         // local-use NAT64
		{"2002:7f00:1::1", true},                       // 6to4 -> 127.0.0.1
		{"2002:808:808::1", true},                      // 6to4 is refused as a whole
		{"2001:0:4136:e378:8000:63bf:3fff:fdd2", true}, // Teredo
		{"fec0::1", true},                              // site-local
		{"::7f00:1", true},                             // IPv4-compatible 127.0.0.1
		{"::ffff:0:a9fe:a9fe", true},                   // IPv4-translated (SIIT) 169.254.169.254
		{"2001:4860:4860::8888", false},                // public IPv6 (not Teredo)
		{"2606:4700:4700::1111", false},                // public IPv6
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if got := IsUnsafeDialIP(ip); got != c.unsafe {
			t.Errorf("IsUnsafeDialIP(%s) = %v, want %v", c.ip, got, c.unsafe)
		}
	}
	if !IsUnsafeDialIP(nil) {
		t.Error("IsUnsafeDialIP(nil) should be true (fail closed)")
	}
}

func TestSafeDialControlBlocksInternal(t *testing.T) {
	if err := safeDialControl("tcp", "169.254.169.254:80", nil); err == nil {
		t.Error("safeDialControl should block cloud metadata endpoint")
	}
	if err := safeDialControl("tcp", "127.0.0.1:6379", nil); err == nil {
		t.Error("safeDialControl should block loopback")
	}
	if err := safeDialControl("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("safeDialControl should allow public IP, got %v", err)
	}
	if err := safeDialControl("tcp6", "[64:ff9b::a9fe:a9fe]:80", nil); err == nil {
		t.Error("safeDialControl should block the metadata endpoint reached through NAT64")
	}
	if err := safeDialControl("tcp6", "[2002:7f00:1::1]:6379", nil); err == nil {
		t.Error("safeDialControl should block loopback reached through 6to4")
	}
}

// A repeat flag must not rewrite the row or add another security alert.
// The statement only matches when the verdict changes.
func TestFlagLinkMaliciousIsIdempotent(t *testing.T) {
	for _, must := range []string{
		"is_malicious IS DISTINCT FROM TRUE",
		"malicious_reason IS DISTINCT FROM $2",
		"deleted_at IS NULL",
	} {
		if !strings.Contains(flagLinkMaliciousSQL, must) {
			t.Errorf("flag statement lost %q", must)
		}
	}
	// No database: nothing to do, and no panic.
	if err := FlagLinkMalicious(context.Background(), "abc1234", "PHISHING_BLOCKLIST"); err != nil {
		t.Fatalf("got %v", err)
	}
}
