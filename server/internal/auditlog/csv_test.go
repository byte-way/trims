package auditlog

import "testing"

// A formula after leading whitespace or a newline was missed by the first-byte
// check; a spreadsheet may strip the whitespace on import.
func TestSanitizeCSVCellLooksPastLeadingWhitespace(t *testing.T) {
	for in, want := range map[string]string{
		" =1+1":     "' =1+1",
		"\n=1+1":    "'\n=1+1",
		"  @SUM(A)": "'  @SUM(A)",
		" plain":    " plain",
	} {
		if got := sanitizeCSVCell(in); got != want {
			t.Errorf("sanitizeCSVCell(%q) = %q, want %q", in, got, want)
		}
	}
}
