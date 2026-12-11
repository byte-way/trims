package analytics

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// Click IDs, which tie customers, leads and sales to the links that produced
// them.
//
// Each click gets its id before the redirect is sent. The id travels on the
// request context, is written explicitly in the CopyFrom column list, and is
// handed to the destination as a query parameter. A Postgres DEFAULT cannot do
// this, because clicks are written later in batches.
//
// The stored value is the analytics_events.id UUID; the wire form is its 16
// bytes in unpadded base64url, 22 characters instead of 36:
//
//	stored : 550e8400-e29b-41d4-a716-446655440000
//	on wire: VQ6EAOKbQdSnFkRmVUQAAA
//
// DecodeClickID accepts either form.

// ClickIDParam is the query parameter appended to destination URLs: short,
// namespaced, and distinct from the ids ad platforms append (gclid, fbclid,
// ttclid, msclkid, li_fat_id).
const ClickIDParam = "tr_id"

// NewClickID mints an identifier for one click. uuid.New panics only if
// crypto/rand fails, which nothing could recover from anyway.
func NewClickID() uuid.UUID {
	return uuid.New()
}

// clickIDOrNew returns id, or a fresh one when id is unset. CopyFrom writes a
// fixed column list for the whole batch, so a row cannot fall back to the column
// DEFAULT.
func clickIDOrNew(id uuid.UUID) uuid.UUID {
	if id == uuid.Nil {
		return uuid.New()
	}
	return id
}

// EncodeClickID renders a click id in its 22-character wire form.
func EncodeClickID(id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString(id[:])
}

// DecodeClickID parses either wire form back into a UUID, tolerating surrounding
// whitespace. It returns ok=false rather than an error, because every caller
// treats a bad id the same way: the conversion is unattributed.
func DecodeClickID(s string) (uuid.UUID, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return uuid.Nil, false
	}
	if len(s) == 22 {
		raw, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil || len(raw) != 16 {
			return uuid.Nil, false
		}
		var id uuid.UUID
		copy(id[:], raw)
		if id == uuid.Nil {
			return uuid.Nil, false
		}
		return id, true
	}
	id, err := uuid.Parse(s)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

// Request-scoped plumbing. The click id travels on the request context, like
// Channel, because the redirect handler has many exit points that each enqueue a
// click, and a new argument would be easy to miss in one of them.

type clickIDCtxKey struct{}

// WithClickID attaches a minted click id to a request.
func WithClickID(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, clickIDCtxKey{}, id)
}

// ClickIDFromRequest returns the click id minted for this request, or uuid.Nil
// when none was minted (a non-redirect path, or the feature disabled).
func ClickIDFromRequest(r *http.Request) uuid.UUID {
	if r == nil {
		return uuid.Nil
	}
	if v, ok := r.Context().Value(clickIDCtxKey{}).(uuid.UUID); ok {
		return v
	}
	return uuid.Nil
}

// Destination URL decoration

// AppendClickID returns dest with the click id added as a query parameter.
//
//   - An unparseable destination is returned unchanged: a link without
//     attribution is a reporting gap, a link that stops redirecting is an outage.
//   - An existing tr_id is left alone, so chained links do not collect
//     duplicates.
//   - Fragments are kept, so #anchor destinations still work.
//   - uuid.Nil is a no-op, which leaves every destination exactly as saved.
//   - The existing query is kept byte for byte and tr_id is appended at the end;
//     url.Values.Encode would re-sort and re-escape it.
//   - Signed URLs (S3, Google Cloud Storage, CloudFront, Azure SAS and similar)
//     are left alone, because an extra parameter breaks their signature.
func AppendClickID(dest string, id uuid.UUID) string {
	if id == uuid.Nil || dest == "" {
		return dest
	}
	u, err := url.Parse(dest)
	if err != nil {
		return dest
	}
	// Only decorate web destinations. Deep links and custom schemes (mailto:,
	// tel:, myapp://) frequently reject unknown parameters outright, and a
	// mangled app-open is a worse failure than a missing attribution row.
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return dest
	}
	if rawQueryHasKey(u.RawQuery, ClickIDParam) || isSignedQuery(u.RawQuery) {
		return dest
	}
	pair := ClickIDParam + "=" + url.QueryEscape(EncodeClickID(id))
	if q := strings.TrimRight(u.RawQuery, "&"); q != "" {
		u.RawQuery = q + "&" + pair
	} else {
		u.RawQuery = pair
	}
	return u.String()
}

// signedQueryKeys are query parameter names that carry a signature over the URL.
// Matched case-insensitively.
var signedQueryKeys = map[string]bool{
	"x-amz-signature":   true, // AWS S3 / SigV4 presigned
	"x-amz-credential":  true,
	"x-goog-signature":  true, // Google Cloud Storage V4 signed
	"x-goog-credential": true,
	"signature":         true, // CloudFront signed URLs, many CDNs
	"key-pair-id":       true, // CloudFront
	"sig":               true, // Azure SAS and others
	"__token__":         true, // Akamai token auth
	"hdnts":             true, // Akamai
}

// isSignedQuery reports whether a raw query string looks like part of a signed URL.
func isSignedQuery(rawQuery string) bool {
	for _, k := range rawQueryKeys(rawQuery) {
		if signedQueryKeys[strings.ToLower(k)] {
			return true
		}
	}
	return false
}

// rawQueryHasKey reports whether key appears in rawQuery. It walks the raw string
// rather than url.Query, which discards pairs it cannot parse (a semicolon is
// enough), so it sees exactly what the destination will receive.
func rawQueryHasKey(rawQuery, key string) bool {
	for _, k := range rawQueryKeys(rawQuery) {
		if k == key {
			return true
		}
	}
	return false
}

// rawQueryKeys returns the unescaped key of every &-separated pair in rawQuery.
func rawQueryKeys(rawQuery string) []string {
	if rawQuery == "" {
		return nil
	}
	var keys []string
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			continue
		}
		k := pair
		if i := strings.IndexByte(pair, '='); i >= 0 {
			k = pair[:i]
		}
		if dk, err := url.QueryUnescape(k); err == nil {
			k = dk
		}
		keys = append(keys, k)
	}
	return keys
}
