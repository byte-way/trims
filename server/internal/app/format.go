package app

import (
	"math"
	"strings"
)

func round2(v float64) float64 { return math.Round(v*100) / 100 }

// sanitizeCSVField neutralises spreadsheet formula injection in one CSV cell.
// It uses csvSafeCell's rule (links_export.go), which also catches a formula
// that follows leading whitespace or a newline that a spreadsheet may strip on
// import.
func sanitizeCSVField(f string) string {
	return csvSafeCell(f)
}

func toInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case int8:
		return int(t)
	case int16:
		return int(t)
	case int32:
		return int(t)
	case int64:
		return int(t)
	case float32:
		return int(t)
	case float64:
		return int(t)
	case uint:
		return int(t)
	case uint32:
		return int(t)
	case uint64:
		return int(t)
	default:
		return 0
	}
}

// csvEscape makes one CSV field. It neutralises spreadsheet formulas first
// (sanitizeCSVField), then quotes the field when it contains a comma, quote, or
// newline. Titles can come from scraped pages, so a title such as
// HYPERLINK(...) must not run as a formula when an export is opened in Excel or
// Sheets.
func csvEscape(s string) string {
	s = sanitizeCSVField(s)
	if strings.ContainsAny(s, ",\"\n\r") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}
