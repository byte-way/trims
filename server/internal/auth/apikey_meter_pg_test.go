package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/auth/authtest"
)

// API keys on the dashboard /api/* routes draw on the same monthly
// allowance as /api/v1, so those routes are not a way around the paid quota.
func TestAPIKeyDashboardRequestsAreMetered(t *testing.T) {
	authtest.PG(t)
	withSecret(t)
	withMiniredis(t)
	prev := APIKeyLimits
	APIKeyLimits = func(context.Context, string) apiquota.Limits {
		return apiquota.Limits{RequestsPerMonth: 2, RatePerMinute: 100}
	}
	t.Cleanup(func() { APIKeyLimits = prev })

	owner := authtest.User(t, "metered@example.test", true)
	ws := authtest.Workspace(t, owner, "metered")
	insertAPIKey(t, owner, ws, "trims_metered_key")

	for i := 1; i <= 2; i++ {
		if code := serveAuth(apiKeyRequest("trims_metered_key")); code != http.StatusOK {
			t.Fatalf("request %d inside the allowance: %d, want 200", i, code)
		}
	}
	rec := httptest.NewRecorder()
	RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).
		ServeHTTP(rec, apiKeyRequest("trims_metered_key"))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("request past the monthly allowance: %d, want 429", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["code"] != "quota_exceeded" {
		t.Fatalf("want code quota_exceeded, got %s", rec.Body.String())
	}
	if rec.Header().Get("X-RateLimit-Quota-Limit") != "2" {
		t.Fatalf("quota headers missing: %v", rec.Header())
	}

	// A signed-in session on the same workspace is not metered.
	sess := httptest.NewRecorder()
	if err := issueSession(context.Background(), sess, httptest.NewRequest(http.MethodPost, "/api/auth/login", nil), owner, GoogleUser{}); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/links", nil)
	for _, c := range sess.Result().Cookies() {
		if c.Name == "auth_token" && c.Value != "" {
			r.AddCookie(c)
		}
	}
	if code := serveAuth(r); code != http.StatusOK {
		t.Fatalf("session request after the key's quota ran out: %d, want 200", code)
	}
}
