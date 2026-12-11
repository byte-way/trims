package ipintel

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/zap"
)

func writeList(t *testing.T, lines string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "list.txt")
	if err := os.WriteFile(p, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCIDRSetMembership(t *testing.T) {
	set, err := loadCIDRSet(writeList(t, `
# comment line
10.8.0.0/24
203.0.113.0/24
198.51.100.7
192.0.2.128/25
2001:db8::/32

;another comment
`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	in := []string{
		"203.0.113.0", "203.0.113.1", "203.0.113.255", // full /24 inclusive
		"198.51.100.7", // bare address -> /32
		"192.0.2.128",  // /25 lower bound
		"192.0.2.255",  // /25 upper bound
		"2001:db8::1",  // v6 prefix
		"10.8.0.5",     // private, but membership is a pure set question
	}
	for _, ip := range in {
		if !set.contains(net.ParseIP(ip)) {
			t.Errorf("expected %s to be in the set", ip)
		}
	}

	out := []string{
		"203.0.112.255",                // one below the range
		"203.0.114.0",                  // one above
		"198.51.100.6", "198.51.100.8", // either side of the /32
		"192.0.2.127", // one below the /25
		"2001:db9::1", // outside the v6 prefix
		"8.8.8.8",
	}
	for _, ip := range out {
		if set.contains(net.ParseIP(ip)) {
			t.Errorf("expected %s NOT to be in the set", ip)
		}
	}
}

// These lists routinely contain nested and adjacent prefixes. Merging must not
// lose coverage, because the probe assumes non-overlapping ranges.
func TestCIDRSetMergesNestedAndAdjacent(t *testing.T) {
	set, err := loadCIDRSet(writeList(t, "10.0.0.0/8\n10.1.2.0/24\n11.0.0.0/8\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// /8 + adjacent /8 coalesce into one range.
	if got := len(set.v4); got != 1 {
		t.Errorf("expected nested+adjacent to merge into 1 range, got %d", got)
	}
	for _, ip := range []string{"10.0.0.1", "10.1.2.3", "10.255.255.255", "11.0.0.1", "11.255.255.255"} {
		if !set.contains(net.ParseIP(ip)) {
			t.Errorf("%s should still be covered after merging", ip)
		}
	}
	if set.contains(net.ParseIP("12.0.0.1")) {
		t.Error("12.0.0.1 must not be covered")
	}
}

// The upper edge of the address space is where an off-by-one in the merge would
// wrap a uint32 and swallow everything.
func TestCIDRSetHandlesAddressSpaceEdges(t *testing.T) {
	set, err := loadCIDRSet(writeList(t, "0.0.0.0/32\n255.255.255.255/32\n"))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !set.contains(net.ParseIP("0.0.0.0")) {
		t.Error("0.0.0.0 should be present")
	}
	if !set.contains(net.ParseIP("255.255.255.255")) {
		t.Error("255.255.255.255 should be present")
	}
	if set.contains(net.ParseIP("128.0.0.1")) {
		t.Error("a middle address must not be swallowed by an edge wrap")
	}
	if len(set.v4) != 2 {
		t.Errorf("the two edge /32s must stay separate, got %d ranges", len(set.v4))
	}
}

// A third-party list picking up one malformed row must not disable detection.
func TestCIDRSetSkipsJunkButKeepsGoing(t *testing.T) {
	set, err := loadCIDRSet(writeList(t, "not-a-cidr\n999.1.1.1/8\n203.0.113.0/24\n10.0.0.0/33\n"))
	if err != nil {
		t.Fatalf("load should tolerate junk: %v", err)
	}
	if !set.contains(net.ParseIP("203.0.113.9")) {
		t.Error("the one valid network should still be loaded")
	}
}

// An entirely unusable file is an error, so the caller can log it rather than
// running with an empty set that answers "not a VPN" to everything.
func TestCIDRSetEmptyFileIsAnError(t *testing.T) {
	if _, err := loadCIDRSet(writeList(t, "# nothing but comments\n")); err == nil {
		t.Error("expected an error for a file with no usable networks")
	}
	if _, err := loadCIDRSet(filepath.Join(t.TempDir(), "absent.txt")); err == nil {
		t.Error("expected an error for a missing file")
	}
}

func TestNilCIDRSetIsSafe(t *testing.T) {
	var s *cidrSet
	if s.contains(net.ParseIP("8.8.8.8")) {
		t.Error("nil set must not match")
	}
	if s.loaded() || s.Len() != 0 {
		t.Error("nil set must report empty")
	}
}

// End-to-end through localDB: the lists must drive the verdict, and absence must
// only read as clean when the operator opted in.
func TestLocalDBCIDRClassification(t *testing.T) {
	vpn := writeList(t, "203.0.113.0/24\n")
	dc := writeList(t, "198.51.100.0/24\n")
	tor := writeList(t, "192.0.2.0/24\n")

	t.Setenv("IPINTEL_VPN_CIDR_FILE", vpn)
	t.Setenv("IPINTEL_DATACENTER_CIDR_FILE", dc)
	t.Setenv("IPINTEL_TOR_CIDR_FILE", tor)
	t.Setenv("IPINTEL_LOCAL_AUTHORITATIVE", "false")

	l := openLocalDB(zap.NewNop())
	defer l.close()

	if !l.available() {
		t.Fatal("CIDR lists alone should make the local DB available")
	}
	if l.authoritative() {
		t.Error("must NOT be authoritative until absence-is-clean is opted into")
	}

	cases := map[string]Status{
		"192.0.2.10":    StatusTor, // tor wins
		"203.0.113.10":  StatusVPN,
		"198.51.100.10": StatusHosting,
	}
	for ip, want := range cases {
		v, ok := l.lookup(net.ParseIP(ip))
		if !ok {
			t.Errorf("%s: expected a local opinion", ip)
			continue
		}
		if v.Status != want {
			t.Errorf("%s: got %s, want %s", ip, v.Status, want)
		}
		if v.Source != SourceLocalCIDR {
			t.Errorf("%s: source = %q, want %q", ip, v.Source, SourceLocalCIDR)
		}
	}

	// Unlisted address: no opinion, because absence proves nothing yet.
	if _, ok := l.lookup(net.ParseIP("8.8.4.4")); ok {
		t.Error("unlisted address must yield no opinion when not authoritative")
	}
}

func TestLocalDBAbsenceAsCleanIsOptIn(t *testing.T) {
	t.Setenv("IPINTEL_VPN_CIDR_FILE", writeList(t, "203.0.113.0/24\n"))
	t.Setenv("IPINTEL_LOCAL_AUTHORITATIVE", "true")

	l := openLocalDB(zap.NewNop())
	defer l.close()

	if !l.authoritative() {
		t.Fatal("opting in with a loaded list should make it authoritative")
	}
	v, ok := l.lookup(net.ParseIP("8.8.4.4"))
	if !ok {
		t.Fatal("expected a verdict once authoritative")
	}
	if v.Status != StatusClean {
		t.Errorf("unlisted address should be clean, got %s", v.Status)
	}
	// A listed address must still classify as VPN, not be swallowed by "clean".
	if v2, _ := l.lookup(net.ParseIP("203.0.113.5")); v2.Status != StatusVPN {
		t.Errorf("listed address should still be vpn, got %s", v2.Status)
	}
}
