package analytics

import (
	"time"

	"github.com/google/uuid"
)

// EnrichedClick represents a click event after being processed and enriched with more data.
type EnrichedClick struct {
	ShortCode  string
	HashedIP   string
	SessionID  string
	UserAgent  string
	Country    string
	City       string
	Language   string
	DeviceType string
	DeviceName string
	Browser    string
	OS         string
	Referrer   string
	// IsBot means excluded from analytics, not "is a bot".
	//
	// A link can switch bot filtering off, and then bot traffic is
	// counted as normal and this stays false. Forty-odd queries use it as the
	// human-only predicate and all of them mean "the rows this workspace chose to
	// count", so it keeps that meaning.
	IsBot bool
	// BotDetected is the classification, independent of what was done about it.
	//
	// These were one field, and the toggle overwrote the classifier's answer:
	//
	//     isBot := IsBotUA(ua); if BotFilterDisabled { isBot = false }
	//
	// So the detection result was discarded, and the traffic-quality panel, which
	// can only derive "% human" from what it is given, reported 100% human on
	// the links where bots were being counted. The device and browser
	// columns were the only surviving evidence, because the user-agent parser writes
	// them regardless of the toggle.
	//
	// A filtered bot has both true. An unfiltered bot has only this one.
	BotDetected     bool
	ClickScore      float64
	DarkSocial      bool
	IsReturnVisitor bool
	// IsVPN is kept for existing report and dashboard queries. VPNStatus is the
	// authoritative field, because a boolean cannot tell "clean" from "never
	// looked at".
	IsVPN bool
	// VPNStatus is one of ipintel's statuses: unknown, clean, vpn, proxy, tor,
	// hosting.
	VPNStatus string
	// IsProxy and IPReputation back the is_proxy / ip_reputation columns
	// (migration 024). They feed the proxy traffic filter and record why a click
	// was flagged.
	IsProxy      bool
	IPReputation string
	ASN          uint
	ASNOrg       string
	HourOfDay    int
	DayOfWeek    int
	// Channel is "link" or "qr", carried through from the route that received the
	// request. It is what makes a QR scan countable: a scan cannot be told apart
	// from a typed URL at the HTTP level, so the QR encodes a distinct /q/ path and
	// the route it lands on is the evidence.
	Channel   string
	CreatedAt time.Time
	// AdClickIDs are the ad platform's own click identifiers (gclid, ttclid, ...)
	// observed on this click, stored as JSONB. They are what lets a conversion be
	// reported back to the ad platform that produced the click; Google Ads upload is
	// impossible without one.
	AdClickIDs AdClickIDs
	// ClickID is the identifier the destination received as ?tr_id=, and becomes
	// analytics_events.id. uuid.Nil means the click was not minted one, in which case
	// the insert omits the column and Postgres supplies its default.
	//
	// This is what makes a conversion attributable: /api/track/* resolves an incoming
	// clickId against this value to find the link, campaign and workspace a customer
	// came from.
	ClickID uuid.UUID
}
