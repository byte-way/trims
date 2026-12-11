package analytics

import (
	"context"
	"net/http"
)

// Channel values written to analytics_events.channel. The CHECK constraint in
// migration 057 accepts exactly these two, so anything else must be normalised
// before it reaches the insert.
const (
	ChannelLink = "link"
	ChannelQR   = "qr"
)

// channelCtxKey is unexported and its own type, so no other package can collide
// with it or overwrite the value.
type channelCtxKey struct{}

// WithChannel marks a request as having arrived through a particular channel.
//
// Used by the /q/ route in the redirect handler. It exists because a QR scan
// cannot be detected from the request itself: there is no referrer, and scanner
// apps hand the URL to the system browser, so the request is identical to a typed
// one. The distinction has to be created when the QR is encoded, by pointing it at
// a different path, and then carried from the route that receives it.
func WithChannel(ctx context.Context, channel string) context.Context {
	return context.WithValue(ctx, channelCtxKey{}, channel)
}

// ChannelFromRequest returns the channel a request arrived on, defaulting to
// ChannelLink.
//
// Defaulting rather than erroring is intentional: every existing redirect path
// sets nothing, and those really are link clicks. A missing value is a correct
// answer here, not a lost one.
func ChannelFromRequest(r *http.Request) string {
	if r == nil {
		return ChannelLink
	}
	if v, ok := r.Context().Value(channelCtxKey{}).(string); ok {
		return NormalizeChannel(v)
	}
	return ChannelLink
}

// NormalizeChannel maps anything unrecognised onto ChannelLink.
//
// This is the guard in front of the database CHECK constraint. Without it a typo
// or a future caller passing something else would make the whole batch INSERT fail.
// Clicks are written in batches via CopyFrom, so one bad value would discard every
// click in that batch, not just its own.
func NormalizeChannel(v string) string {
	if v == ChannelQR {
		return ChannelQR
	}
	return ChannelLink
}
