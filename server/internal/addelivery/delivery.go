// Package addelivery sends recorded conversions to ad platforms (Meta CAPI, TikTok
// Events API and others) and records every attempt, so failures can be retried
// and inspected.
//
//   - At least once, deduplicated by the platform. Every event carries the
//     event_id used for conversion idempotency, which Meta and TikTok also dedupe
//     on, so the worker can retry without inflating conversion counts.
//   - Deliveries are rows in ad_event_deliveries, so a restart never drops a
//     retry.
//   - Recording a conversion only enqueues a row; the worker does the network
//     I/O, so a slow ad platform never slows the customer's checkout.
//   - The token is used only in the HTTP call, and is never logged or stored
//     with a response.
package addelivery

import (
	"context"
	"time"
)

// Platform identifiers, matching the CHECK constraint in migration 060.
const (
	PlatformMeta     = "meta"
	PlatformTikTok   = "tiktok"
	PlatformGoogle   = "google"
	PlatformLinkedIn = "linkedin"
)

// Conversion event types. Declared here because internal/conversions imports this
// package, so importing back would be a cycle. The values must match
// conversions.EventTypeLead and EventTypeSale.
const (
	EventTypeLead = "lead"
	EventTypeSale = "sale"
)

// Delivery statuses written to ad_event_deliveries.status.
const (
	StatusPending   = "pending"
	StatusDelivered = "delivered"
	StatusFailed    = "failed"
	StatusDead      = "dead"
	StatusSkipped   = "skipped"
)

// maxAttempts is the retry ceiling before a delivery is dead-lettered. Six attempts
// over the backoff schedule span about a day, enough for a normal platform outage.
const maxAttempts = 6

// ConversionEvent is the platform-neutral shape of one conversion to deliver.
// Each Destination transforms this into its platform's wire format.
type ConversionEvent struct {
	// EventID is the idempotency key, sent to the platform as its dedup id.
	EventID   string
	EventType string // "lead" | "sale"
	// EventName is the platform event, already mapped (e.g. "Purchase", "Lead").
	EventName  string
	OccurredAt time.Time

	// Money, for sale events. Zero for leads. Minor units + currency.
	AmountMinor int64
	Currency    string

	// User-matching signals, all optional. They are sent in the clear between our own
	// packages and hashed by the sender where the platform requires it (Meta and
	// TikTok want SHA-256 of the normalised email).
	Email string
	// ClientIP and UserAgent materially improve match quality for CAPI, and are the
	// visitor's, captured at click time, not the server's.
	ClientIP  string
	UserAgent string
	// ClickID is the visitor's tr_id, which some platforms accept as a match key.
	ClickID string
	// FBP/FBC are Meta's browser cookies (_fbp/_fbc) when the tracking script could
	// capture them; they are the strongest CAPI match signal when present.
	FBP string
	FBC string

	// The ad platforms' own click ids, captured at click time (see
	// analytics.ParseAdClickIDs). Each sender sends only its own platform's id.
	//
	// GCLID holds the value and GCLIDKind says whether it is a gclid, wbraid or
	// gbraid, because Google rejects a payload that carries more than one.
	GCLID     string
	GCLIDKind string
	TTCLID    string
	LiFatID   string

	// PageURL is the page the conversion happened on, when known. Optional for every
	// platform, but improves TikTok and Meta match quality.
	PageURL string
}

// Destination is one connected ad-platform account, resolved with its decrypted
// token, ready to transform and send.
type Destination struct {
	ID          string
	WorkspaceID string
	Platform    string
	Name        string
	AccountID   string
	AccessToken string // decrypted; never logged
	TestCode    string
	Enabled     bool

	// AdAccountID is the account spend is pulled from. A different object from
	// AccountID on every platform: Meta's pixel vs ad account, Google's conversion
	// action vs customer id, TikTok's pixel code vs advertiser id.
	AdAccountID string
	// LoginCustomerID is Google's manager (MCC) account, sent as the
	// login-customer-id header when a customer account is accessed through one.
	LoginCustomerID string

	// OAuth credentials (Google, LinkedIn). RefreshToken is the durable credential,
	// and AccessToken above is a cache of about an hour. A nil TokenExpiresAt means
	// the token does not expire (Meta, TikTok).
	RefreshToken   string // decrypted; never logged
	TokenExpiresAt *time.Time
	OAuthScopes    string
}

// NeedsRefresh reports whether the cached access token must be renewed before
// use. The one-minute margin keeps a token that expires mid-request from looking
// like a permanent auth failure.
func (d Destination) NeedsRefresh() bool {
	if d.RefreshToken == "" || d.TokenExpiresAt == nil {
		return false
	}
	return time.Now().Add(time.Minute).After(*d.TokenExpiresAt)
}

// Sender turns a ConversionEvent into a platform API call, one implementation per
// platform, so the worker, retries, dedup and the delivery log are shared.
type Sender interface {
	// Platform returns the identifier this sender handles.
	Platform() string
	// Send delivers one event. It returns:
	//   nil            -> the platform accepted the event
	//   retryable err  -> a transient failure (5xx, timeout, rate limit); the worker
	//                     will back off and retry
	//   permanent err  -> a request the platform will never accept (bad token, bad
	//                     pixel id, malformed); the worker dead-letters immediately
	//                     rather than retrying a call that cannot succeed
	// The distinction is carried by IsPermanent(err).
	Send(ctx context.Context, dest Destination, ev ConversionEvent) error
}

// permanentError marks a failure the worker must not retry.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent wraps an error to signal the worker should dead-letter rather than
// retry. Used for 4xx responses that will fail identically forever: an invalid
// token, an unknown pixel id, a rejected payload.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err: err}
}

// IsPermanent reports whether an error should skip retries.
func IsPermanent(err error) bool {
	for err != nil {
		if _, ok := err.(permanentError); ok {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// backoff returns the delay before the next attempt: 1m, 5m, 15m, 1h, 6h, then
// capped. The caller adds jitter so a recovered outage does not retry everything
// at once.
func backoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return time.Minute
	case attempt == 2:
		return 5 * time.Minute
	case attempt == 3:
		return 15 * time.Minute
	case attempt == 4:
		return time.Hour
	default:
		return 6 * time.Hour
	}
}
