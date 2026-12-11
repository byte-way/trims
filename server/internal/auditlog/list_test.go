package auditlog

import (
	"net/url"
	"testing"
)

func TestParseListQuery(t *testing.T) {
	lq, err := parseListQuery(url.Values{"limit": {"500"}, "offset": {"40"}, "from": {"2026-01-01"}, "to": {"2026-01-31"}})
	if err != nil {
		t.Fatal(err)
	}
	if lq.Limit != maxPageSize || lq.Offset != 40 {
		t.Errorf("limit/offset = %d/%d", lq.Limit, lq.Offset)
	}
	if lq.From == nil || lq.To == nil || lq.To.Day() != 1 || lq.To.Month() != 2 {
		t.Errorf("a bare 'to' date must include the whole day: %v", lq.To)
	}
	if d, _ := parseListQuery(url.Values{}); d.Limit != defaultPageSize {
		t.Error("default page size")
	}
	for _, bad := range []url.Values{{"limit": {"0"}}, {"offset": {"-1"}}, {"from": {"nope"}}, {"from": {"2026-02-01"}, "to": {"2026-01-01"}}} {
		if _, err := parseListQuery(bad); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}

func TestSanitizeCSVCell(t *testing.T) {
	for in, want := range map[string]string{"=1+1": "'=1+1", "+x": "'+x", "-2": "'-2", "@a": "'@a", "ok": "ok", "": ""} {
		if got := sanitizeCSVCell(in); got != want {
			t.Errorf("sanitizeCSVCell(%q) = %q", in, got)
		}
	}
}
