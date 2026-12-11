package app

import (
	"strconv"

	"github.com/byte-way/trims/server/internal/bio"
)

// currencyDecimals is how many minor-unit digits a currency has: 0 for
// zero-decimal currencies (jpy, krw, clp, vnd, ...), else 2. The list lives in
// internal/bio (bio.CurrencyExponent) and is pinned to the frontend by a test,
// so there is one definition.
func currencyDecimals(currency string) int { return bio.CurrencyExponent(currency) }

// formatMinorPlain renders a minor-unit amount as a plain decimal string for
// CSV exports: "1234.50" for USD, "1234" for JPY.
func formatMinorPlain(amount int64, currency string) string {
	if currencyDecimals(currency) == 0 {
		return strconv.FormatInt(amount, 10)
	}
	return strconv.FormatFloat(float64(amount)/100, 'f', 2, 64)
}
