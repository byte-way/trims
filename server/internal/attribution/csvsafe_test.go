package attribution

import "testing"

// A formula after leading whitespace or a newline was missed by the first-byte
// check; a spreadsheet may strip the whitespace on import.
func TestCSVSafeLooksPastLeadingWhitespace(t *testing.T) {
	for in, want := range map[string]string{
		"=1+1":   "'=1+1",
		" =1+1":  "' =1+1",
		"\n=1+1": "'\n=1+1",
		"-x":     "'-x",
		"plain":  "plain",
		" plain": " plain",
	} {
		if got := CSVSafe(in); got != want {
			t.Errorf("CSVSafe(%q) = %q, want %q", in, got, want)
		}
	}
}
