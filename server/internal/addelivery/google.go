package addelivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Google Ads offline click-conversion upload.
//
// POST https://googleads.googleapis.com/v18/customers/<CID>:uploadClickConversions
// Headers: Authorization: Bearer <access token>
//          developer-token: <approved developer token>
//          login-customer-id: <MCC id>   (only when accessed via a manager account)
//
// What is complete here vs what needs Google
//
//   complete (ours) : the request shape, GAQL spend query, OAuth flow, refresh
//                     handling, gclid/wbraid/gbraid capture and selection, conversion
//                     mapping, error classification, retries, the test path.
//   needs Google    : a developer token, approved by Google per-application. Also an
//                     OAuth client, which is self-serve in Cloud Console.
//
// The gate is one explicit check at the top of Send. Until the token is configured,
// a Google destination fails with a message naming exactly what is missing instead of
// producing an opaque 401 from Google. That is deliberate: "we are waiting on
// Google's approval" and "this is broken" must not look the same.
//
// Why Google is structurally different from Meta/TikTok. Google identifies an
// offline conversion only by its own click id: gclid, or wbraid/gbraid under
// consent mode. There is no hashed-email fallback for click conversions. So a
// conversion whose originating click carried no Google click id can never be uploaded,
// no matter what else we know about the customer. That is not a bug to work around;
// it is Google's model. It is reported as a skip with a plain-language reason rather
// than retried, and it is why ad-click-id capture (migration 063) had to land first.
//
// DEDUP. Google deduplicates on (conversion action, gclid, conversion date-time), and
// additionally honours order_id. The TRIMS event id is sent as order_id so a retry is
// collapsed on their side exactly as with the other platforms.

const googleAdsVersion = "v18"

var googleClient = &http.Client{Timeout: 20 * time.Second}

// GoogleSender implements Sender for Google Ads.
type GoogleSender struct{}

func (GoogleSender) Platform() string { return PlatformGoogle }

func (GoogleSender) Send(ctx context.Context, dest Destination, ev ConversionEvent) error {
	return googleUpload(ctx, dest, ev, false)
}

