package publicapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/cache"
)

func withPlanLimits(t *testing.T, l apiquota.Limits) {
	t.Helper()
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits { return l })
}

// Every response carries the rate-limit picture, not just the ones that get
// refused: a client should be able to back off before it is cut off.
func TestMeterRequest_SetsHeadersOnAllowedRequest(t *testing.T) {
	withPlanLimits(t, apiquota.Limits{RequestsPerMonth: 50000, RatePerMinute: 30})

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	info := &apitokens.TokenInfo{ID: "tok-1", WorkspaceID: "ws-1", UserID: "u-1", Scopes: "*"}

	if ok := meterRequest(rec, r, info); !ok {
		t.Fatalf("request should be allowed, got %d", rec.Code)
	}

	h := rec.Header()
	if got := h.Get("X-RateLimit-Limit"); got != "30" {
		t.Errorf("X-RateLimit-Limit = %q, want 30", got)
	}
	if got := h.Get("X-RateLimit-Quota-Limit"); got != "50000" {
		t.Errorf("X-RateLimit-Quota-Limit = %q, want 50000", got)
	}
	for _, k := range []string{"X-RateLimit-Remaining", "X-RateLimit-Reset", "X-RateLimit-Quota-Remaining", "X-RateLimit-Quota-Reset"} {
		if h.Get(k) == "" {
			t.Errorf("%s missing", k)
		}
	}
	// The quota reset must be a future instant at a month boundary.
	ts, err := strconv.ParseInt(h.Get("X-RateLimit-Quota-Reset"), 10, 64)
	if err != nil {
		t.Fatalf("quota reset not an integer: %v", err)
	}
	reset := time.Unix(ts, 0).UTC()
	if !reset.After(time.Now().UTC()) {
		t.Errorf("quota reset %s is not in the future", reset)
	}
	if reset.Day() != 1 || reset.Hour() != 0 {
		t.Errorf("quota reset %s is not a UTC month boundary", reset)
	}
}

// A plan with no API allowance is refused as a quota problem, with a distinct
// machine-readable code, not a generic 429 that a client would blindly retry.
func TestMeterRequest_ZeroAllowanceReturnsQuotaExceeded(t *testing.T) {
	withPlanLimits(t, apiquota.Limits{RequestsPerMonth: 0, RatePerMinute: 0})

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	info := &apitokens.TokenInfo{ID: "tok-2", WorkspaceID: "ws-2", UserID: "u-2"}

	if ok := meterRequest(rec, r, info); ok {
		t.Fatal("request should have been refused")
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	if body["code"] != "quota_exceeded" {
		t.Errorf("code = %v, want quota_exceeded", body["code"])
	}
	if body["resetsAt"] == nil {
		t.Error("resetsAt missing: a caller cannot tell when the quota frees up")
	}
	// Retry-After on a monthly quota should be the time to reset, not a few seconds.
	ra, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || ra <= 60 {
		t.Errorf("Retry-After = %q, want seconds-until-month-reset", rec.Header().Get("Retry-After"))
	}
}

// Metering must not block traffic before the plan lookup has been registered
// (a brief window at startup).
func TestMeterRequest_NoProviderAllows(t *testing.T) {
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	planLimits = nil

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	if ok := meterRequest(rec, r, &apitokens.TokenInfo{ID: "t", WorkspaceID: "w", UserID: "u"}); !ok {
		t.Fatal("should allow when no plan provider is registered")
	}
}

// An unauthenticated or unauthorised caller must never consume quota: metering
// runs after the scope check, so a 401/403 costs the customer nothing.
func TestRequireAPIKey_RejectsBeforeMetering(t *testing.T) {
	metered := false
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits {
		metered = true
		return apiquota.Limits{RequestsPerMonth: 10, RatePerMinute: 10}
	})

	h := RequireAPIKey("links.read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("handler must not run for an unauthenticated request")
	}))

	for _, hdr := range []string{"", "Bearer ", "Basic abc", "Bearer not-a-trims-key"} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
		if hdr != "" {
			r.Header.Set("Authorization", hdr)
		}
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("header %q: status %d, want 401", hdr, rec.Code)
		}
	}
	if metered {
		t.Error("quota was consumed by a request that never authenticated")
	}
}

// The endpoint ceiling must be applied before metering. Otherwise a client
// hammering an expensive route would drain its paid monthly allowance on its own
// 429s. admit() keeps the ordering in one function, so it can be asserted
// directly without a database to get past authentication.
func TestAdmit_EndpointCeilingRefusesBeforeMetering(t *testing.T) {
	mr := miniredis.RunT(t)
	prevClient := cache.Client
	cache.Client = redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() {
		_ = cache.Client.Close()
		cache.Client = prevClient
	})

	metered := 0
	prev := planLimits
	t.Cleanup(func() { planLimits = prev })
	SetPlanLimits(func(ctx context.Context, workspaceID string) apiquota.Limits {
		metered++
		return apiquota.Limits{RequestsPerMonth: 50000, RatePerMinute: 1000}
	})

	info := &apitokens.TokenInfo{ID: "tok-ep", WorkspaceID: "ws-ep", UserID: "u-ep", Scopes: "*"}
	const perMinute = 3

	// The first three calls pass the ceiling and are metered.
	for i := 1; i <= perMinute; i++ {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/analytics", nil)
		if !admit(rec, r, info, "analytics", perMinute) {
			t.Fatalf("call %d refused (status %d), want allowed", i, rec.Code)
		}
	}
	if metered != perMinute {
		t.Fatalf("metered %d times, want %d", metered, perMinute)
	}

	// The fourth trips the ceiling. Metering must not be consulted at all.
	meteredBefore := metered
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/analytics", nil)
	if admit(rec, r, info, "analytics", perMinute) {
		t.Fatal("call over the endpoint ceiling was admitted")
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	if metered != meteredBefore {
		t.Fatalf("metering ran %d extra time(s) for an endpoint-refused request; "+
			"the ceiling must be checked before quota is consumed", metered-meteredBefore)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	if body["code"] != "endpoint_rate_limit_exceeded" {
		t.Errorf("code = %v, want endpoint_rate_limit_exceeded", body["code"])
	}
	if body["endpoint"] != "analytics" {
		t.Errorf("endpoint = %v, want analytics", body["endpoint"])
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("Retry-After missing")
	}

	// Verify against Redis that the month counter really stopped at 3.
	if got, err := mr.Get("trims:apiquota:month:ws-ep:" + time.Now().UTC().Format("2006-01")); err != nil {
		t.Fatalf("month key missing: %v", err)
	} else if got != strconv.Itoa(perMinute) {
		t.Fatalf("month counter = %s, want %d — an endpoint-refused request was billed", got, perMinute)
	}
}

// With no endpoint name the ceiling is skipped entirely and only metering runs,
// so ordinary routes are unaffected.
func TestAdmit_NoEndpointJustMeters(t *testing.T) {
	withPlanLimits(t, apiquota.Limits{RequestsPerMonth: 50000, RatePerMinute: 30})

	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/links", nil)
	info := &apitokens.TokenInfo{ID: "tok-plain", WorkspaceID: "ws-plain", UserID: "u-plain"}

	if !admit(rec, r, info, "", 0) {
		t.Fatalf("request refused (status %d), want allowed", rec.Code)
	}
	if rec.Header().Get("X-RateLimit-Limit") != "30" {
		t.Errorf("metering did not run: X-RateLimit-Limit = %q", rec.Header().Get("X-RateLimit-Limit"))
	}
}
