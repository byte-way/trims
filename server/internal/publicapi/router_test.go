package publicapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOpenAPISpecIsValidAndComplete(t *testing.T) {
	rec := httptest.NewRecorder()
	HandleOpenAPISpec(rec, httptest.NewRequest(http.MethodGet, "/openapi.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	var spec map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &spec); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if spec["openapi"] != "3.0.3" || spec["info"] == nil {
		t.Fatalf("missing OpenAPI metadata: %#v", spec)
	}
	paths, ok := spec["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		t.Fatal("paths missing")
	}
	for path, raw := range paths {
		item := raw.(map[string]any)
		for method, operation := range item {
			op := operation.(map[string]any)
			if op["responses"] == nil {
				t.Errorf("%s %s has no responses", method, path)
			}
		}
	}
	errorSchema := spec["components"].(map[string]any)["schemas"].(map[string]any)["Error"]
	if errorSchema == nil {
		t.Fatal("Error schema missing")
	}
}
func TestOpenAPISpecHeadAndMethodErrors(t *testing.T) {
	head := httptest.NewRecorder()
	HandleOpenAPISpec(head, httptest.NewRequest(http.MethodHead, "/openapi.json", nil))
	if head.Code != http.StatusOK || head.Body.Len() != 0 {
		t.Fatalf("HEAD status/body = %d/%d", head.Code, head.Body.Len())
	}

	bad := httptest.NewRecorder()
	HandleOpenAPISpec(bad, httptest.NewRequest(http.MethodPost, "/openapi.json", nil))
	if bad.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", bad.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(bad.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid error JSON: %v", err)
	}
	if body["code"] != "method_not_allowed" || body["resolution"] == "" {
		t.Fatalf("incomplete error: %#v", body)
	}
}

func TestPublicAPIErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	errorJSON(rec, "Missing API key", http.StatusUnauthorized)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"code", "message", "resolution", "status"} {
		if body[field] == nil || body[field] == "" {
			t.Errorf("missing %s: %#v", field, body)
		}
	}
}
