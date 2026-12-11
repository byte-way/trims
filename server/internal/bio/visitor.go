package bio

import "strings"

// Visitor context: the two facts about a visitor that change what a bio page
// contains, their country and their A/B bucket.
//
// Both are computed once, in the Go redirect handler, because it is the only hop
// that sees the real visitor. They reach the render route as query parameters,
// not headers, so they are part of the frontend's 60-second fetch cache key.
// Otherwise every visitor in that window would get the first one's country and
// variant. The cache holds at most (countries seen) x 10 copies of a page, which
// is why Bucket is a decile.

// VisitorContext is what the serving path knows about who is looking.
type VisitorContext struct {
	// Country is an uppercase ISO 3166-1 alpha-2 code, or "" when unknown. Unknown is
	// normal (private ranges, no GeoIP database, VPNs), so every country-dependent
	// block needs a fallback.
	Country string

	// Bucket is a stable per-visitor decile, 0-9. It is part of the page's cache key,
	// so ten buckets keep the number of cached copies small. It limits A/B splits to
	// multiples of 10%, which covers the 50/50 and 70/30 splits people run.
	Bucket int
}

// BucketCount is the number of A/B buckets a visitor can fall into.
const BucketCount = 10

// clampBucket keeps an out-of-range bucket from reaching a URL or a database column.
func clampBucket(b int) int {
	if b < 0 || b >= BucketCount {
		return 0
	}
	return b
}

// SplitGranularity is the percentage step an A/B split must be a multiple of. It
// is derived from BucketCount so the validator and the assignment always agree.
const SplitGranularity = 100 / BucketCount

// NormalizeCountry cleans a country code from a header or a query parameter, and
// returns "" for anything that is not two ASCII letters. Cloudflare's "XX"
// (unknown) and "T1" (Tor) pass through, because a rule for "T1" is deliberate.
func NormalizeCountry(raw string) string {
	s := strings.ToUpper(strings.TrimSpace(raw))
	if len(s) != 2 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return ""
		}
	}
	return s
}

// BucketFromVisitorHash maps a salted visitor hash to a stable decile.
//
// A hash keeps the same visitor on the same variant from the first byte of HTML,
// with no cookie, no consent banner and no flash of the other variant. It is the
// salted digest the click pipeline already computes, so it adds no new identifier.
// An empty hash, usually from a misconfigured proxy, returns bucket 0: stable, and
// visible in the results as a test with all its traffic on one side.
func BucketFromVisitorHash(hash string) int {
	h := strings.TrimSpace(hash)
	if h == "" {
		return 0
	}
	// Sum the bytes of the hex digest rather than parsing it: the digest is uniform,
	// and a sum cannot overflow or fail on a short or non-hex string.
	var sum uint32
	for i := 0; i < len(h); i++ {
		sum = sum*31 + uint32(h[i])
	}
	return int(sum % BucketCount)
}

// VariantForBucket reports which side of a split a bucket falls on: 0 for A, 1 for
// B. splitPercent is A's share. A split of 0 or 100 puts everyone on one side,
// which pauses a test without losing its history.
func VariantForBucket(bucket, splitPercent int) int {
	if splitPercent >= 100 {
		return 0
	}
	if splitPercent <= 0 {
		return 1
	}
	if bucket < 0 {
		bucket = 0
	}
	// Integer division, so a 30% split gives buckets 0-2 to A. Every bucket is the same
	// size, so the realised split is exactly the requested one for any multiple of ten.
	if bucket < (splitPercent*BucketCount)/100 {
		return 0
	}
	return 1
}
