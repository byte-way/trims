package auth

import "testing"

func TestScopeAllowsRequest(t *testing.T) {
	cases := []struct {
		name   string
		scopes []string
		method string
		path   string
		want   bool
	}{
		// admin = full access
		{"admin write links", []string{"admin"}, "POST", "/api/links", true},
		{"admin delete anything", []string{"admin"}, "DELETE", "/api/domains/123", true},

		// read-only links key
		{"readlinks GET links", []string{"read:links"}, "GET", "/api/links", true},
		{"readlinks POST links blocked", []string{"read:links"}, "POST", "/api/links", false},
		{"readlinks DELETE link blocked", []string{"read:links"}, "DELETE", "/api/links/abc", false},

		// write links implies read
		{"writelinks GET links", []string{"write:links"}, "GET", "/api/links", true},
		{"writelinks POST links", []string{"write:links"}, "POST", "/api/links", true},

		// analytics
		{"readanalytics GET analytics", []string{"read:analytics"}, "GET", "/api/analytics/abc", true},
		{"readlinks GET analytics blocked", []string{"read:links"}, "GET", "/api/analytics/abc", false},
		{"readanalytics cannot read links", []string{"read:analytics"}, "GET", "/api/links", false},

		// team
		{"readteam GET team", []string{"read:team"}, "GET", "/api/team", true},
		{"readteam write team blocked", []string{"read:team"}, "POST", "/api/team/invite", false},
		{"writeteam write team", []string{"write:team"}, "POST", "/api/team/invite", true},

		// unmapped resources are default-deny for both reads and writes:
		// a limited key must not read sensitive endpoints it wasn't granted.
		{"readlinks GET domains blocked", []string{"read:links"}, "GET", "/api/domains", false},
		{"readlinks POST domains blocked", []string{"read:links"}, "POST", "/api/domains", false},
		{"writelinks POST keys blocked", []string{"write:links"}, "POST", "/api/keys", false},
		{"readteam GET user export blocked", []string{"read:team"}, "GET", "/api/user/export", false},
		{"readlinks GET api keys blocked", []string{"read:links"}, "GET", "/api/keys", false},
		{"readlinks GET sessions blocked", []string{"read:links"}, "GET", "/api/security/sessions", false},
		{"readanalytics GET billing blocked", []string{"read:analytics"}, "GET", "/api/billing", false},
		{"admin GET user export ok", []string{"admin"}, "GET", "/api/user/export", true},

		// analytics-export maps to the analytics bucket (read-only)
		{"readanalytics GET analytics-export", []string{"read:analytics"}, "GET", "/api/analytics-export", true},
		{"readlinks GET analytics-export blocked", []string{"read:links"}, "GET", "/api/analytics-export", false},

		// public developer API is link-centric
		{"writelinks POST v1 links", []string{"write:links"}, "POST", "/api/v1/links", true},
		{"readlinks POST v1 links blocked", []string{"read:links"}, "POST", "/api/v1/links", false},

		// preflight always allowed
		{"options preflight", []string{"read:links"}, "OPTIONS", "/api/links", true},
	}
	for _, c := range cases {
		if got := ScopeAllowsRequest(c.scopes, c.method, c.path); got != c.want {
			t.Errorf("%s: ScopeAllowsRequest(%v, %s, %s) = %v, want %v", c.name, c.scopes, c.method, c.path, got, c.want)
		}
	}
}
