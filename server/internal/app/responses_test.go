package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func assertAgentError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d", rec.Code, wantStatus)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if body["code"] != wantCode {
		t.Errorf("code = %v, want %s", body["code"], wantCode)
	}
	if body["message"] == "" || body["resolution"] == "" {
		t.Errorf("missing recovery fields: %#v", body)
	}
	if body["status"] != float64(wantStatus) {
		t.Errorf("status field = %v", body["status"])
	}
}

func TestErrorResponseIsAgentReadable(t *testing.T) {
	rec := httptest.NewRecorder()
	errorResponse(rec, "Unauthorized", http.StatusUnauthorized)
	assertAgentError(t, rec, http.StatusUnauthorized, "unauthorized")
}

func TestUnknownAPIEndpointIsStructuredJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	apiNotFoundHandler(rec, httptest.NewRequest(http.MethodGet, "/api/does-not-exist", nil))
	assertAgentError(t, rec, http.StatusNotFound, "not_found")
}
