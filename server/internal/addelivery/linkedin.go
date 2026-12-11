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

// LinkedIn Conversions API.
//
// POST https://api.linkedin.com/rest/conversionEvents
// Headers: Authorization: Bearer <access token>
//          LinkedIn-Version: <YYYYMM>
//          X-Restli-Protocol-Version: 2.0.0
//
// What is complete here vs what needs LinkedIn
//
//   complete (ours) : request shape, conversion rule mapping, OAuth flow, refresh,
//                     error classification, retries, spend reporting query.
//   needs LinkedIn  : an app granted r_ads_conversions and w_conversions. LinkedIn
//                     reviews these; they are not self-serve.
//
// Gated exactly like Google: one explicit check that reports what is missing, so
// "waiting on LinkedIn" never looks like "broken".
//
// Two LinkedIn-specific shapes worth knowing about, both easy to get wrong:
//
//  1. conversionHappenedAt is unix milliseconds, not seconds. Sending seconds is
//     accepted by the API and attributes every conversion to January 1970,
//     which then quietly fails to attribute to any campaign.
//  2. The amount in conversionValue is a decimal string ("19.99"), not a number.
//     A float is rejected with a type error.
//
// No test mode. LinkedIn has no test-event facility, so Capability.TestEvents is
// false for it and the UI does not offer a test button that could not work. The
// connection itself is still verifiable, because a bad token fails immediately.
//
// DEDUP. LinkedIn does not expose an explicit idempotency key on this endpoint. It
// deduplicates on (conversion, user, conversionHappenedAt), so sending the same
// conversion twice with the same timestamp collapses. Our event id still guards the
// TRIMS side via the unique index on ad_event_deliveries.

const (
	linkedInConversionsURL = "https://api.linkedin.com/rest/conversionEvents"
	// LinkedIn requires an explicit API version header in YYYYMM form and rejects
	// requests without one.
	linkedInVersion = "202411"
)

var linkedInClient = &http.Client{Timeout: 20 * time.Second}

// LinkedInSender implements Sender for LinkedIn's Conversions API.
type LinkedInSender struct{}

func (LinkedInSender) Platform() string { return PlatformLinkedIn }

func (LinkedInSender) Send(ctx context.Context, dest Destination, ev ConversionEvent) error {
	// The external-approval gate
	if ok, reason := OAuthConfigured(PlatformLinkedIn); !ok {
		return Permanent(fmt.Errorf(
			"linkedin: %s; the connector is built and will work once LinkedIn approves the "+
				"r_ads_conversions and w_conversions permissions", reason))
	}
	if strings.TrimSpace(dest.AccessToken) == "" {
		return Permanent(fmt.Errorf("linkedin: destination %s is not connected; reconnect it", dest.ID))
	}
	rule := strings.TrimSpace(dest.AccountID)
	if rule == "" {
		return Permanent(fmt.Errorf("linkedin: destination %s has no conversion rule ID", dest.ID))
	}

	// User matching. LinkedIn accepts a SHA-256 hashed email and/or its own
	// first-party ad id (li_fat_id). At least one is required.
	var userIDs []any
	if h := hashEmail(ev.Email); h != "" {
		userIDs = append(userIDs, map[string]any{
			"idType":  "SHA256_EMAIL",
			"idValue": h,
		})
	}
	if ev.LiFatID != "" {
		userIDs = append(userIDs, map[string]any{
			"idType":  "LINKEDIN_FIRST_PARTY_ADS_TRACKING_UUID",
			"idValue": ev.LiFatID,
		})
	}
	if len(userIDs) == 0 {
		return Permanent(fmt.Errorf(
			"linkedin: conversion %s has no user identifier (needs an email address or a LinkedIn click ID)", ev.EventID))
	}

	when := ev.OccurredAt
	if when.IsZero() {
		when = time.Now()
	}

	event := map[string]any{
		"conversion": fmt.Sprintf("urn:lla:llaPartnerConversion:%s", rule),
		// Milliseconds. See the note above; seconds here breaks attribution.
		"conversionHappenedAt": when.UnixMilli(),
		"user": map[string]any{
			"userIds": userIDs,
		},
	}
	if ev.EventType == EventTypeSale && ev.AmountMinor > 0 {
		event["conversionValue"] = map[string]any{
			"currencyCode": strings.ToUpper(currencyOrUSD(ev.Currency)),
			// A decimal string, not a number. A float is rejected.
			"amount": fmt.Sprintf("%.2f", float64(ev.AmountMinor)/100.0),
		}
	}

	payload, err := json.Marshal(event)
	if err != nil {
		return Permanent(fmt.Errorf("linkedin: marshal: %w", err))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, linkedInConversionsURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("linkedin: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+dest.AccessToken)
	req.Header.Set("LinkedIn-Version", linkedInVersion)
	req.Header.Set("X-Restli-Protocol-Version", "2.0.0")

	resp, err := linkedInClient.Do(req)
	if err != nil {
		return fmt.Errorf("linkedin: request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))

	return classifyLinkedInResponse(resp.StatusCode, raw)
}

// classifyLinkedInResponse maps a response to delivered / retry / dead-letter.
//
// LinkedIn answers a successful conversion with 201 Created (and sometimes 200), so
// checking for 200 alone would treat every success as an unexpected status.
func classifyLinkedInResponse(status int, raw []byte) error {
	switch {
	case status == 200 || status == 201 || status == 202:
		return nil
	case status == 401:
		return Permanent(fmt.Errorf("linkedin: token rejected (401): %s, reconnect this destination", snippet(raw)))
	case status == 403:
		// Usually a missing scope rather than a bad token, which is a different fix.
		return Permanent(fmt.Errorf("linkedin: permission denied (403): %s, the app may be missing "+
			"the w_conversions permission", snippet(raw)))
	case status == 429 || status >= 500:
		return fmt.Errorf("linkedin: retryable http %d: %s", status, snippet(raw))
	case status >= 400:
		return Permanent(fmt.Errorf("linkedin: rejected (%d): %s", status, snippet(raw)))
	default:
		return fmt.Errorf("linkedin: unexpected http %d: %s", status, snippet(raw))
	}
}
