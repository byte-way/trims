package publicapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/apitokens"
)

const keyWS = "11111111-1111-1111-1111-111111111111"
const otherWS = "22222222-2222-2222-2222-222222222222"

// A key is bound to one workspace. The shared handlers must not honour a body
// naming another workspace the key's creator belongs to (createLinkHandler
// reads the body's workspaceId first).
func TestPinWorkspaceRefusesBodyNamingAnotherWorkspace(t *testing.T) {
	refused := []string{
		`{"url":"https://a.example","workspaceId":"` + otherWS + `"}`,
		`{"workspace_id":"` + otherWS + `"}`,
		`{"workspace":"` + otherWS + `"}`,
		// encoding/json matches struct fields ignoring case, so must the check.
		`{"WorkspaceID":"` + otherWS + `"}`,
		`{"WORKSPACE_ID":"` + otherWS + `"}`,
		// The last duplicate wins in encoding/json.
		`{"workspaceId":"` + keyWS + `","workspaceId":"` + otherWS + `"}`,
		// A json.Decoder stops after the first value, as the handlers' does.
		`{"workspaceId":"` + otherWS + `"} trailing`,
		// Escaped key names decode to the same field.
		`{"workspace\u0049d":"` + otherWS + `"}`, // raw string: the JSON sees \u0049
	}
	for _, body := range refused {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(body))
		rec := httptest.NewRecorder()
		if pinWorkspace(rec, r, keyWS) {
			t.Errorf("body %s was allowed", body)
			continue
		}
		if rec.Code != http.StatusForbidden {
			t.Errorf("body %s: status %d, want 403", body, rec.Code)
		}
	}

	allowed := []string{
		``,
		`{"url":"https://a.example"}`,
		`{"workspaceId":"` + keyWS + `"}`,
		`{"workspaceId":"` + strings.ToUpper(keyWS) + `"}`,
		`{"workspaceId":""}`,
		`{"workspaceId":null}`,
		`[{"workspaceId":"` + otherWS + `"}]`, // not an object: no handler reads it
		`not json`,
	}
	for _, body := range allowed {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(body))
		rec := httptest.NewRecorder()
		if !pinWorkspace(rec, r, keyWS) {
			t.Errorf("body %q was refused with %d", body, rec.Code)
			continue
		}
		// The handler must still receive the body unchanged.
		got, _ := io.ReadAll(r.Body)
		if string(got) != body {
			t.Errorf("body after pinning = %q, want %q", got, body)
		}
	}
}

func TestPinWorkspaceOverwritesQuery(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet,
		"/api/v1/links?workspace="+otherWS+"&workspace_id="+otherWS+"&page=2", nil)
	if !pinWorkspace(httptest.NewRecorder(), r, keyWS) {
		t.Fatal("GET refused")
	}
	q := r.URL.Query()
	for _, k := range workspaceParams {
		if got := q[k]; len(got) != 1 || got[0] != keyWS {
			t.Errorf("%s = %v, want [%s]", k, got, keyWS)
		}
	}
	if q.Get("page") != "2" {
		t.Error("other query parameters must be kept")
	}
}

func TestPinWorkspaceBodyTooLarge(t *testing.T) {
	body := `{"title":"` + strings.Repeat("a", maxPinnedBody) + `"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/links", strings.NewReader(body))
	rec := httptest.NewRecorder()
	if pinWorkspace(rec, r, keyWS) || rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: status %d, want 413", rec.Code)
	}
}

// Every method except GET/HEAD/OPTIONS needs the write scope, not only the
// familiar write methods.
func TestRequireWriteScopeAllowlistsReads(t *testing.T) {
	h := requireWriteScope("tags.write", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	readOnly := &apitokens.TokenInfo{Scopes: "tags.read"}
	writer := &apitokens.TokenInfo{Scopes: "tags.write"}
	cases := []struct {
		method string
		info   *apitokens.TokenInfo
		want   int
	}{
		{http.MethodGet, readOnly, http.StatusNoContent},
		{http.MethodHead, readOnly, http.StatusNoContent},
		{http.MethodOptions, readOnly, http.StatusNoContent},
		{http.MethodPost, readOnly, http.StatusForbidden},
		{http.MethodDelete, readOnly, http.StatusForbidden},
		{"PURGE", readOnly, http.StatusForbidden},
		{"MERGE", nil, http.StatusForbidden},
		{http.MethodPost, writer, http.StatusNoContent},
		{"PURGE", writer, http.StatusNoContent},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "/api/v1/tags", nil)
		if c.info != nil {
			r = r.WithContext(context.WithValue(r.Context(), TokenInfoKey, c.info))
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("%s with %+v: status %d, want %d", c.method, c.info, rec.Code, c.want)
		}
	}
}

func TestPinCampaignNeedsKeyWorkspace(t *testing.T) {
	reached := false
	h := pinCampaign(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/campaigns/"+otherWS, nil))
	if reached || rec.Code != http.StatusNotFound {
		t.Fatalf("no key workspace: status %d, reached %v; want 404", rec.Code, reached)
	}
}
