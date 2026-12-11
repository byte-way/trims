package links

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

// The cool-down statement must use every parameter it is given: Postgres cannot
// type an unreferenced placeholder, and a missing owner predicate would block the
// previous owner from reusing their own alias.
func TestPlatformAliasCooldownSQLUsesAllParams(t *testing.T) {
	for _, p := range []string{"$1", "$2", "$3", "$4"} {
		if !strings.Contains(platformAliasCooldownSQL, p) {
			t.Errorf("cool-down SQL does not reference %s", p)
		}
	}
	if regexp.MustCompile(`\$[5-9]`).MatchString(platformAliasCooldownSQL) {
		t.Error("cool-down SQL references a parameter it is never given")
	}
	for _, must := range []string{"domain_id IS NULL", "deleted_at IS NOT NULL", "NOT ("} {
		if !strings.Contains(platformAliasCooldownSQL, must) {
			t.Errorf("cool-down SQL lost %q", must)
		}
	}
}

// Without a database nothing is reserved, and an empty list never queries.
func TestPlatformAliasesInCooldownWithoutDB(t *testing.T) {
	got, err := PlatformAliasesInCooldown(context.Background(), []string{"summer-sale"}, "", "")
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if reserved, err := PlatformAliasInCooldown(context.Background(), "", "", ""); err != nil || reserved {
		t.Fatalf("got %v, %v", reserved, err)
	}
}

// The default destination check (used until main installs the full one) refuses
// non-http(s) and private destinations without needing DNS.
func TestDefaultCheckDestination(t *testing.T) {
	for _, bad := range []string{"javascript:alert(1)", "http://127.0.0.1/", "http://10.1.2.3/", "file:///etc/passwd"} {
		if _, err := CheckDestination(context.Background(), bad); err == nil {
			t.Errorf("CheckDestination(%q) should fail", bad)
		}
	}
	got, err := CheckDestination(context.Background(), " http://93.184.216.34/ ")
	if err != nil || got != "http://93.184.216.34/" {
		t.Fatalf("got %q, %v", got, err)
	}
}
