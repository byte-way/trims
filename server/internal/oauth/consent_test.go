package oauth

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

var testScopes = map[string]bool{"links.read": true, "links.write": true, "analytics.read": true}

func TestNormalizeScopes(t *testing.T) {
	ok := []struct{ in, want string }{
		{"links.read", "links.read"},
		{"links.read analytics.read", "links.read analytics.read"},
		{"links.read,analytics.read", "links.read analytics.read"},
		{"  links.read   links.read links.write ", "links.read links.write"},
	}
	for _, c := range ok {
		got, err := normalizeScopes(c.in, testScopes)
		if err != nil || got != c.want {
			t.Errorf("normalizeScopes(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
	// "*" must not be stored as given and mint an all-access token.
	for _, in := range []string{"", "   ", "*", "links.read *", "admin", "links.read links.delete", "LINKS.READ"} {
		if got, err := normalizeScopes(in, testScopes); err == nil {
			t.Errorf("normalizeScopes(%q) = %q, want an error", in, got)
		}
	}
}

func TestConsentToken(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	now := time.Unix(1_800_000_000, 0)
	a := authzRequest{
		ClientID: "client-1", RedirectURI: "https://app.example/cb", Scope: "links.read",
		State: "xyz", WorkspaceID: "ws-1",
	}
	tok := consentToken(key, "user-1", a, now.Add(consentTTL))

	if !verifyConsentToken(key, tok, "user-1", a, now) {
		t.Fatal("a fresh token for the same user and request must verify")
	}
	if verifyConsentToken(key, tok, "user-2", a, now) {
		t.Error("a token issued to one user must not work for another")
	}
	if verifyConsentToken(key, tok, "user-1", a, now.Add(consentTTL+time.Second)) {
		t.Error("an expired token must not verify")
	}
	if verifyConsentToken([]byte("another key, also 32 bytes long!"), tok, "user-1", a, now) {
		t.Error("a token signed with another key must not verify")
	}
	// Each parameter the page showed is covered: swapping any of them fails.
	for name, mut := range map[string]func(*authzRequest){
		"client":    func(x *authzRequest) { x.ClientID = "client-2" },
		"redirect":  func(x *authzRequest) { x.RedirectURI = "https://evil.example/cb" },
		"scope":     func(x *authzRequest) { x.Scope = "links.read links.write" },
		"state":     func(x *authzRequest) { x.State = "other" },
		"challenge": func(x *authzRequest) { x.CodeChallenge = strings.Repeat("a", 43) },
		"method":    func(x *authzRequest) { x.CodeChallengeMethod = "S256" },
		"workspace": func(x *authzRequest) { x.WorkspaceID = "ws-2" },
	} {
		b := a
		mut(&b)
		if verifyConsentToken(key, tok, "user-1", b, now) {
			t.Errorf("changing %s must invalidate the token", name)
		}
	}
	// Fields are length-prefixed, so moving a character between neighbours fails.
	b := a
	b.ClientID, b.RedirectURI = "client-1h", "ttps://app.example/cb"
	if verifyConsentToken(key, tok, "user-1", b, now) {
		t.Error("field boundaries must be part of the signature")
	}
	for _, bad := range []string{"", ".", "123", "123.", ".abc", "notanumber.abc", "1800000600.!!!"} {
		if verifyConsentToken(key, bad, "user-1", a, now) {
			t.Errorf("malformed token %q verified", bad)
		}
	}
	if verifyConsentToken(key, tok, "", a, now) {
		t.Error("an empty user id must never verify")
	}
}

func TestRedirectWithEncodesState(t *testing.T) {
	got, err := redirectWith("https://app.example/cb", url.Values{"code": {"abc"}, "state": {"x&code=evil#frag"}})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code") != "abc" || len(q["code"]) != 1 {
		t.Errorf("code = %v, want exactly [abc] (state must not inject a second code)", q["code"])
	}
	if q.Get("state") != "x&code=evil#frag" {
		t.Errorf("state = %q, want it back unchanged", q.Get("state"))
	}
	if u.Fragment != "" {
		t.Errorf("fragment %q: a # in state must not end the query", u.Fragment)
	}

	got, err = redirectWith("https://app.example/cb?tenant=a%20b", url.Values{"code": {"c"}})
	if err != nil {
		t.Fatal(err)
	}
	if got != "https://app.example/cb?tenant=a%20b&code=c" {
		t.Errorf("got %q: the registered URI's own query must be kept as is", got)
	}
}

func TestPKCE(t *testing.T) {
	// RFC 7636 Appendix B.
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	challenge := "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"
	if !validPKCEValue(verifier) || !validPKCEValue(challenge) {
		t.Fatal("RFC 7636 example values must be well formed")
	}
	if !pkceS256Matches(verifier, challenge) {
		t.Fatal("RFC 7636 example must match")
	}
	if pkceS256Matches(verifier+"x", challenge) || pkceS256Matches(challenge, challenge) {
		t.Error("a wrong verifier, or the challenge itself (plain), must not match")
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 42), strings.Repeat("a", 129), strings.Repeat("a", 42) + "/"} {
		if validPKCEValue(bad) {
			t.Errorf("validPKCEValue(%q) = true", bad)
		}
	}
}

func TestDescribeScopes(t *testing.T) {
	got := describeScopes("links.read unknown.scope")
	if len(got) != 2 || !strings.Contains(got[0], "links.read") || got[1] != "unknown.scope" {
		t.Errorf("describeScopes = %q", got)
	}
}
