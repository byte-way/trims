package app

import (
	"context"
	"testing"
)

// A link created from the homepage while signed in must land in a workspace:
// listLinksHandler filters on `workspace_id=$1`, so a link with a NULL
// workspace would work and record clicks without ever appearing in the
// creator's dashboard. createLinkHandler resolves the caller's workspace when
// the request names none.

const (
	testUser  = "11111111-1111-1111-1111-111111111111"
	fromBody  = "aaaaaaaa-0000-0000-0000-000000000001"
	fromCtx   = "bbbbbbbb-0000-0000-0000-000000000002"
	fromQuery = "cccccccc-0000-0000-0000-000000000003"
	fromAlt   = "dddddddd-0000-0000-0000-000000000004"
	fromDB    = "eeeeeeee-0000-0000-0000-000000000005"
)

func neverCalled(t *testing.T) func() string {
	t.Helper()
	return func() string {
		t.Fatal("fallback consulted even though an explicit workspace was supplied")
		return ""
	}
}

// Explicitness order matters: the public v1 API injects an API token's workspace
// through the auth context, and a caller that names one in the body means it.
// Reaching for the default when either is present would retarget links.
func TestResolveWorkspaceID_ExplicitSourcesWinInOrder(t *testing.T) {
	cases := []struct {
		name                          string
		body, ctxWS, query, alt, want string
	}{
		{"body beats everything", fromBody, fromCtx, fromQuery, fromAlt, fromBody},
		{"context beats query", "", fromCtx, fromQuery, fromAlt, fromCtx},
		{"query beats its alias", "", "", fromQuery, fromAlt, fromQuery},
		{"alias is honoured last", "", "", "", fromAlt, fromAlt},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolveWorkspaceID(c.body, c.ctxWS, c.query, c.alt, testUser, neverCalled(t))
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// An authenticated caller who names nothing gets
// their default workspace instead of a NULL column.
func TestResolveWorkspaceID_FallsBackForAuthenticatedCaller(t *testing.T) {
	got := resolveWorkspaceID("", "", "", "", testUser, func() string { return fromDB })
	if got != fromDB {
		t.Fatalf("got %q, want %q", got, fromDB)
	}
}

// Anonymous callers must never be given one. They are not allowed to name a
// workspace either, so inventing one here would attribute a stranger's link to a
// real account.
func TestResolveWorkspaceID_NeverFallsBackForAnonymous(t *testing.T) {
	got := resolveWorkspaceID("", "", "", "", "", func() string {
		t.Fatal("fallback consulted for an anonymous caller")
		return fromDB
	})
	if got != "" {
		t.Fatalf("anonymous caller resolved to %q; must stay workspace-less", got)
	}
}

// Whitespace-only values are not a workspace. Left untrimmed they would be sent
// to Postgres as an invalid uuid and turn a shorten into a 500.
func TestResolveWorkspaceID_TreatsBlankValuesAsAbsent(t *testing.T) {
	got := resolveWorkspaceID("  ", "\t", " \n", "", testUser, func() string { return fromDB })
	if got != fromDB {
		t.Fatalf("got %q, want %q", got, fromDB)
	}
}

// A user with no workspace yet gets an unattached link rather than an error:
// creating it unattached is strictly better than refusing to create it.
func TestResolveWorkspaceID_NoWorkspaceYetIsNotAnError(t *testing.T) {
	if got := resolveWorkspaceID("", "", "", "", testUser, func() string { return "" }); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// Defensive: a nil resolver must not panic inside the request path.
func TestResolveWorkspaceID_NilFallbackIsSafe(t *testing.T) {
	if got := resolveWorkspaceID("", "", "", "", testUser, nil); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// The database-backed resolver itself must fail open: no user, or no pool, means
// no workspace rather than a panic or a 500. The query is exercised against real
// data by scripts/_dryrun.sh before deployment, since there is no test database.
func TestDefaultWorkspaceForUser_FailsOpen(t *testing.T) {
	if got := defaultWorkspaceForUser(context.Background(), ""); got != "" {
		t.Fatalf("anonymous caller resolved to %q", got)
	}
	if got := defaultWorkspaceForUser(context.Background(), testUser); got != "" {
		t.Fatalf("resolved %q with no database", got)
	}
}
