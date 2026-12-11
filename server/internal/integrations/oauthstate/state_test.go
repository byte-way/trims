package oauthstate

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIssueParseRoundTrip(t *testing.T) {
	st, err := Issue("test-secret", "ws-1", "user-1")
	if err != nil {
		t.Fatal(err)
	}
	ws, uid, err := Parse("test-secret", st)
	if err != nil || ws != "ws-1" || uid != "user-1" {
		t.Fatalf("Parse = %q %q %v", ws, uid, err)
	}
	if _, _, err := Parse("other-secret", st); err == nil {
		t.Fatal("a state signed with another secret must not parse")
	}
}

// SameUser is what ties an OAuth callback to the browser that started it.
func TestSameUserRequiresTheStateUsersSession(t *testing.T) {
	orig := peekUserID
	defer func() { peekUserID = orig }()

	r := httptest.NewRequest(http.MethodGet, "/api/integrations/slack/callback", nil)
	for _, tc := range []struct {
		name      string
		signedIn  string
		stateUser string
		want      bool
	}{
		{"same user", "user-1", "user-1", true},
		{"victim's browser (signed in as someone else)", "victim", "attacker", false},
		{"victim's browser (not signed in)", "", "attacker", false},
		{"empty state user", "user-1", "", false},
	} {
		peekUserID = func(*http.Request) string { return tc.signedIn }
		if got := SameUser(r, tc.stateUser); got != tc.want {
			t.Errorf("%s: SameUser = %v, want %v", tc.name, got, tc.want)
		}
	}
	if SameUser(nil, "user-1") {
		t.Error("nil request must not match")
	}
}

func TestSameUserWithoutCookieIsFalse(t *testing.T) {
	// The real auth.PeekUserID: no auth_token cookie, no user.
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/hubspot/callback", nil)
	if SameUser(r, "user-1") {
		t.Fatal("a request without a session must not complete an install")
	}
}
