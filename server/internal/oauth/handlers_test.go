package oauth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
)

func withCaller(r *http.Request, userID, method string) *http.Request {
	ctx := context.WithValue(r.Context(), auth.UserIDKey, userID)
	ctx = context.WithValue(ctx, auth.AuthMethodKey, method)
	return r.WithContext(ctx)
}

const authorizeQuery = "/oauth/authorize?response_type=code&client_id=c1&redirect_uri=https%3A%2F%2Fapp.example%2Fcb&scope=links.read&state=s"

// An API key must not approve an OAuth grant: that would mint a second,
// separate credential for its workspace. Neither may an operator signed in as
// the user. Both are refused before any lookup, on GET and on POST.
func TestAuthorizeNeedsOwnBrowserSession(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		r := withCaller(httptest.NewRequest(method, authorizeQuery, nil), "user-1", auth.AuthMethodAPIKey)
		rec := httptest.NewRecorder()
		HandleAuthorize(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s with an API key: status %d, want 403", method, rec.Code)
		}
		if strings.Contains(rec.Header().Get("Location"), "code=") {
			t.Errorf("%s with an API key issued a code", method)
		}

		r = withCaller(httptest.NewRequest(method, authorizeQuery, nil), "user-1", auth.AuthMethodSession)
		r = r.WithContext(context.WithValue(r.Context(), auth.ImpersonatorKey, "operator-1"))
		rec = httptest.NewRecorder()
		HandleAuthorize(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s while impersonating: status %d, want 403", method, rec.Code)
		}
	}
}

func TestAuthorizeRejectsBadRequestsBeforeLookup(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleAuthorize(rec, withCaller(httptest.NewRequest(http.MethodPut, authorizeQuery, nil), "user-1", auth.AuthMethodSession))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("PUT: status %d, want 405", rec.Code)
	}

	rec = httptest.NewRecorder()
	HandleAuthorize(rec, withCaller(httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=c1", nil), "user-1", auth.AuthMethodSession))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("missing redirect_uri/response_type: status %d, want 400", rec.Code)
	}

	// POST reads the form body only: parameters in the URL alone are not enough.
	rec = httptest.NewRecorder()
	HandleAuthorize(rec, withCaller(httptest.NewRequest(http.MethodPost, authorizeQuery, nil), "user-1", auth.AuthMethodSession))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST with query-only parameters: status %d, want 400", rec.Code)
	}
}

// The login page reads ?next= and lives on the web app, not the API host.
func TestRedirectToLoginSendsNext(t *testing.T) {
	t.Setenv("FRONTEND_URL", "https://app.example/")
	reached := false
	h := RedirectToLogin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusTeapot)
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, authorizeQuery, nil))
	if rec.Code != http.StatusFound || reached {
		t.Fatalf("signed-out GET: status %d, reached handler %v; want a 302 to login", rec.Code, reached)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if got := loc.Scheme + "://" + loc.Host + loc.Path; got != "https://app.example/login" {
		t.Errorf("login page = %q, want https://app.example/login", got)
	}
	if got := loc.Query().Get("next"); got != authorizeQuery {
		t.Errorf("next = %q, want %q", got, authorizeQuery)
	}
	if loc.Query().Has("return_to") {
		t.Error("return_to is ignored by the login page")
	}

	// POSTs and requests carrying credentials go to the wrapped handler, which
	// answers them itself.
	post := httptest.NewRequest(http.MethodPost, "/oauth/authorize", nil)
	bearer := httptest.NewRequest(http.MethodGet, authorizeQuery, nil)
	bearer.Header.Set("Authorization", "Bearer x")
	for _, r := range []*http.Request{post, bearer} {
		reached = false
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if !reached {
			t.Errorf("%s %v: did not reach the wrapped handler", r.Method, r.Header)
		}
	}
}
