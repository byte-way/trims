package bio

import (
	"strings"
)

// Selling on a bio page.
//
// TRIMS bills on Paddle, a merchant of record that cannot pay out to third-party
// sellers. So creators sell through their own provider account: the money never
// touches a TRIMS balance and no payout system is needed. Providers TRIMS does not
// integrate fall back to an external payment link, where only the click is
// tracked.
//
// A product records its provider in a column (migration 066), and the provider is
// injected, so attribution, idempotency, counters and delivery gating can be
// tested with a fake and no credentials.

// Money formatting

// zeroDecimalCurrencies have no minor unit: 1000 means ¥1000, not ¥10.00. This is
// why the columns are named _minor.
var zeroDecimalCurrencies = map[string]bool{
	"bif": true, "clp": true, "djf": true, "gnf": true, "jpy": true, "kmf": true,
	"krw": true, "mga": true, "pyg": true, "rwf": true, "ugx": true, "vnd": true,
	"vuv": true, "xaf": true, "xof": true, "xpf": true,
}

// CurrencyExponent returns how many decimal places a currency has.
func CurrencyExponent(currency string) int {
	if zeroDecimalCurrencies[strings.ToLower(strings.TrimSpace(currency))] {
		return 0
	}
	return 2
}

// MinorToMajor converts a stored amount into major units for display only.
// Nothing stores or computes with the float.
func MinorToMajor(amountMinor int64, currency string) float64 {
	if CurrencyExponent(currency) == 0 {
		return float64(amountMinor)
	}
	return float64(amountMinor) / 100
}
