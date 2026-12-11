package email

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanOperatorMessage(t *testing.T) {
	subject, message, err := CleanOperatorMessage(
		"  Your plan\r\nchanged\t today \u202e ",
		"Hi there,\r\n\r\n\r\n\r\nYour \u202egnp.exe\u202c plan changed.\x00\x07  \r\nThanks\u2028The team\ufeff\n\n",
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if subject != "Your plan changed today" {
		t.Errorf("subject = %q", subject)
	}
	want := "Hi there,\n\nYour gnp.exe plan changed.\nThanks\nThe team"
	if message != want {
		t.Errorf("message = %q, want %q", message, want)
	}

	// Emoji sequences keep their zero-width joiner.
	_, msg, err := CleanOperatorMessage("Hi", "Thanks \U0001F469\u200D\U0001F4BB")
	if err != nil || !strings.Contains(msg, "\u200D") {
		t.Errorf("zero-width joiner was dropped: %q, %v", msg, err)
	}
}

func TestCleanOperatorMessageRejects(t *testing.T) {
	long := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct {
		name, subject, message string
	}{
		{"empty subject", "   ", "Hello"},
		{"invisible-only subject", "\u202e\u200f\x00", "Hello"},
		{"empty message", "Hello", " \r\n\t "},
		{"long subject", long(OperatorSubjectMax + 1), "Hello"},
		{"long message", "Hello", long(OperatorMessageMax + 1)},
	}
	for _, c := range cases {
		if _, _, err := CleanOperatorMessage(c.subject, c.message); err == nil {
			t.Errorf("%s: expected an error", c.name)
		} else if _, ok := err.(OperatorMessageError); !ok {
			t.Errorf("%s: error %T is not an OperatorMessageError", c.name, err)
		}
	}
	// The caps are in characters, not bytes: a full-length message of
	// multi-byte characters is accepted.
	if _, _, err := CleanOperatorMessage("Hello", strings.Repeat("é", OperatorMessageMax)); err != nil {
		t.Errorf("multi-byte message at the cap was refused: %v", err)
	}
}

func TestOperatorMessageEmailEscapesEverything(t *testing.T) {
	subject, message, err := CleanOperatorMessage(
		`Update <b onmouseover="x">now</b>`,
		"Line one <script>alert(1)</script>\nLine two & <a href=\"https://evil.test\">click</a>",
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, everyone := range []bool{false, true} {
		html := renderTransactional(operatorMessageTemplate("user@example.test", subject, message, everyone))

		for _, bad := range []string{"<script>", "<b onmouseover", `<a href="https://evil.test"`} {
			if strings.Contains(html, bad) {
				t.Errorf("everyone=%v: operator text reached the email as markup: %q", everyone, bad)
			}
		}
		for _, good := range []string{
			"&lt;script&gt;alert(1)&lt;/script&gt;<br>Line two &amp; &lt;a href=",
			"Update &lt;b onmouseover=&quot;x&quot;&gt;now&lt;/b&gt;",
			"Message from TRIMS",
			"user@example.test",
			"We never ask for your password",
		} {
			if !strings.Contains(html, good) {
				t.Errorf("everyone=%v: email is missing %q", everyone, good)
			}
		}
		wantSentBy := "about your account."
		if everyone {
			wantSentBy = "to everyone with a TRIMS account."
		}
		if !strings.Contains(html, wantSentBy) {
			t.Errorf("everyone=%v: footer does not say %q", everyone, wantSentBy)
		}
	}
}

func TestOperatorPreheaderIsShortAndOneLine(t *testing.T) {
	p := operatorPreheader("First line\nsecond line " + strings.Repeat("word ", 60))
	if strings.Contains(p, "\n") {
		t.Errorf("preheader has a line break: %q", p)
	}
	if n := utf8.RuneCountInString(p); n > operatorPreheaderMax {
		t.Errorf("preheader is %d characters, want at most %d", n, operatorPreheaderMax)
	}
	if !strings.HasPrefix(p, "First line second line") {
		t.Errorf("preheader = %q", p)
	}
	if got := operatorPreheader("Short note"); got != "Short note" {
		t.Errorf("short preheader = %q", got)
	}
}
