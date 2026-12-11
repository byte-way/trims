package links

import (
	"context"
	"strings"
)

// CheckDestination validates and screens a destination URL the way the
// dashboard's link-create path does, for code outside internal/app that creates
// links directly (the Slack /trims shorten command). It returns the URL
// to store, or an error whose text can be shown to the person creating the link.
//
// The main binary replaces it at startup with the full check: SSRF and DNS
// validation, the operator's redirect allow/block lists and the malicious-URL
// scan, which need configuration that lives in internal/app. This default is
// the part available without that configuration.
var CheckDestination = func(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if err := ValidateURL(rawURL); err != nil {
		return "", err
	}
	return rawURL, nil
}
