package hubspotintegration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
)

const testSecret = "hubspot-test-secret"

func signV3(method, uri, body, ts string) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(method + uri + body + ts))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func v3Request(body string, ts time.Time, sig string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "https://api.example.test/api/integrations/hubspot/webhook", strings.NewReader(body))
	r.Host = "api.example.test"
	tsRaw := strconv.FormatInt(ts.UnixMilli(), 10)
	if sig == "" {
		sig = signV3(http.MethodPost, "https://api.example.test/api/integrations/hubspot/webhook", body, tsRaw)
	}
	r.Header.Set("X-HubSpot-Signature-v3", sig)
	r.Header.Set("X-HubSpot-Request-Timestamp", tsRaw)
	return r
}

func TestVerifyHubSpotV3(t *testing.T) {
	now := time.Now()
	body := `[{"eventId":1,"portalId":42}]`

	if err := verifyHubSpotV3(testSecret, v3Request(body, now, ""), []byte(body), now); err != nil {
		t.Fatalf("valid v3 request rejected: %v", err)
	}
	// Replay: the same signed request ten minutes later.
	if err := verifyHubSpotV3(testSecret, v3Request(body, now.Add(-10*time.Minute), ""), []byte(body), now); err == nil {
		t.Fatal("a request older than 5 minutes must be rejected")
	}
	if err := verifyHubSpotV3(testSecret, v3Request(body, now.Add(10*time.Minute), ""), []byte(body), now); err == nil {
		t.Fatal("a request from the future must be rejected")
	}
	// Tampered body.
	if err := verifyHubSpotV3(testSecret, v3Request(body, now, ""), []byte(`[{"eventId":2}]`), now); err == nil {
		t.Fatal("a changed body must not verify")
	}
	// Wrong secret.
	if err := verifyHubSpotV3("other", v3Request(body, now, ""), []byte(body), now); err == nil {
		t.Fatal("wrong secret must not verify")
	}
	// Missing headers.
	r := v3Request(body, now, "")
	r.Header.Del("X-HubSpot-Request-Timestamp")
	if err := verifyHubSpotV3(testSecret, r, []byte(body), now); err == nil {
		t.Fatal("missing timestamp must be rejected")
	}
}

func TestHubSpotEventKey(t *testing.T) {
	if k := hubspotEventKey(hubspotEvent{EventID: 7, PortalID: 42}); k != "hubspot:webhook:event:42:7" {
		t.Fatalf("key = %q", k)
	}
	// Same event id from another portal is a different event.
	if hubspotEventKey(hubspotEvent{EventID: 7, PortalID: 43}) == hubspotEventKey(hubspotEvent{EventID: 7, PortalID: 42}) {
		t.Fatal("keys must include the portal")
	}
	if k := hubspotEventKey(hubspotEvent{PortalID: 42}); k != "" {
		t.Fatalf("an event without an id must not be deduped, got %q", k)
	}
}

func TestSignedURIDecodesHubSpotCharacters(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/integrations/hubspot/webhook?a=b%3Ac", nil)
	r.Host = "api.example.test"
	if got, want := hubspotSignedURI(r), "https://api.example.test/api/integrations/hubspot/webhook?a=b:c"; got != want {
		t.Fatalf("signed uri = %q, want %q", got, want)
	}
}

// The v1 header alone (sha256(secret + body), no timestamp) is not accepted, so
// a captured request cannot be replayed.
func TestHandleWebhookRejectsV1Only(t *testing.T) {
	t.Setenv("HUBSPOT_CLIENT_SECRET", testSecret)
	body := `[{"eventId":1,"portalId":42}]`
	sum := sha256.Sum256([]byte(testSecret + body))
	r := httptest.NewRequest(http.MethodPost, "/api/integrations/hubspot/webhook", strings.NewReader(body))
	r.Header.Set("X-HubSpot-Signature", hex.EncodeToString(sum[:]))
	w := httptest.NewRecorder()
	HandleWebhook(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("v1-only request: status %d, want 401", w.Code)
	}
}

// Cookie sessions carry no workspace in context; the ?workspaceId= claim must
// go through wsauth.Require (no DB here, so the caller is not a member).
func TestHandleInstallChecksWorkspaceRole(t *testing.T) {
	t.Setenv("HUBSPOT_CLIENT_ID", "client")
	t.Setenv("INTEGRATIONS_STATE_SECRET", "state-secret")
	ctx := context.WithValue(context.Background(), auth.UserIDKey, "user-1")
	r := httptest.NewRequest(http.MethodGet, "/api/integrations/hubspot/install?workspaceId=11111111-1111-1111-1111-111111111111", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	HandleInstall(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (not a member); install must not redirect to HubSpot", w.Code)
	}
}