// googleUpload performs the upload. validateOnly drives the "test connection" path:
// Google checks the request end to end and reports what it would have done without
// recording a conversion, which is the closest thing Google offers to a test event.
func googleUpload(ctx context.Context, dest Destination, ev ConversionEvent, validateOnly bool) error {
	// The external-approval gate
	devToken := GoogleDeveloperToken()
	if devToken == "" {
		return Permanent(fmt.Errorf(
			"google ads: server has no approved developer token configured (GOOGLE_ADS_DEVELOPER_TOKEN); " +
				"the connector is built and will work once Google approves it"))
	}
	if strings.TrimSpace(dest.AccessToken) == "" {
		return Permanent(fmt.Errorf("google ads: destination %s is not connected; reconnect it", dest.ID))
	}
	customerID := normalizeGoogleCustomerID(dest.AdAccountID)
	if customerID == "" {
		return Permanent(fmt.Errorf("google ads: destination %s has no customer ID", dest.ID))
	}
	if strings.TrimSpace(dest.AccountID) == "" {
		return Permanent(fmt.Errorf("google ads: destination %s has no conversion action ID", dest.ID))
	}

	// The click-id requirement
	//
	// Skipped, not failed: there is nothing wrong with the destination or the
	// conversion, Google cannot accept it. Returning a permanent error keeps
	// it out of the retry queue and puts a readable reason in the delivery log.
	clickID, kind := ev.GCLID, ev.GCLIDKind
	if clickID == "" {
		return Permanent(fmt.Errorf(
			"google ads: conversion %s cannot be uploaded because the original click carried no Google click ID "+
				"(gclid). Google requires one for offline conversions; this click did not come from a Google ad, "+
				"or the ad's auto-tagging is off", ev.EventID))
	}

	when := ev.OccurredAt
	if when.IsZero() {
		when = time.Now()
	}

	conversion := map[string]any{
		"conversionAction": fmt.Sprintf("customers/%s/conversionActions/%s",
			customerID, strings.TrimSpace(dest.AccountID)),
		// Google requires this exact format including a UTC offset.
		"conversionDateTime": when.Format("2006-01-02 15:04:05-07:00"),
		// Sent as the dedup key alongside Google's own (action, gclid, time) rule.
		"orderId": ev.EventID,
	}
	switch kind {
	case "wbraid":
		conversion["wbraid"] = clickID
	case "gbraid":
		conversion["gbraid"] = clickID
	default:
		conversion["gclid"] = clickID
	}
	if ev.EventType == EventTypeSale && ev.AmountMinor > 0 {
		conversion["conversionValue"] = float64(ev.AmountMinor) / 100.0
		conversion["currencyCode"] = strings.ToUpper(currencyOrUSD(ev.Currency))
	}
	// Enhanced conversions: a hashed email raises match confidence even when the
	// gclid is present, and is what lets Google recover a conversion whose gclid has
	// aged out. Optional, so it is only added when we have one.
	if h := hashEmail(ev.Email); h != "" {
		conversion["userIdentifiers"] = []any{
			map[string]any{"hashedEmail": h},
		}
	}

	body := map[string]any{
		"conversions": []any{conversion},
		// partialFailure is required by Google when uploading more than one
		// conversion, and harmless for one. With it set, a rejected row comes back in
		// partialFailureError instead of failing the whole request, which is what
		// lets a single bad conversion be classified without hiding a real outage.
		"partialFailure": true,
		"validateOnly":   validateOnly,
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return Permanent(fmt.Errorf("google ads: marshal: %w", err))
	}

	endpoint := fmt.Sprintf("https://googleads.googleapis.com/%s/customers/%s:uploadClickConversions",
		googleAdsVersion, customerID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("google ads: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+dest.AccessToken)
	req.Header.Set("developer-token", devToken)
	if mcc := normalizeGoogleCustomerID(dest.LoginCustomerID); mcc != "" {
		req.Header.Set("login-customer-id", mcc)
	}

	resp, err := googleClient.Do(req)
	if err != nil {
		return fmt.Errorf("google ads: request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	return classifyGoogleResponse(resp.StatusCode, raw)
}

// googleUploadResponse covers both the success shape and partial failure.
type googleUploadResponse struct {
	Results []struct {
		GclidDateTimePair map[string]any `json:"gclidDateTimePair,omitempty"`
	} `json:"results"`
	PartialFailureError *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"partialFailureError,omitempty"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Status  string `json:"status"`
	} `json:"error,omitempty"`
}

// classifyGoogleResponse decides delivered / retry / dead-letter.
//
// Isolated and unit-tested because Google has three ways to report a failure and only
// one of them is an HTTP status:
//
//  1. HTTP 4xx/5xx with an `error` object      -> ordinary failure
//  2. HTTP 200 with `partialFailureError`      -> this conversion was rejected while
//     the request itself succeeded
//  3. HTTP 200 with an empty `results` array   -> nothing was accepted
//
// Case 2 is the hard one: it is an HTTP 200, so a status-only check would report success
// for a conversion Google threw away.
func classifyGoogleResponse(status int, raw []byte) error {
	var parsed googleUploadResponse
	_ = json.Unmarshal(raw, &parsed)

	// Transport / auth level first.
	switch {
	case status == 401 || status == 403:
		msg := snippet(raw)
		if parsed.Error != nil {
			msg = parsed.Error.Message
		}
		return Permanent(fmt.Errorf("google ads: auth rejected (%d): %s, reconnect this destination", status, msg))
	case status == 429 || status >= 500:
		return fmt.Errorf("google ads: retryable http %d: %s", status, snippet(raw))
	case status >= 400:
		msg := snippet(raw)
		if parsed.Error != nil {
			msg = parsed.Error.Message
		}
		return Permanent(fmt.Errorf("google ads: rejected (%d): %s", status, msg))
	}

	// HTTP 200 but the conversion itself was refused.
	if parsed.PartialFailureError != nil && strings.TrimSpace(parsed.PartialFailureError.Message) != "" {
		return Permanent(fmt.Errorf("google ads: conversion rejected: %s", parsed.PartialFailureError.Message))
	}
	// HTTP 200 with nothing accepted. Treated as transient: an empty results array
	// with no stated error is undefined behaviour rather than a documented rejection,
	// and retrying costs one request while dead-lettering costs a conversion.
	if len(parsed.Results) == 0 {
		return fmt.Errorf("google ads: no conversions accepted and no error reported: %s", snippet(raw))
	}
	return nil
}

// normalizeGoogleCustomerID strips the dashes Google displays in account numbers.
//
// The UI shows 123-456-7890 and the API requires 1234567890. Users copy what they
// see, so accepting both is the difference between a working connection and a 404
// that reads like a permissions problem.
func normalizeGoogleCustomerID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range id {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
