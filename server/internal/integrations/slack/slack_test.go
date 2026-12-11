package slackintegration

import (
	"context"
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

// Without SLACK_SIGNING_SECRET the command must be refused, not accepted
// unsigned: anyone could otherwise create links in any connected workspace.
func TestSlashCommandFailsClosedWithoutSigningSecret(t *testing.T) {
	t.Setenv("SLACK_SIGNING_SECRET", "")
	body := "team_id=T123&text=shorten+https%3A%2F%2Fexample.com"
	r := httptest.NewRequest(http.MethodPost, "/api/integrations/slack/command", strings.NewReader(body))
	w := httptest.NewRecorder()
	HandleSlashCommand(w, r)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", w.Code)
	}
}

func TestVerifySlackSignatureWindow(t *testing.T) {
	const secret = "slack-secret"
	body := []byte("team_id=T123&text=help")
	sign := func(ts string) http.Header {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte("v0:" + ts + ":"))
		mac.Write(body)
		h := http.Header{}
		h.Set("X-Slack-Request-Timestamp", ts)
		h.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
		return h
	}
	now := time.Now().Unix()
	if err := verifySlackSignature(secret, sign(strconv.FormatInt(now, 10)), body); err != nil {
		t.Fatalf("current request rejected: %v", err)
	}
	for _, ts := range []int64{now - 600, now + 600} {
		if err := verifySlackSignature(secret, sign(strconv.FormatInt(ts, 10)), body); err == nil {
			t.Errorf("timestamp %d (now %d) must be rejected", ts, now)
		}
	}
	if err := verifySlackSignature(secret, sign("not-a-number"), body); err == nil {
		t.Error("non-numeric timestamp must be rejected")
	}
}

// The slash command inserts links directly, so it must apply the destination
// checks of link creation itself. db.Pool is nil here: reaching the insert
// would panic, so a clean error proves the check runs first.
func TestShortenRefusesUnsafeDestinations(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1/admin", "http://10.0.0.5/", "http://169.254.169.254/latest/meta-data"} {
		if _, err := shortenForWorkspace(context.Background(), "11111111-1111-1111-1111-111111111111", raw); err == nil {
			t.Errorf("%s must be refused", raw)
		}
	}
}

func TestSlackEscaperStopsMentions(t *testing.T) {
	got := slackEscaper.Replace("https://example.com/<!channel>&x")
	if strings.ContainsAny(got, "<>") || !strings.Contains(got, "&lt;!channel&gt;&amp;x") {
		t.Fatalf("escaped = %q", got)
	}
}

func TestRandomShortCodeShapeAndSpread(t *testing.T) {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		c := randomShortCode()
		if len(c) != 7 {
			t.Fatalf("code %q has length %d", c, len(c))
		}
		for _, ch := range c {
			if !strings.ContainsRune(alphabet, ch) {
				t.Fatalf("code %q has character %q outside the alphabet", c, ch)
			}
		}
		seen[c] = true
	}
	// The old clock-based generator repeated codes within the same instant.
	if len(seen) < 195 {
		t.Fatalf("only %d distinct codes out of 200", len(seen))
	}
}
