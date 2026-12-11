package events

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func TestSignatureHeaderFormat(t *testing.T) {
	body := []byte(`{"id":"evt_1","type":"link.created"}`)
	got := SignatureHeaderValue("whsec_test", 1700000000, body)

	mac := hmac.New(sha256.New, []byte("whsec_test"))
	mac.Write([]byte("1700000000." + string(body)))
	want := "t=1700000000,v1=" + hex.EncodeToString(mac.Sum(nil))
	if got != want {
		t.Fatalf("header = %q\nwant     %q", got, want)
	}
	if !VerifySignature("whsec_test", body, got, 0) {
		t.Error("own signature must verify")
	}
	if VerifySignature("other", body, got, 0) || VerifySignature("whsec_test", []byte("x"), got, 0) {
		t.Error("wrong secret / body must not verify")
	}
	if VerifySignature("whsec_test", body, got, time.Minute) {
		t.Error("an old timestamp must fail the tolerance check")
	}
	if SignatureHeaderValue("", 1, body) != "" {
		t.Error("no secret, no header")
	}
}

func TestRetryScheduleAndRetryableStatus(t *testing.T) {
	want := []time.Duration{time.Second, 5 * time.Second, 25 * time.Second}
	if len(RetryDelays) != len(want) {
		t.Fatalf("RetryDelays = %v", RetryDelays)
	}
	for i := range want {
		if RetryDelays[i] != want[i] {
			t.Fatalf("RetryDelays = %v, want %v", RetryDelays, want)
		}
	}
	for status, retry := range map[int]bool{0: true, 500: true, 503: true, 429: true, 400: false, 404: false, 410: false} {
		if retryableStatus(status) != retry {
			t.Errorf("retryableStatus(%d) = %v", status, !retry)
		}
	}
}

func TestSupportedEventsExact(t *testing.T) {
	want := map[string]bool{"link.created": true, "link.updated": true, "link.deleted": true, "lead.created": true, "sale.created": true}
	if len(SupportedEvents) != len(want) {
		t.Fatalf("SupportedEvents = %v", SupportedEvents)
	}
	for _, e := range SupportedEvents {
		if !want[e] {
			t.Errorf("unexpected event %q", e)
		}
	}
}
