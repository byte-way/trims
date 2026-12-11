package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// The magic-link sign-in flow. These tests pin the parts that are unit-testable
// without a database, plus the URL shape the email is built from.

func TestMagicLinkToken_AcceptsPathAndQueryShapes(t *testing.T) {
	const token = "abc123DEF456"

	cases := []struct {
		name string
		url  string
		want string
	}{
		{
			// The shape the backend originally expected.
			name: "token in path",
			url:  "/auth/magic-link/" + token,
			want: token,
		},
		{
			// The shape the frontend sends, which must not resolve to "verify".
			name: "token in query on verify path",
			url:  "/auth/magic-link/verify?token=" + token,
			want: token,
		},
		{
			name: "token in query with no path segment",
			url:  "/auth/magic-link/?token=" + token,
			want: token,
		},
		{
			// Must report "missing token" rather than looking up the hash of the
			// endpoint name and blaming the user for an expired link.
			name: "verify path with no token",
			url:  "/auth/magic-link/verify",
			want: "",
		},
		{
			name: "no token at all",
			url:  "/auth/magic-link/",
			want: "",
		},
		{
			name: "nested path is not a token",
			url:  "/auth/magic-link/foo/bar",
			want: "",
		},
		{
			name: "surrounding whitespace is trimmed",
			url:  "/auth/magic-link/?token=%20" + token + "%20",
			want: token,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			if got := magicLinkToken(req); got != tc.want {
				t.Fatalf("magicLinkToken(%q) = %q, want %q", tc.url, got, tc.want)
			}
		})
	}
}

func TestMagicLinkFailure_RedirectsBrowsersAndJSONsClients(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://trims.app")

	t.Run("browser navigation gets a redirect to login", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/auth/magic-link/nope", nil)
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
		rec := httptest.NewRecorder()

		magicLinkFailure(rec, req, "That sign-in link has expired.", http.StatusBadRequest)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusSeeOther)
		}
		loc := rec.Header().Get("Location")
		if !strings.HasPrefix(loc, "https://trims.app/login?error=") {
			t.Fatalf("Location = %q, want a redirect to the login page", loc)
		}
		// The reason must survive, so the login page can explain what happened
		// instead of presenting an empty form.
		if !strings.Contains(loc, "expired") {
			t.Fatalf("Location = %q, want the failure reason preserved", loc)
		}
	})

	t.Run("programmatic client still gets JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/auth/magic-link/nope", nil)
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()

		magicLinkFailure(rec, req, "That sign-in link has expired.", http.StatusBadRequest)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if loc := rec.Header().Get("Location"); loc != "" {
			t.Fatalf("Location = %q, want no redirect for a fetch client", loc)
		}
		if body := rec.Body.String(); !strings.Contains(body, "expired") {
			t.Fatalf("body = %q, want the error message", body)
		}
	})
}

// The emailed URL must be /magic-link: the Next page lives in the "(auth)" route
// group, and parenthesised directories organise files without contributing a URL
// segment, so /auth/magic-link is not a route.
//
// This asserts the shape rather than the handler, because the URL is built inside
// a background goroutine that needs a database.
func TestMagicLinkURLShape(t *testing.T) {
	if err := os.Setenv("FRONTEND_URL", "https://trims.app"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Unsetenv("FRONTEND_URL") })

	got := buildMagicLinkURL("https://trims.app", "tok en/+&")

	if strings.Contains(got, "/auth/magic-link") {
		t.Fatalf("URL %q uses the /auth prefix, which is not a frontend route", got)
	}
	if !strings.HasPrefix(got, "https://trims.app/magic-link?token=") {
		t.Fatalf("URL = %q, want the /magic-link page with a token query", got)
	}
	// The token is random base64/hex and can contain characters that must not be
	// pasted raw into a query string.
	if strings.Contains(got, "tok en") || strings.Contains(got, "+&") {
		t.Fatalf("URL = %q, want the token percent-encoded", got)
	}
}
