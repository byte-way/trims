package addelivery

import "sort"

// Platform capability registry.
//
// One description of what each platform needs and what it can do, consumed by the
// backend (validation, gating, worker dispatch) and served to the frontend so the
// connect form is generated rather than hand-written per platform.
//
// This exists because the previous UI hard-coded a `PLATFORM_LIVE` map in TSX and a
// separate `validPlatforms` map in Go, which is exactly how you end up offering a
// control that does nothing: the two drift, the UI says "connect" and the backend
// has no sender. Now the UI cannot offer a platform the backend has not registered,
// and it cannot ask for the wrong credential, because both come from here.
//
// Some platforms cannot be finished by us alone: Google Ads
// needs a developer token Google must approve, and LinkedIn needs an OAuth scope
// LinkedIn must grant. Those are marked with RequiresExternalApproval and a specific
// BlockedReason, so the UI can say what is missing instead of showing a
// form that will fail at the last step. A connector that is fully built but waiting
// on someone else's approval is a different state from "not implemented", and
// conflating them is how a user wastes an afternoon pasting credentials into a form
// that could never have worked.

// AuthKind describes how a platform's credential is obtained.
type AuthKind string

const (
	// AuthToken means the business generates a long-lived token in its own ads UI
	// and pastes it. No app review: a business reporting its own conversions to its
	// own pixel is not the third-party case review governs. Meta and TikTok both
	// work this way, which is why they can ship today.
	AuthToken AuthKind = "token"
	// AuthOAuth means the credential must be obtained through an OAuth redirect,
	// because the platform issues no long-lived pasteable token. Google and LinkedIn
	// are both here.
	AuthOAuth AuthKind = "oauth"
)

// CredentialField describes one input the connect form must collect.
//
// Served to the frontend so the form is data-driven. Label and Help are written for
// a marketer, not an engineer: they say where in the platform's own UI to find the
// value, because "Pixel ID" alone is not findable if you have never opened Events
// Manager.
type CredentialField struct {
	// Key matches the API field name (account_id, ad_account_id, access_token, ...).
	Key string `json:"key"`
	// Label is the field name shown to the user.
	Label string `json:"label"`
	// Help says where to find it.
	Help string `json:"help"`
	// Placeholder is an example value.
	Placeholder string `json:"placeholder"`
	// Required marks a field the destination cannot work without.
	Required bool `json:"required"`
	// Secret marks a credential: rendered masked, write-only, never read back.
	Secret bool `json:"secret"`
}

// Capability is everything the product needs to know about one ad platform.
type Capability struct {
	Platform string `json:"platform"`
	// Label is the platform's user-facing name.
	Label string `json:"label"`
	// Auth is how the credential is obtained.
	Auth AuthKind `json:"auth"`
	// Delivery reports whether conversion forwarding is implemented.
	Delivery bool `json:"delivery"`
	// SpendSync reports whether daily spend can be pulled for ROI.
	SpendSync bool `json:"spendSync"`
	// TestEvents reports whether a test conversion can be verified before going
	// live (Meta's test_event_code, TikTok's test_event_code).
	TestEvents bool `json:"testEvents"`
	// NeedsAdClickID marks a platform whose conversion upload requires the
	// platform's own click id, with no email-hash fallback. Google is the only one:
	// it means a conversion from a click that carried no gclid can never be
	// uploaded, which the UI has to explain rather than dropping.
	NeedsAdClickID bool `json:"needsAdClickId"`
	// RequiresExternalApproval marks a connector that is implemented but cannot
	// complete without a third party granting something.
	RequiresExternalApproval bool `json:"requiresExternalApproval"`
	// BlockedReason names exactly what is missing. Empty when nothing is.
	BlockedReason string `json:"blockedReason,omitempty"`
	// Fields are the credentials to collect.
	Fields []CredentialField `json:"fields"`
	// EventNames maps TRIMS event types to this platform's conversion event names.
	EventNames map[string]string `json:"eventNames,omitempty"`
}

