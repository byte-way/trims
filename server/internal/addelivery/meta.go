package addelivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Meta Conversions API.
//
// Sends a server-side conversion to a Meta pixel/dataset. This is the real thing,
// and it works with a token the business generates in its own Events Manager
// (System User token or the dataset's Conversions API token): no OAuth app review,
// because a business reporting its own conversions to its own pixel is not the
// third-party case review governs.
//
// Reference: Meta Conversions API, POST to
//   https://graph.facebook.com/v19.0/<PIXEL_ID>/events?access_token=<TOKEN>
// with { data: [event], test_event_code?: "..." }.
//
// DEDUP. event_id is sent as the event's `event_id`, and Meta deduplicates a
// server event against a browser Pixel event (and against a retried server event)
// on the (event_name, event_id) pair. So retrying a delivery is safe, and if the
// customer also runs the browser pixel, the two are collapsed rather than
// double-counted.
//
// PII. Meta requires user identifiers to be SHA-256 hashed (lowercased, trimmed).
// Hashing happens here, at the boundary: the raw email never goes to Meta, only
// its hash. IP and user-agent are sent unhashed, as Meta specifies, and are the
// visitor's, captured at click time.

const metaGraphVersion = "v19.0"

// metaClient is shared, with a timeout: a hung ad-platform connection must not tie
// up a worker slot indefinitely. Retries handle a timeout as a transient failure.
var metaClient = &http.Client{Timeout: 15 * time.Second}

// MetaSender implements Sender for Meta's Conversions API.
type MetaSender struct{}

func (MetaSender) Platform() string { return PlatformMeta }

func (MetaSender) Send(ctx context.Context, dest Destination, ev ConversionEvent) error {
	if strings.TrimSpace(dest.AccessToken) == "" {
		// No token means the destination was never fully configured. Permanent:
		// retrying changes nothing until the user pastes a token, and when they do
		// they can re-enable, which re-queues.
		return Permanent(fmt.Errorf("meta: destination %s has no access token", dest.ID))
	}
	if strings.TrimSpace(dest.AccountID) == "" {
		return Permanent(fmt.Errorf("meta: destination %s has no pixel id", dest.ID))
	}

	user := map[string]any{}
	if h := hashEmail(ev.Email); h != "" {
		// Meta expects arrays for user data fields.
		user["em"] = []string{h}
	}
	if ev.ClientIP != "" {
		user["client_ip_address"] = ev.ClientIP
	}
	if ev.UserAgent != "" {
		user["client_user_agent"] = ev.UserAgent
	}
	if ev.FBP != "" {
		user["fbp"] = ev.FBP
	}
	if ev.FBC != "" {
		user["fbc"] = ev.FBC
	}
	if len(user) == 0 {
		// Meta rejects an event with no user-matching data. This is a permanent
		// failure for this event, there is nothing to retry with, so dead-letter
		// rather than loop. It surfaces in the delivery log so the user can see that
		// conversions without an email or captured cookies cannot be forwarded.
		return Permanent(fmt.Errorf("meta: event %s has no user-matching data (needs email, ip, or fbp/fbc)", ev.EventID))
	}

	when := ev.OccurredAt
	if when.IsZero() {
		when = time.Now()
	}
	event := map[string]any{
		"event_name":    ev.EventName,
		"event_time":    when.Unix(),
		"event_id":      ev.EventID, // dedup key
		"action_source": "website",
		"user_data":     user,
	}
	if ev.EventType == "sale" && ev.AmountMinor > 0 {
		event["custom_data"] = map[string]any{
			"value":    float64(ev.AmountMinor) / 100.0,
			"currency": strings.ToUpper(currencyOrUSD(ev.Currency)),
		}
	}

	body := map[string]any{"data": []any{event}}
	if strings.TrimSpace(dest.TestCode) != "" {
		// Routes the event to Events Manager's Test Events tab instead of live
		// reporting, so a user can confirm delivery before trusting it.
		body["test_event_code"] = dest.TestCode
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return Permanent(fmt.Errorf("meta: marshal: %w", err))
	}

	// The pixel id is user input: escape it so it stays one path segment.
	endpoint := fmt.Sprintf("https://graph.facebook.com/%s/%s/events?access_token=%s",
		metaGraphVersion, url.PathEscape(dest.AccountID), url.QueryEscape(dest.AccessToken))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("meta: build request: %w", withoutRequestURL(err))
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := metaClient.Do(req)
	if err != nil {
		// Network error / timeout: transient, retry.
		return fmt.Errorf("meta: request: %w", withoutRequestURL(err))
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		// Bad or revoked token / insufficient permission: will fail identically until
		// the user fixes it. Dead-letter rather than retry.
		return Permanent(fmt.Errorf("meta: auth rejected (%d): %s", resp.StatusCode, snippet(respBody)))
	case resp.StatusCode == 400:
		// Malformed payload or unknown pixel. Also permanent for this event.
		return Permanent(fmt.Errorf("meta: rejected (400): %s", snippet(respBody)))
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		// Rate limited or Meta-side error: transient, retry with backoff.
		return fmt.Errorf("meta: retryable (%d): %s", resp.StatusCode, snippet(respBody))
	default:
		return fmt.Errorf("meta: unexpected (%d): %s", resp.StatusCode, snippet(respBody))
	}
}

// hashEmail normalises and SHA-256 hashes an email for Meta user matching.
// Empty in, empty out: the caller omits the field entirely rather than sending a
// hash of "".
func hashEmail(email string) string {
	e := strings.ToLower(strings.TrimSpace(email))
	if e == "" || !strings.Contains(e, "@") {
		return ""
	}
	sum := sha256.Sum256([]byte(e))
	return hex.EncodeToString(sum[:])
}

func currencyOrUSD(c string) string {
	if strings.TrimSpace(c) == "" {
		return "usd"
	}
	return c
}

// withoutRequestURL strips the request URL from a *url.Error.
//
// The Graph API token travels in the query string, and (*url.Error).Error()
// prints the whole URL: net/http removes only a userinfo password, not query
// parameters. Without this, any DNS failure, reset or TLS error would put the
// live token into last_error / last_response (readable by every workspace
// member), the /test response and the server log. The wrapped cause is kept, so
// timeouts still read as timeouts.
func withoutRequestURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s graph.facebook.com: %w", ue.Op, ue.Err)
	}
	return err
}

// snippet trims a platform response for storage in the delivery log. Bounded so a
// verbose error body cannot bloat the row, and it never contains the token (the
// token is only ever in the URL query, never echoed by Meta in the body).
func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		// Valid UTF-8, or the stored error is rejected by Postgres (see trim).
		return strings.ToValidUTF8(s[:500], "")
	}
	return s
}
