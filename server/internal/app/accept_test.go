package app

import "testing"

// prefersMarkdown decides which representation a caller gets, so both of its wrong
// answers are user-visible: markdown served to a browser is a broken page, and HTML
// served to an agent that asked for markdown defeats the negotiation entirely.
func TestPrefersMarkdown(t *testing.T) {
	cases := []struct {
		accept string
		want   bool
		why    string
	}{
		{"text/markdown", true, "an explicit markdown request"},
		{"text/markdown, text/html;q=0.9", true, "markdown ranked above html"},
		{"text/html;q=0.8, text/markdown;q=0.8", true, "a tie goes to markdown, which was asked for explicitly"},
		{"text/markdown;q=1.0", true, "an explicit q of 1"},

		// The cases a strings.Contains check gets wrong.
		{"text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8", false, "an ordinary browser"},
		{"text/markdown;q=0.1, text/html", false, "markdown mentioned but not wanted"},
		{"text/markdown;q=0", false, "q=0 is a refusal, not a weak preference"},
		{"*/*", false, "no preference expressed; curl's default must not flip a page to markdown"},
		{"", false, "no header at all"},
		{"application/json", false, "an API client asking for neither"},
		{"application/xhtml+xml, text/markdown;q=0.5", false, "xhtml counts as html for this decision"},

		// Formatting a real client might send.
		{"TEXT/MARKDOWN", true, "media types are case-insensitive"},
		{"  text/markdown ; q=0.9 ,  text/html ; q=0.4  ", true, "surrounding whitespace"},
		{"text/markdown;charset=utf-8", true, "an unrelated parameter is not a q-value"},
		{"text/markdown;q=nonsense", true, "an unparseable q falls back to 1 rather than 0"},
	}

	for _, c := range cases {
		if got := prefersMarkdown(c.accept); got != c.want {
			t.Errorf("prefersMarkdown(%q) = %v, want %v -- %s", c.accept, got, c.want, c.why)
		}
	}
}

func TestParseAcceptPart(t *testing.T) {
	if mt, q := parseAcceptPart(" Text/Markdown ; Q=0.4 "); mt != "text/markdown" || q != 0.4 {
		t.Errorf("parseAcceptPart = (%q, %v), want (text/markdown, 0.4)", mt, q)
	}
	if _, q := parseAcceptPart("text/html"); q != 1 {
		t.Errorf("a missing q must default to 1, got %v", q)
	}
}
