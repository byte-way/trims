package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func paddleSig(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10) + ":"))
	mac.Write(body)
	return "ts=" + strconv.FormatInt(ts, 10) + ";h1=" + hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyPaddleSignatureTimestampWindow(t *testing.T) {
	const secret = "pdl_ntfset_test"
	body := []byte(`{"event_id":"evt_1","event_type":"subscription.updated"}`)
	now := time.Now()

	if !verifyPaddleSignature(body, paddleSig(secret, now.Unix(), body), secret, now) {
		t.Fatal("a fresh, correctly signed delivery must verify")
	}
	// A captured delivery replayed a day later carries its old ts.
	if verifyPaddleSignature(body, paddleSig(secret, now.Add(-24*time.Hour).Unix(), body), secret, now) {
		t.Fatal("an old signed delivery must be rejected")
	}
	if verifyPaddleSignature(body, paddleSig(secret, now.Add(time.Hour).Unix(), body), secret, now) {
		t.Fatal("a delivery dated in the future must be rejected")
	}
	if verifyPaddleSignature([]byte(`{"tampered":true}`), paddleSig(secret, now.Unix(), body), secret, now) {
		t.Fatal("a changed body must not verify")
	}
	if verifyPaddleSignature(body, "ts=abc;h1=00", secret, now) {
		t.Fatal("a malformed ts must be rejected")
	}
}

func TestPaddlePlanForPriceAcceptsOnlyKnownPrices(t *testing.T) {
	for _, k := range []string{
		"PADDLE_PRICE_PRO_MONTHLY", "PADDLE_PRICE_PRO_ANNUAL",
		"PADDLE_PRICE_INT_MONTHLY", "PADDLE_PRICE_INT_ANNUAL",
		"PADDLE_PRICE_ADV_MONTHLY", "PADDLE_PRICE_ADV_ANNUAL",
	} {
		t.Setenv(k, "")
	}
	// With the env unset, an empty price id must not match the empty env value.
	if got := paddlePlanForPrice(""); got != "" {
		t.Fatalf("empty price id mapped to %q", got)
	}
	if got := paddlePlanForPrice("pri_unknown"); got != "" {
		t.Fatalf("unknown price mapped to %q", got)
	}
	// The live Pro prices work without backend env vars (the frontend ships them).
	if got := paddlePlanForPrice(livePaddlePriceProMonthly); got != "pro" {
		t.Fatalf("live Pro monthly = %q", got)
	}
	if got := paddlePlanForPrice(livePaddlePriceProAnnual); got != "pro" {
		t.Fatalf("live Pro annual = %q", got)
	}
	t.Setenv("PADDLE_PRICE_ADV_MONTHLY", "pri_adv_test")
	if got := paddlePlanForPrice("pri_adv_test"); got != "advanced" {
		t.Fatalf("configured advanced price = %q", got)
	}
}

// A replayed delivery is refused before the event touches the database.
func TestHandlePaddleWebhookRejectsReplay(t *testing.T) {
	const secret = "pdl_ntfset_test"
	t.Setenv("PADDLE_WEBHOOK_SECRET", secret)
	body := []byte(`{"event_id":"evt_1","event_type":"subscription.activated","data":{"id":"sub_1","status":"active"}}`)
	old := time.Now().Add(-48 * time.Hour).Unix()
	r := httptest.NewRequest(http.MethodPost, "/api/billing/paddle/webhook", strings.NewReader(string(body)))
	r.Header.Set("Paddle-Signature", paddleSig(secret, old, body))
	w := httptest.NewRecorder()
	HandlePaddleWebhook(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("replayed delivery: status %d, want 401", w.Code)
	}
}