// capabilities is the registry. Adding a platform means adding an entry here plus a
// Sender (and optionally a spendFetcher): the queue, retries, dedup, delivery log,
// health reporting and UI all come for free.
var capabilities = map[string]Capability{
	PlatformMeta: {
		Platform:   PlatformMeta,
		Label:      "Meta (Facebook & Instagram)",
		Auth:       AuthToken,
		Delivery:   true,
		SpendSync:  true,
		TestEvents: true,
		Fields: []CredentialField{
			{Key: "account_id", Label: "Pixel / Dataset ID", Required: true, Placeholder: "1234567890",
				Help: "Events Manager → your dataset → Settings. This is where conversions are sent."},
			{Key: "access_token", Label: "Conversions API access token", Required: true, Secret: true, Placeholder: "EAAG…",
				Help: "Events Manager → Settings → Conversions API → Generate access token."},
			{Key: "ad_account_id", Label: "Ad account ID", Placeholder: "act_1234567890",
				Help: "Optional. Add it to pull daily ad spend into campaign ROI automatically. The token needs the ads_read permission."},
			{Key: "test_code", Label: "Test event code", Placeholder: "TEST12345",
				Help: "Optional. Routes events to the Test Events tab so you can confirm delivery before going live."},
		},
		EventNames: map[string]string{EventTypeLead: "Lead", EventTypeSale: "Purchase"},
	},
	PlatformTikTok: {
		Platform:   PlatformTikTok,
		Label:      "TikTok",
		Auth:       AuthToken,
		Delivery:   true,
		SpendSync:  true,
		TestEvents: true,
		Fields: []CredentialField{
			{Key: "account_id", Label: "Pixel code", Required: true, Placeholder: "CXXXXXXXXXXXXXXXXXXX",
				Help: "TikTok Events Manager → your pixel → Settings. TikTok calls this the Pixel Code."},
			{Key: "access_token", Label: "Events API access token", Required: true, Secret: true, Placeholder: "…",
				Help: "Events Manager → your pixel → Settings → Events API → Generate Access Token."},
			{Key: "ad_account_id", Label: "Advertiser ID", Placeholder: "7000000000000000000",
				Help: "Optional. Add it to pull daily ad spend into campaign ROI. Found in TikTok Ads Manager under your account name."},
			{Key: "test_code", Label: "Test event code", Placeholder: "TEST12345",
				Help: "Optional. Sends events in test mode so you can confirm delivery without affecting live reporting."},
		},
		// TikTok's standard web events. CompletePayment is the purchase equivalent.
		EventNames: map[string]string{EventTypeLead: "SubmitForm", EventTypeSale: "CompletePayment"},
	},
	PlatformGoogle: {
		Platform:  PlatformGoogle,
		Label:     "Google Ads",
		Auth:      AuthOAuth,
		Delivery:  true,
		SpendSync: true,
		// Google has no test-event mode for offline conversion upload; it has a
		// validate-only request flag, which the sender uses for the test button.
		TestEvents:     true,
		NeedsAdClickID: true,
		// The code is complete. What is missing is Google's approval of a developer
		// token, which only Google can grant and which is per-TRIMS, not per-customer.
		RequiresExternalApproval: true,
		BlockedReason: "Google Ads requires a developer token approved by Google, plus OAuth credentials. " +
			"The connector is built and will work as soon as those are configured on the server.",
		Fields: []CredentialField{
			{Key: "account_id", Label: "Conversion action ID", Required: true, Placeholder: "987654321",
				Help: "Google Ads → Goals → Conversions → your conversion action. Its numeric ID."},
			{Key: "ad_account_id", Label: "Customer ID", Required: true, Placeholder: "123-456-7890",
				Help: "The Google Ads account number, top right in Google Ads. Used for both uploading conversions and pulling spend."},
			{Key: "login_customer_id", Label: "Manager (MCC) account ID", Placeholder: "123-456-7890",
				Help: "Only needed if you access this account through a manager account."},
		},
		EventNames: map[string]string{EventTypeLead: "Lead", EventTypeSale: "Purchase"},
	},
	PlatformLinkedIn: {
		Platform:  PlatformLinkedIn,
		Label:     "LinkedIn",
		Auth:      AuthOAuth,
		Delivery:  true,
		SpendSync: true,
		// LinkedIn has no test mode for the Conversions API.
		TestEvents:               false,
		RequiresExternalApproval: true,
		BlockedReason: "LinkedIn's Conversions API requires an app with the r_ads_conversions and w_conversions " +
			"permissions, which LinkedIn grants on review. The connector is built and will work once that is approved.",
		Fields: []CredentialField{
			{Key: "account_id", Label: "Conversion rule ID", Required: true, Placeholder: "123456",
				Help: "Campaign Manager → Analyze → Conversion tracking → your conversion. Its numeric ID."},
			{Key: "ad_account_id", Label: "Ad account ID", Placeholder: "512345678",
				Help: "Optional. Add it to pull daily ad spend into campaign ROI."},
		},
		EventNames: map[string]string{EventTypeLead: "Lead", EventTypeSale: "Purchase"},
	},
}

// CapabilityFor returns a platform's capability and whether it is registered.
func CapabilityFor(platform string) (Capability, bool) {
	c, ok := capabilities[platform]
	return c, ok
}

// Capabilities returns every registered platform, ordered so the ones a user can
// finish today come first. Within each group, alphabetical by label, so the
// list is stable across requests rather than following Go's random map order.
func Capabilities() []Capability {
	out := make([]Capability, 0, len(capabilities))
	for _, c := range capabilities {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RequiresExternalApproval != out[j].RequiresExternalApproval {
			return !out[i].RequiresExternalApproval
		}
		return out[i].Label < out[j].Label
	})
	return out
}

// EventNameFor maps a TRIMS event type to a platform's conversion event name,
// falling back to the TRIMS name so an unregistered combination still sends
// something recognisable rather than an empty string.
func EventNameFor(platform, eventType string) string {
	if c, ok := capabilities[platform]; ok {
		if n, ok := c.EventNames[eventType]; ok && n != "" {
			return n
		}
	}
	if eventType == EventTypeSale {
		return "Purchase"
	}
	return "Lead"
}
