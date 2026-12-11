package auth

import (
	"context"
	"net/http"
	"testing"
)

// The operator console demands an interactive session. An API key must never
// satisfy it, because ScopeAllowsRequest short-circuits to "allow" for any key
// holding the "admin" scope on any path, so without this distinction an
// operator's API key was a complete read credential for the console.
func TestIsSessionAuth(t *testing.T) {
	cases := []struct {
		name string
		ctx  context.Context
		want bool
	}{
		{
			name: "session",
			ctx:  context.WithValue(context.Background(), AuthMethodKey, AuthMethodSession),
			want: true,
		},
		{
			name: "api key",
			ctx:  context.WithValue(context.Background(), AuthMethodKey, AuthMethodAPIKey),
			want: false,
		},
		{
			// A handler reached without the middleware, or through a path that
			// forgot to tag the method, must fail closed.
			name: "unset",
			ctx:  context.Background(),
			want: false,
		},
		{
			name: "wrong type",
			ctx:  context.WithValue(context.Background(), AuthMethodKey, 42),
			want: false,
		},
		{
			name: "unknown string",
			ctx:  context.WithValue(context.Background(), AuthMethodKey, "cookie"),
			want: false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsSessionAuth(c.ctx); got != c.want {
				t.Fatalf("IsSessionAuth = %v, want %v", got, c.want)
			}
		})
	}
}

// Documents the property that makes the check above necessary: an "admin"-scoped
// key is allowed on every path, including the console's. The scope system is not
// the place to fix this: a full-access key should reach the whole public API,
// so the console refuses the credential type instead.
func TestAdminScopedKeyReachesAdminPaths(t *testing.T) {
	adminPaths := []string{
		"/api/admin/overview",
		"/api/admin/users",
		"/api/admin/revenue",
		"/api/admin/audit",
		"/api/admin/operators",
	}
	for _, p := range adminPaths {
		if !ScopeAllowsRequest([]string{"admin"}, http.MethodGet, p) {
			t.Errorf("expected admin scope to pass ScopeAllowsRequest for %s "+
				"(if this changed, the console's session-only check is now belt-and-braces rather than the only control)", p)
		}
	}

	// A narrowly-scoped key is refused by the scope system on its own, since
	// /api/admin/* falls outside the scope vocabulary and default-denies.
	for _, scopes := range [][]string{
		{"read:links"},
		{"write:links"},
		{"read:analytics"},
		{"read:team"},
		{},
	} {
		for _, p := range adminPaths {
			if ScopeAllowsRequest(scopes, http.MethodGet, p) {
				t.Errorf("scopes %v must not reach %s", scopes, p)
			}
		}
	}
}

// apiResourceForPath must not bucket an admin path into a product resource. If it
// ever did, a "read:links" key would reach parts of the console.
func TestAdminPathsHaveNoScopeBucket(t *testing.T) {
	for _, p := range []string{
		"/api/admin/links", // contains "links" but is not the links resource
		"/api/admin/links/takedown",
		"/api/admin/user/sessions",
		"/api/admin/growth",
	} {
		if got := apiResourceForPath(p); got != "" {
			t.Errorf("apiResourceForPath(%q) = %q, want \"\" (default-deny)", p, got)
		}
	}
}
