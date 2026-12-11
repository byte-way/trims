package conversions

import (
	"errors"
	"strings"
)

// ErrInvalidCurrency is returned when a currency is not a 3-letter alphabetic
// ISO 4217 code.
var ErrInvalidCurrency = errors.New("currency must be a 3-letter ISO 4217 code")

// NormalizeCurrency trims and lowercases a currency code and validates that it
// is three ASCII letters. An empty input defaults to "usd" (the historical
// default of the API). Anything else that is not [A-Za-z]{3} is rejected.
func NormalizeCurrency(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if c == "" {
		return "usd", nil
	}
	if len(c) != 3 {
		return "", ErrInvalidCurrency
	}
	for i := 0; i < len(c); i++ {
		if c[i] < 'a' || c[i] > 'z' {
			return "", ErrInvalidCurrency
		}
	}
	return c, nil
}
