package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// These endpoints send mail to an address an anonymous caller chooses, so the
// per-email cap is the only thing standing between us and being a mail-bombing
// service.

// With no Redis configured, the limiter must still enforce. The old inline code
// skipped the cap entirely when cache.Client was nil, so a Redis outage
// removed the protection while the per-IP limiter next to it failed closed.
func TestAllowEmailActionEnforcesWithoutRedis(t *testing.T) {
	lim := EmailRateLimit{Action: "test_norepeat", Max: 3, Window: time.Minute}
	ctx := context.Background()
	email := "victim@example.com"

	for i := 1; i <= 3; i++ {
		ok, wait := AllowEmailAction(ctx, lim, email)
		if !ok {
			t.Fatalf("request %d was refused; the first %d must be allowed", i, lim.Max)
		}
		if wait != 0 {
			t.Errorf("request %d returned a wait of %v while still allowed", i, wait)
		}
	}

	ok, wait := AllowEmailAction(ctx, lim, email)
	if ok {
		t.Fatal("request 4 was allowed; the cap is not being enforced without Redis")
	}
	if wait <= 0 || wait > time.Minute {
		t.Errorf("retry-after = %v, want a positive duration within the window", wait)
	}
}

// The counter is per address: throttling one victim must not lock out everyone.
func TestAllowEmailActionIsPerAddress(t *testing.T) {
	lim := EmailRateLimit{Action: "test_peraddr", Max: 1, Window: time.Minute}
	ctx := context.Background()

	if ok, _ := AllowEmailAction(ctx, lim, "a@example.com"); !ok {
		t.Fatal("first request for a@ refused")
	}
	if ok, _ := AllowEmailAction(ctx, lim, "a@example.com"); ok {
		t.Fatal("second request for a@ allowed past a max of 1")
	}
	if ok, _ := AllowEmailAction(ctx, lim, "b@example.com"); !ok {
		t.Fatal("b@ was refused because a@ was throttled; the counter is not per address")
	}
}

// Case and whitespace must not create separate buckets, or "Victim@x.com " is a
// free extra send.
func TestAllowEmailActionNormalizesAddress(t *testing.T) {
	lim := EmailRateLimit{Action: "test_norm", Max: 1, Window: time.Minute}
	ctx := context.Background()

	if ok, _ := AllowEmailAction(ctx, lim, "user@example.com"); !ok {
		t.Fatal("first request refused")
	}
	for _, variant := range []string{"USER@example.com", " user@example.com ", "User@Example.com"} {
		if ok, _ := AllowEmailAction(ctx, lim, variant); ok {
			t.Errorf("%q bypassed the cap; addresses are not normalised", variant)
		}
	}
}

// The bucket must expire, otherwise a throttled user is locked out permanently.
func TestAllowEmailActionWindowExpires(t *testing.T) {
	lim := EmailRateLimit{Action: "test_expiry", Max: 1, Window: 40 * time.Millisecond}
	ctx := context.Background()

	if ok, _ := AllowEmailAction(ctx, lim, "expire@example.com"); !ok {
		t.Fatal("first request refused")
	}
	if ok, _ := AllowEmailAction(ctx, lim, "expire@example.com"); ok {
		t.Fatal("second request allowed inside the window")
	}
	time.Sleep(60 * time.Millisecond)
	if ok, _ := AllowEmailAction(ctx, lim, "expire@example.com"); !ok {
		t.Fatal("still refused after the window elapsed; buckets are not expiring")
	}
}

// The address must not be recoverable from the cache key, so a Redis dump is not a
// list of everyone who ever reset a password.
func TestEmailRateKeyDoesNotLeakAddress(t *testing.T) {
	k := emailRateKey("pw_reset", "someone@example.com")
	for _, leak := range []string{"someone", "example.com", "someone@example.com"} {
		if contains(k, leak) {
			t.Errorf("key %q contains %q in plaintext", k, leak)
		}
	}
	if k == emailRateKey("pw_reset", "other@example.com") {
		t.Error("different addresses produced the same key")
	}
	if k != emailRateKey("pw_reset", "someone@example.com") {
		t.Error("key is not stable for the same address")
	}
	// Namespaced per action, so hitting the reset cap does not also block sign-in.
	if k == emailRateKey("magic_link", "someone@example.com") {
		t.Error("different actions share a key")
	}
}

func contains(haystack, needle string) bool {
	return len(needle) > 0 && len(haystack) >= len(needle) &&
		(func() bool {
			for i := 0; i+len(needle) <= len(haystack); i++ {
				if haystack[i:i+len(needle)] == needle {
					return true
				}
			}
			return false
		})()
}

// A throttled request must look like a throttled request. Answering with a success
// shape is what made a rate limit get reported as "magic link is broken".
func TestWriteEmailRateLimitedShape(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteEmailRateLimited(rec, 7*time.Minute)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	ra := rec.Header().Get("Retry-After")
	if n, err := strconv.Atoi(ra); err != nil || n != 420 {
		t.Errorf("Retry-After = %q, want 420", ra)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body["code"] != "email_rate_limited" {
		t.Errorf("code = %v", body["code"])
	}
	if body["error"] == nil || body["error"] == "" {
		t.Error("no error message for the client to display")
	}
	// Must not confirm whether the account exists.
	msg, _ := body["error"].(string)
	for _, leak := range []string{"exists", "not found", "no account", "unknown"} {
		if contains(msg, leak) {
			t.Errorf("message %q hints at account existence via %q", msg, leak)
		}
	}
}

// A zero or negative duration must still produce a usable Retry-After rather than 0,
// which some clients read as "retry immediately".
func TestWriteEmailRateLimitedClampsRetryAfter(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Minute, time.Millisecond} {
		rec := httptest.NewRecorder()
		WriteEmailRateLimited(rec, d)
		n, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		if err != nil || n < 1 {
			t.Errorf("duration %v gave Retry-After %q", d, rec.Header().Get("Retry-After"))
		}
	}
}
