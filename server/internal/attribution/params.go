package attribution

import (
	"strings"
	"time"

	// Embed the IANA database so ?tz= works on hosts (and Windows dev machines)
	// without a system zoneinfo. ~450KB in the binary.
	_ "time/tzdata"
)

// Request parameter normalisation shared by the handlers and the reports. All pure,
// all unit-tested.

// Conversion type filters.
const (
	TypeSale = "sale"
	TypeLead = "lead"
	TypeAll  = "all"
)

// NormalizeType maps ?type= to sale|lead|all, defaulting to sale.
func NormalizeType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case TypeLead:
		return TypeLead
	case TypeAll:
		return TypeAll
	}
	return TypeSale
}

// NormalizeCurrency returns a lowercased ISO-4217-shaped code, or "" when the input is
// empty or malformed (the caller then auto-selects the primary currency).
func NormalizeCurrency(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	if len(c) != 3 {
		return ""
	}
	for _, r := range c {
		if r < 'a' || r > 'z' {
			return ""
		}
	}
	return c
}

// LoadTimezone resolves an IANA zone name. ok is false for empty or unknown names, in
// which case UTC is returned.
func LoadTimezone(name string) (*time.Location, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return time.UTC, false
	}
	// "Local" would make results depend on the server's zone, which is exactly what
	// this parameter exists to avoid.
	if strings.EqualFold(name, "local") {
		return time.UTC, false
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC, false
	}
	return loc, true
}

// ParseTimezone returns the location and its canonical name, falling back to UTC.
func ParseTimezone(name string) (*time.Location, string) {
	loc, ok := LoadTimezone(name)
	if !ok {
		return time.UTC, "UTC"
	}
	return loc, loc.String()
}

// ClampDays bounds a ?days= value: default def when <= 0, capped at max.
func ClampDays(days, def, max int) int {
	if days <= 0 {
		return def
	}
	if days > max {
		return max
	}
	return days
}

// Window returns [since, until) covering the last `days` calendar days including
// today, with boundaries at local midnight in loc. Returned in UTC.
func Window(days int, loc *time.Location, now time.Time) (time.Time, time.Time) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	startOfToday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	until := startOfToday.AddDate(0, 0, 1)
	since := until.AddDate(0, 0, -days)
	return since.UTC(), until.UTC()
}
