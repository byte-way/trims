package email

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHeaderTextStripsLineBreaks(t *testing.T) {
	cases := map[string]string{
		"Acme invited you to Team on TRIMS":     "Acme invited you to Team on TRIMS",
		"Team\r\nBcc: victim@example.test":      "Team Bcc: victim@example.test",
		"a\nb\rc\td\x00e\x7ff":                  "a b c d e f",
		"line\u2028sep\u2029para":               "line sep para",
		"\r\n leading and trailing breaks \r\n": " leading and trailing breaks ",
	}
	for in, want := range cases {
		if got := headerText(in); got != want {
			t.Errorf("headerText(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(headerText(in), "\r\n") {
			t.Errorf("headerText(%q) still contains a line break", in)
		}
	}
}

func TestValidRecipient(t *testing.T) {
	ok := []string{"user@example.test", "first.last+tag@sub.example.test", "jürgen@example.de"}
	for _, a := range ok {
		if !validRecipient(a) {
			t.Errorf("validRecipient(%q) = false, want true", a)
		}
	}
	bad := []string{
		"", "@example.test", "user@", "user", "a@b@c.test",
		"user@example.test, other@example.test",
		"user@example.test;other@example.test",
		"Name <user@example.test>",
		"user@example.test\r\nBcc: other@example.test",
		"user @example.test",
		strings.Repeat("a", 320) + "@example.test",
	}
	for _, a := range bad {
		if validRecipient(a) {
			t.Errorf("validRecipient(%q) = true, want false", a)
		}
	}
}

// providerStub records what each provider receives.
func providerStub(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var calls atomic.Int32
	var lastBody atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		b, _ := io.ReadAll(r.Body)
		lastBody.Store(b)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"x"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &lastBody
}

func TestSendSanitizesSubjectAndRejectsBadRecipients(t *testing.T) {
	for _, provider := range []string{"resend", "brevo"} {
		t.Run(provider, func(t *testing.T) {
			srv, calls, lastBody := providerStub(t)
			s := &Sender{
				provider: provider, apiKey: "test-placeholder-key",
				from: "TRIMS <no-reply@example.test>", fromName: "TRIMS", fromEmail: "no-reply@example.test",
				baseURL: srv.URL, client: srv.Client(),
			}
			ctx := context.Background()

			if err := s.Send(ctx, "victim@example.test, attacker@example.test", "hi", "<p>x</p>"); err == nil {
				t.Fatal("Send accepted two recipients in one address")
			}
			if err := s.Send(ctx, "victim@example.test\r\nBcc: attacker@example.test", "hi", "<p>x</p>"); err == nil {
				t.Fatal("Send accepted a recipient with a line break")
			}
			if n := calls.Load(); n != 0 {
				t.Fatalf("provider was called %d times for rejected recipients", n)
			}

			if err := s.Send(ctx, "user@example.test", "Acme\r\nBcc: attacker@example.test", "<p>x</p>"); err != nil {
				t.Fatalf("Send: %v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(lastBody.Load().([]byte), &payload); err != nil {
				t.Fatalf("provider body is not JSON: %v", err)
			}
			subject, _ := payload["subject"].(string)
			if strings.ContainsAny(subject, "\r\n") || subject != "Acme Bcc: attacker@example.test" {
				t.Fatalf("subject sent to provider = %q", subject)
			}
		})
	}
}

func TestButtonURLIsEscapedInHref(t *testing.T) {
	html := renderTransactional(mailTemplate{
		Subject:    "s",
		Headline:   "h",
		Intro:      "i",
		ButtonText: "Open <now>",
		ButtonURL:  `https://app.example.test/x?a=1&b="><script>alert(1)</script>`,
	})
	if strings.Contains(html, `"><script>`) || strings.Contains(html, "<script>") {
		t.Fatal("ButtonURL broke out of the href attribute")
	}
	if !strings.Contains(html, `href="https://app.example.test/x?a=1&amp;b=&quot;&gt;&lt;script&gt;alert(1)&lt;/script&gt;"`) {
		t.Fatal("escaped href not found")
	}
	if strings.Contains(html, "Open <now>") {
		t.Fatal("ButtonText was not escaped")
	}
}

func TestEyebrowAndDetailsAreEscaped(t *testing.T) {
	html := renderTransactional(mailTemplate{
		Subject:  "s",
		Eyebrow:  "Sign <in>",
		Headline: "h",
		Intro:    "i",
		Details:  []Metric{{Label: "Account <x>", Value: `a@b.test"><img src=x onerror=alert(1)>`}},
	})
	if strings.Contains(html, "Sign <in>") || !strings.Contains(html, "Sign &lt;in&gt;") {
		t.Fatal("eyebrow was not escaped")
	}
	if strings.Contains(html, "<img") || strings.Contains(html, "Account <x>") {
		t.Fatal("details row was not escaped")
	}
}

func TestShellOmitsEmptyBlocksAndKeepsFooterLinks(t *testing.T) {
	html := renderTransactional(mailTemplate{Subject: "s", Headline: "h", Intro: "i"})
	for _, absent := range []string{"Button not working?", "border-left:3px solid", "text-transform:uppercase"} {
		if strings.Contains(html, absent) {
			t.Fatalf("template without link, note or eyebrow still rendered %q", absent)
		}
	}
	for _, link := range []string{"https://trims.app/help", "https://trims.app/privacy", "https://trims.app/terms"} {
		if !strings.Contains(html, link) {
			t.Fatalf("footer link %s missing", link)
		}
	}
}

func TestAuthEmailsNameTheAccountAndEscapeIt(t *testing.T) {
	to := `a<b>@example.test`
	for name, tpl := range map[string]mailTemplate{
		"verification": verificationTemplate(to, "https://trims.app/verify-email?token=t"),
		"magic link":   magicLinkTemplate(to, "https://trims.app/magic-link?token=t"),
		"reset":        passwordResetTemplate(to, "https://trims.app/reset-password?token=t"),
	} {
		html := renderTransactional(tpl)
		if strings.Contains(html, "a<b>@") {
			t.Fatalf("%s: recipient address was not escaped", name)
		}
		if !strings.Contains(html, "a&lt;b&gt;@example.test") {
			t.Fatalf("%s: recipient address missing from the body", name)
		}
		if tpl.Eyebrow == "" || len(tpl.Details) == 0 || tpl.ButtonURL == "" {
			t.Fatalf("%s: eyebrow, details or button missing", name)
		}
	}
	if !magicLinkTemplate(to, "u").FooterAccent || !passwordResetTemplate(to, "u").FooterAccent {
		t.Fatal("sign-in and reset emails must use the security callout")
	}
}

func TestProviderSelectionPrefersBrevoAndNeverAutoPicksResend(t *testing.T) {
	t.Setenv("EMAIL_PROVIDER", "")
	t.Setenv("BREVO_API_KEY", "")
	t.Setenv("RESEND_API_KEY", "re_test")
	if s := NewSender(nil); s != nil {
		t.Fatalf("a Resend key alone selected provider %q; want no sender", s.provider)
	}

	t.Setenv("BREVO_API_KEY", "xkeysib-test")
	if s := NewSender(nil); s == nil || s.provider != "brevo" {
		t.Fatal("BREVO_API_KEY did not select brevo")
	}

	t.Setenv("EMAIL_PROVIDER", "resend")
	if s := NewSender(nil); s == nil || s.provider != "resend" {
		t.Fatal("EMAIL_PROVIDER=resend should still be honoured when asked for by name")
	}
}

func TestGooglePasswordResetEmail(t *testing.T) {
	tpl := googlePasswordResetTemplate(`a<b>@example.test`, "https://trims.app/login")
	html := renderTransactional(tpl)
	if strings.Contains(html, "a<b>@") || !strings.Contains(html, "a&lt;b&gt;@example.test") {
		t.Fatal("recipient address must be escaped and shown")
	}
	if !strings.Contains(html, `href="https://trims.app/login"`) {
		t.Fatal("the email must point back to sign-in")
	}
	// It must not look like, or contain, a way to set a password.
	if strings.Contains(html, "reset-password") || strings.Contains(strings.ToLower(tpl.ButtonText), "password") {
		t.Fatal("the Google notice must not offer a password reset")
	}
}
