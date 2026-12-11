package app

import (
	"reflect"
	"testing"
)

// POST /api/keys stored any scope string. Names auth.ScopeAllowsRequest does not
// know made keys that could do nothing, so they are refused now.
func TestNormalizeAPIKeyScopes(t *testing.T) {
	got, err := normalizeAPIKeyScopes([]string{" read:links", "WRITE:LINKS", "read:links", "admin"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"read:links", "write:links", "admin"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	// Every scope the Settings -> API page offers must still be accepted.
	ui := []string{"read:links", "write:links", "read:analytics", "read:team", "write:team", "admin"}
	if _, err := normalizeAPIKeyScopes(ui); err != nil {
		t.Errorf("dashboard scopes refused: %v", err)
	}
	for _, bad := range [][]string{{}, {""}, {"links.read"}, {"read:links", "billing"}, {"root"}} {
		if got, err := normalizeAPIKeyScopes(bad); err == nil {
			t.Errorf("normalizeAPIKeyScopes(%q) = %v, want an error", bad, got)
		}
	}
}
