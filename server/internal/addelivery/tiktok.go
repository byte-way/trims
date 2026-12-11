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

// TikTok Events API (v1.3).
//
// POST https://business-api.tiktok.com/open_api/v1.3/event/track/
// Header: Access-Token: <token>
//
// Like Meta, this works with a token the business generates in its own Events
// Manager for its own pixel, so it needs no app review.
//
// The important difference from Meta: TikTok returns HTTP 200 for failed requests.
// The real outcome is in the response body's `code` field, where 0 means success and
// anything else is an error. A sender that checked only the status code would mark
// every rejected event as delivered, and the customer would see a green dashboard
// while TikTok received nothing. So the body is always parsed and `code` is
// authoritative; the HTTP status is only a fallback for transport-level failures.
//
// Deduplication: event_id is sent as the event's `event_id`, and TikTok deduplicates
// on (event, event_id), the same contract as Meta. Retries are safe, and a browser
// pixel event for the same conversion collapses with the server one.
//
// Personal data: TikTok requires email and phone to be SHA-256 hashed (lowercased,
// trimmed). Hashing happens here at the boundary; the raw email never leaves the
// process.

const tiktokEventsURL = "https://business-api.tiktok.com/open_api/v1.3/event/track/"

var tiktokClient = &http.Client{Timeout: 15 * time.Second}

// TikTokSender implements Sender for TikTok's Events API.
type TikTokSender struct{}

func (TikTokSender) Platform() string { return PlatformTikTok }

// tiktokResponse is the envelope every Events API call returns.
type tiktokResponse struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (TikTokSender) Send(ctx context.Context, dest Destination, ev ConversionEvent) error {
	if strings.TrimSpace(dest.AccessToken) == "" {
		return Permanent(fmt.Errorf("tiktok: destination %s has no access token", dest.ID))
	}
	if strings.TrimSpace(dest.AccountID) == "" {
		return Permanent(fmt.Errorf("tiktok: destination %s has no pixel code", dest.ID))
	}

	// User-matching block. TikTok wants hashed email/phone plus raw ip/user-agent,
	// and ttclid when the click came from a TikTok ad.
	user := map[string]any{}
	if h := hashEmail(ev.Email); h != "" {
		user["email"] = h
	}
	if ev.ClientIP != "" {
		user["ip"] = ev.ClientIP
	}
	if ev.UserAgent != "" {
		user["user_agent"] = ev.UserAgent
	}
	if ev.TTCLID != "" {
		user["ttclid"] = ev.TTCLID
	}
	if len(user) == 0 {
		// Nothing to match on. Permanent for this event: no retry can add an
		// identifier that was never captured.
		return Permanent(fmt.Errorf("tiktok: event %s has no user-matching data (needs email, ip, or ttclid)", ev.EventID))
	}

	when := ev.OccurredAt
	if when.IsZero() {
		when = time.Now()
	}

	props := map[string]any{}
	if ev.EventType == EventTypeSale && ev.AmountMinor > 0 {
		props["value"] = float64(ev.AmountMinor) / 100.0
		props["currency"] = strings.ToUpper(currencyOrUSD(ev.Currency))
	}

	event := map[string]any{
		"event":      ev.EventName,
		"event_time": when.Unix(),
		"event_id":   ev.EventID,
		"user":       user,
	}
	if len(props) > 0 {
		event["properties"] = props
	}
	if ev.PageURL != "" {
		// TikTok wants the page context under `page`, and rejects a malformed url.
		event["page"] = map[string]any{"url": ev.PageURL}
	}

	body := map[string]any{
		"event_source":    "web",
		"event_source_id": dest.AccountID,
		"data":            []any{event},
	}
	if tc := strings.TrimSpace(dest.TestCode); tc != "" {
		body["test_event_code"] = tc
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return Permanent(fmt.Errorf("tiktok: marshal: %w", err))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tiktokEventsURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("tiktok: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	// The token goes in a header, not the query string, so it never lands in an
	// intermediary's access log.
	req.Header.Set("Access-Token", dest.AccessToken)

	resp, err := tiktokClient.Do(req)
	if err != nil {
		return fmt.Errorf("tiktok: request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))

	// Transport-level failures first: these never carry a usable body.
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return fmt.Errorf("tiktok: retryable http %d: %s", resp.StatusCode, snippet(raw))
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return Permanent(fmt.Errorf("tiktok: auth rejected (%d): %s", resp.StatusCode, snippet(raw)))
	}

	var parsed tiktokResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		// A 2xx we cannot parse is not treated as success: that is the exact
		// failure mode this file guards against. Transient, so it retries: a
		// truncated body is usually a transport hiccup.
		return fmt.Errorf("tiktok: unparseable response (http %d): %s", resp.StatusCode, snippet(raw))
	}
	return classifyTikTokCode(parsed.Code, parsed.Message)
}

// classifyTikTokCode turns TikTok's business-logic response code into nil, a
// retryable error, or a permanent one.
//
// Split out and unit-tested because it is the whole correctness story of this sender:
// getting it wrong in the "success" direction means reporting nothing, and
// getting it wrong in the "permanent" direction means burning a real conversion on a
// failure that would have cleared itself.
//
// Code families (TikTok's Marketing API convention):
//
//	0                  -> accepted
//	40001-40199        -> bad request / bad params / bad auth. Permanent: the same
//	                      payload will be rejected identically forever.
//	40100, 40101, 40105-> token invalid/expired/missing permission. Permanent, and
//	                      surfaced so the UI can tell the user to reconnect.
//	41xxx              -> rate limiting / quota. Transient.
//	50000+             -> TikTok-side error. Transient.
//	anything else      -> transient, because an unknown code is more likely a new
//	                      server-side condition than a permanent rejection of this
//	                      specific event, and retrying costs a request while
//	                      dead-lettering costs a conversion.
func classifyTikTokCode(code int, message string) error {
	if code == 0 {
		return nil
	}
	err := fmt.Errorf("tiktok: code %d: %s", code, strings.TrimSpace(message))
	switch {
	case code >= 40100 && code <= 40199:
		// Auth family. Permanent until the user reconnects.
		return Permanent(err)
	case code >= 40000 && code < 40100:
		// Parameter / validation family.
		return Permanent(err)
	case code >= 41000 && code < 42000:
		// Rate limit / quota. Retry with backoff.
		return err
	case code >= 50000:
		// Server side. Retry.
		return err
	default:
		return err
	}
}
