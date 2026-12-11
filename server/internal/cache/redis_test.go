package cache

import (
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"
)

// The parse error for a bad REDIS_URL is logged. It must say why parsing failed
// without echoing the URL, which carries the Redis password.
func TestRedactURLErrorNeverEchoesThePassword(t *testing.T) {
	const pw = "s3cr%zzet-placeholder"
	for _, raw := range []string{
		"redis://:" + pw + "@localhost:6379/0", // bad %-escape in the password
		"redis://:s3cret-placeholder@localhost:abc/0",
		"redis://:s3cret-placeholder\x7f@localhost/0",
	} {
		_, err := redis.ParseURL(raw)
		if err == nil {
			t.Fatalf("expected a parse error for %q", raw)
		}
		msg := redactURLError(err)
		if strings.Contains(msg, "s3cr") || strings.Contains(msg, "placeholder") || strings.Contains(msg, "redis://") {
			t.Fatalf("redacted error leaks the URL: %q", msg)
		}
		if msg == "" {
			t.Fatal("redacted error is empty")
		}
	}
}

func TestRedactURLErrorKeepsNonURLErrors(t *testing.T) {
	_, err := redis.ParseURL("ftp://localhost:6379")
	if err == nil {
		t.Fatal("expected a scheme error")
	}
	if got := redactURLError(err); !strings.Contains(got, "scheme") {
		t.Fatalf("scheme error lost its reason: %q", got)
	}
}
