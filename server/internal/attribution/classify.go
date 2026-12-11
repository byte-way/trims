package attribution

import (
	"encoding/json"
	"net/url"
	"strings"
)

// Touch classification: effective UTMs and paid-click detection.
//
// Deterministic and pure so every branch is unit-tested. Inputs come from one click
// row joined to its link and the link's primary campaign.

// touchInputs is everything the classifier looks at for one click.
type touchInputs struct {
	// The link row's own UTM columns.
	LinkSource, LinkMedium, LinkCampaign string
	// The link's destination (destination_url, else original_url). UTMs baked into the
	// URL count when the link row has none: applyLinkUTMs only appends the row's
	// UTMs at redirect time, so a hand-tagged destination is otherwise invisible.
	DestinationURL string
	// The link's primary campaign's UTMs, the last fallback.
	CampaignSource, CampaignMedium, CampaignCampaign string
	// analytics_events.ad_click_ids (JSONB, migration 063), raw text.
	AdClickIDsJSON string
	// The click's referrer.
	Referrer string
}

// classified is the classifier's verdict for one touch.
type classified struct {
	Source, Medium, Campaign string
	ReferrerHost             string
	IsDirect                 bool
}

// paidClickID maps an ad-platform click id to the source/medium it implies. Checked in
// this fixed order so a click carrying several ids always classifies the same way.
var paidClickIDs = []struct {
	key, source, medium string
}{
	{"gclid", "google", "cpc"},
	{"gbraid", "google", "cpc"},
	{"wbraid", "google", "cpc"},
	{"msclkid", "bing", "cpc"},
	{"fbclid", "facebook", "paid_social"},
	{"ttclid", "tiktok", "paid_social"},
	{"li_fat_id", "linkedin", "paid_social"},
}

// effectiveUTMs resolves each UTM field independently: link row, then destination URL
// query string, then campaign.
func effectiveUTMs(in touchInputs) (source, medium, campaign string) {
	var qs url.Values
	if u, err := url.Parse(strings.TrimSpace(in.DestinationURL)); err == nil && u != nil {
		qs = u.Query()
	}
	pick := func(link, key, camp string) string {
		if v := normUTM(link); v != "" {
			return v
		}
		if qs != nil {
			if v := normUTM(qs.Get(key)); v != "" {
				return v
			}
		}
		return normUTM(camp)
	}
	return pick(in.LinkSource, "utm_source", in.CampaignSource),
		pick(in.LinkMedium, "utm_medium", in.CampaignMedium),
		pick(in.LinkCampaign, "utm_campaign", in.CampaignCampaign)
}

// paidFromClickIDs returns the platform implied by the click's ad ids, if any.
func paidFromClickIDs(raw string) (source, medium string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return "", "", false
	}
	var ids map[string]any
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return "", "", false
	}
	for _, p := range paidClickIDs {
		v, present := ids[p.key]
		if !present || v == nil {
			continue
		}
		if s, isStr := v.(string); isStr && strings.TrimSpace(s) == "" {
			continue
		}
		return p.source, p.medium, true
	}
	return "", "", false
}

// classifyTouch is the full precedence:
//
//  1. An ad-platform click id (gclid, fbclid, ...) decides source and medium. Like GA's
//     auto-tagging, it is the platform's own proof of a paid click and beats manual
//     tags. utm_campaign is still taken from the UTMs.
//  2. Effective UTMs (link row > destination URL > campaign).
//  3. The referrer host, medium "referral".
//  4. Direct.
func classifyTouch(in touchInputs) classified {
	src, med, camp := effectiveUTMs(in)
	host := referrerHost(in.Referrer)
	if ps, pm, ok := paidFromClickIDs(in.AdClickIDsJSON); ok {
		return classified{Source: ps, Medium: pm, Campaign: camp, ReferrerHost: host}
	}
	s, m, direct := classifySource(src, med, in.Referrer)
	return classified{Source: s, Medium: m, Campaign: camp, ReferrerHost: host, IsDirect: direct}
}

// classifySource decides a touch's marketing source, medium, and whether it counts as
// direct, from already-resolved UTMs and the referrer.
//
// A touch is direct when there is no evidence of a source at all. An unrecognised
// referrer is a real source named after its host, not direct.
func classifySource(utmSource, utmMedium, referrer string) (source, medium string, isDirect bool) {
	utmSource = normUTM(utmSource)
	utmMedium = normUTM(utmMedium)
	if utmSource != "" {
		return utmSource, utmMedium, false
	}
	if host := referrerHost(referrer); host != "" {
		med := utmMedium
		if med == "" {
			med = "referral"
		}
		return host, med, false
	}
	return "direct", utmMedium, true
}

func normUTM(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

// referrerHost extracts a bare hostname from a referrer URL.
func referrerHost(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
}
