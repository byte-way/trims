package analytics

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

// Ad-platform click identifiers.
//
// A paid ad appends its own click id to the landing URL: gclid (Google), ttclid
// (TikTok), fbclid (Meta), li_fat_id (LinkedIn), msclkid (Microsoft). For a TRIMS
// link they arrive on the short link itself, so an id is captured from the
// redirect request or lost:
//
//	https://trims.app/abc?gclid=EAIaIQob...
//
// Google's offline conversion upload requires a gclid, wbraid or gbraid, and the
// other ids raise match rates. They travel on the request context, like the click
// id and the QR channel, and are written onto the click row.
//
// The ad platform generated these ids itself, and each is only ever sent back to
// the platform that issued it.

// maxAdClickIDLen bounds a single captured value. Anyone can append a huge
// ?gclid= to a short link, and the value lands in a JSONB column on the largest
// table; real ids are well under 200 characters.
const maxAdClickIDLen = 512

// AdClickIDs holds the advertising click identifiers observed on one click. Every
// field is optional; most clicks carry none.
type AdClickIDs struct {
	// GCLID is Google Ads' click id. WBRAID and GBRAID are its consent-mode
	// counterparts, used when a gclid cannot be set: WBRAID for web-to-app journeys
	// and GBRAID for app-to-web. Google accepts exactly one of the three per
	// conversion, so all three are captured and the sender picks whichever is present.
	GCLID  string `json:"gclid,omitempty"`
	WBRAID string `json:"wbraid,omitempty"`
	GBRAID string `json:"gbraid,omitempty"`
	// TTCLID is TikTok's click id.
	TTCLID string `json:"ttclid,omitempty"`
	// FBCLID is Meta's click id, from which the `fbc` match parameter is derived.
	FBCLID string `json:"fbclid,omitempty"`
	// LiFatID is LinkedIn's first-party ad tracking id.
	LiFatID string `json:"li_fat_id,omitempty"`
	// MSCLKID is Microsoft Advertising's click id. Captured now because capture is
	// the irreversible half: there is no connector for it yet, and when there is,
	// historical clicks will already carry the id instead of starting from zero.
	MSCLKID string `json:"msclkid,omitempty"`
}

// Empty reports whether no advertising click id was present.
func (a AdClickIDs) Empty() bool {
	return a.GCLID == "" && a.WBRAID == "" && a.GBRAID == "" &&
		a.TTCLID == "" && a.FBCLID == "" && a.LiFatID == "" && a.MSCLKID == ""
}

// JSON renders the ids for storage, returning nil when there are none, so the
// column stays NULL for organic clicks.
func (a AdClickIDs) JSON() []byte {
	if a.Empty() {
		return nil
	}
	b, err := json.Marshal(a)
	if err != nil {
		return nil
	}
	return b
}

// GoogleClickID returns the single identifier Google should receive, and its
// kind. Google accepts exactly one of gclid, wbraid and gbraid; gclid wins because
// it is the most precise. It returns ("", "") for a click that did not come from
// a Google ad.
func (a AdClickIDs) GoogleClickID() (value string, kind string) {
	switch {
	case a.GCLID != "":
		return a.GCLID, "gclid"
	case a.WBRAID != "":
		return a.WBRAID, "wbraid"
	case a.GBRAID != "":
		return a.GBRAID, "gbraid"
	}
	return "", ""
}

// ParseAdClickIDs extracts advertising click ids from a request's query string.
// It runs on the redirect hot path, so it never fails: unknown parameters are
// ignored, oversized values are truncated, and a request with no query returns
// at once.
func ParseAdClickIDs(r *http.Request) AdClickIDs {
	if r == nil || r.URL == nil || r.URL.RawQuery == "" {
		return AdClickIDs{}
	}
	q := r.URL.Query()
	get := func(keys ...string) string {
		for _, k := range keys {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				if len(v) > maxAdClickIDLen {
					return v[:maxAdClickIDLen]
				}
				return v
			}
		}
		return ""
	}
	return AdClickIDs{
		GCLID:   get("gclid"),
		WBRAID:  get("wbraid"),
		GBRAID:  get("gbraid"),
		TTCLID:  get("ttclid"),
		FBCLID:  get("fbclid"),
		LiFatID: get("li_fat_id", "li_fat_id_"),
		MSCLKID: get("msclkid"),
	}
}

// Request-scoped plumbing

type adClickIDsCtxKey struct{}

// WithAdClickIDs attaches captured advertising click ids to a request context.
func WithAdClickIDs(ctx context.Context, ids AdClickIDs) context.Context {
	if ids.Empty() {
		return ctx
	}
	return context.WithValue(ctx, adClickIDsCtxKey{}, ids)
}

// AdClickIDsFromRequest returns the ids captured for this request, or the zero value.
func AdClickIDsFromRequest(r *http.Request) AdClickIDs {
	if r == nil {
		return AdClickIDs{}
	}
	if v, ok := r.Context().Value(adClickIDsCtxKey{}).(AdClickIDs); ok {
		return v
	}
	return AdClickIDs{}
}

// ParseStoredAdClickIDs reads back analytics_events.ad_click_ids for the delivery
// layer. NULL, empty or malformed JSON gives the zero value, which lowers match
// quality rather than failing the delivery.
func ParseStoredAdClickIDs(raw []byte) AdClickIDs {
	if len(raw) == 0 {
		return AdClickIDs{}
	}
	var out AdClickIDs
	if err := json.Unmarshal(raw, &out); err != nil {
		return AdClickIDs{}
	}
	return out
}
