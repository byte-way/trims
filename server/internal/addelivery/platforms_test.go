package addelivery

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
)

// These tests target the places where a wrong answer is silent: a failure reported
// as a success, or money off by a factor of 100. Each has a control assertion: a case
// that must come out the other way, so a test that passes without exercising the logic
// would fail.

// TikTok answers failed requests with HTTP 200 and a non-zero body code. If this
// classification is wrong in the "success" direction, the dashboard shows green while
// TikTok receives nothing: the worst available failure mode.
func TestClassifyTikTokCode(t *testing.T) {
	cases := []struct {
		code      int
		wantNil   bool
		permanent bool
		name      string
	}{
		{0, true, false, "success"},
		{40001, false, true, "bad param is permanent"},
		{40002, false, true, "validation error is permanent"},
		{40100, false, true, "auth error is permanent"},
		{40105, false, true, "invalid token is permanent"},
		{40199, false, true, "top of auth range is permanent"},
		{41000, false, false, "rate limit retries"},
		{41999, false, false, "top of rate-limit range retries"},
		{50000, false, false, "server error retries"},
		{51000, false, false, "server error retries"},
		{99999, false, false, "unknown code retries rather than dropping a conversion"},
	}
	for _, c := range cases {
		err := classifyTikTokCode(c.code, "msg")
		if c.wantNil {
			if err != nil {
				t.Errorf("%s: code %d expected nil, got %v", c.name, c.code, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: code %d expected an error, got nil", c.name, c.code)
			continue
		}
		if got := IsPermanent(err); got != c.permanent {
			t.Errorf("%s: code %d IsPermanent=%v, want %v", c.name, c.code, got, c.permanent)
		}
	}
}

// Google reports a rejected conversion in three different ways, and one of them is an
// HTTP 200 with partialFailureError. A status-only check would call that a success.
func TestClassifyGoogleResponse(t *testing.T) {
	// A genuine success must return nil, otherwise the partial-failure
	// assertion below would pass even if every response were treated as an error.
	if err := classifyGoogleResponse(200, []byte(`{"results":[{"gclidDateTimePair":{}}]}`)); err != nil {
		t.Fatalf("valid success classified as error: %v", err)
	}

	// The hard case: HTTP 200 with a partial failure.
	err := classifyGoogleResponse(200, []byte(
		`{"results":[],"partialFailureError":{"code":3,"message":"conversion action not found"}}`))
	if err == nil {
		t.Fatal("HTTP 200 with partialFailureError must not be treated as delivered")
	}
	if !IsPermanent(err) {
		t.Error("a rejected conversion should be permanent, not retried forever")
	}
	if !strings.Contains(err.Error(), "conversion action not found") {
		t.Errorf("platform message should be preserved, got %v", err)
	}

	// HTTP 200 with nothing accepted and no stated error: undefined, so retry rather
	// than discard a real conversion.
	err = classifyGoogleResponse(200, []byte(`{"results":[]}`))
	if err == nil {
		t.Fatal("empty results must not be treated as delivered")
	}
	if IsPermanent(err) {
		t.Error("an unexplained empty result should retry, not dead-letter")
	}

	// Auth and rate limiting.
	if err := classifyGoogleResponse(401, []byte(`{"error":{"message":"bad creds"}}`)); !IsPermanent(err) {
		t.Error("401 should be permanent")
	}
	if err := classifyGoogleResponse(429, nil); err == nil || IsPermanent(err) {
		t.Error("429 should be a transient error")
	}
	if err := classifyGoogleResponse(503, nil); err == nil || IsPermanent(err) {
		t.Error("503 should be a transient error")
	}
	if err := classifyGoogleResponse(400, []byte(`{"error":{"message":"bad request"}}`)); !IsPermanent(err) {
		t.Error("400 should be permanent")
	}
}

// LinkedIn answers a created conversion with 201, so checking for 200 alone would
// treat every success as an unexpected status.
func TestClassifyLinkedInResponse(t *testing.T) {
	for _, status := range []int{200, 201, 202} {
		if err := classifyLinkedInResponse(status, nil); err != nil {
			t.Errorf("status %d should be success, got %v", status, err)
		}
	}
	// A 4xx must not be success.
	if err := classifyLinkedInResponse(400, []byte("bad")); err == nil {
		t.Fatal("400 must be an error")
	}
	if err := classifyLinkedInResponse(401, nil); !IsPermanent(err) {
		t.Error("401 should be permanent")
	}
	if err := classifyLinkedInResponse(403, nil); !IsPermanent(err) {
		t.Error("403 (missing scope) should be permanent")
	}
	if err := classifyLinkedInResponse(429, nil); err == nil || IsPermanent(err) {
		t.Error("429 should be transient")
	}
	if err := classifyLinkedInResponse(500, nil); err == nil || IsPermanent(err) {
		t.Error("500 should be transient")
	}
}

// cost_micros -> minor units is a factor of 10,000. An off-by-100 here would misstate
// every Google ROI by two orders of magnitude while still looking plausible.
func TestMicrosToMinor(t *testing.T) {
	cases := []struct {
		micros int64
		want   int64
	}{
		{0, 0},
		{1_000_000, 100},   // 1 unit = 100 minor
		{12_340_000, 1234}, // 12.34
		{500_000, 50},      // 0.50
		{1_234_567, 123},   // truncates sub-minor precision
		{-1_000_000, -100}, // credits
	}
	for _, c := range cases {
		if got := microsToMinor(c.micros); got != c.want {
			t.Errorf("microsToMinor(%d) = %d, want %d", c.micros, got, c.want)
		}
	}
}

// Google displays account numbers with dashes and requires them without. Users copy
// what they see, so both must work.
func TestNormalizeGoogleCustomerID(t *testing.T) {
	cases := []struct{ in, want string }{
		{"123-456-7890", "1234567890"},
		{"1234567890", "1234567890"},
		{" 123-456-7890 ", "1234567890"},
		{"", ""},
		{"abc", ""},
	}
	for _, c := range cases {
		if got := normalizeGoogleCustomerID(c.in); got != c.want {
			t.Errorf("normalizeGoogleCustomerID(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// Ad click ids are captured from the query string exactly once, at redirect time. If
// this parsing is wrong the id is unrecoverable, and Google delivery becomes
// impossible for that click.
func TestParseAdClickIDs(t *testing.T) {
	r := httptest.NewRequest("GET", "/abc?gclid=EAIaIQ123&ttclid=TT456&fbclid=FB789&li_fat_id=LI012&msclkid=MS345", nil)
	ids := analytics.ParseAdClickIDs(r)
	if ids.GCLID != "EAIaIQ123" || ids.TTCLID != "TT456" || ids.FBCLID != "FB789" ||
		ids.LiFatID != "LI012" || ids.MSCLKID != "MS345" {
		t.Fatalf("ids not parsed correctly: %+v", ids)
	}
	if ids.Empty() {
		t.Error("Empty() must be false when ids are present")
	}

	// A request with no ad parameters must produce the zero value, so the
	// column stays NULL for organic traffic.
	organic := analytics.ParseAdClickIDs(httptest.NewRequest("GET", "/abc?utm_source=news", nil))
	if !organic.Empty() {
		t.Errorf("organic click should carry no ad ids, got %+v", organic)
	}
	if organic.JSON() != nil {
		t.Error("JSON() must be nil for an empty set so the column is NULL")
	}

	// A no-query request must not panic and must be empty.
	if !analytics.ParseAdClickIDs(httptest.NewRequest("GET", "/abc", nil)).Empty() {
		t.Error("request with no query string should be empty")
	}

	// Oversized values are truncated, not rejected: the value is attacker-controlled.
	long := strings.Repeat("x", 900)
	big := analytics.ParseAdClickIDs(httptest.NewRequest("GET", "/abc?gclid="+long, nil))
	if len(big.GCLID) != 512 {
		t.Errorf("oversized gclid should truncate to 512, got %d", len(big.GCLID))
	}
}

// Google accepts exactly one of gclid/wbraid/gbraid and rejects a payload carrying
// several, so the selection must be deterministic with gclid winning.
func TestGoogleClickIDPrecedence(t *testing.T) {
	all := analytics.AdClickIDs{GCLID: "g", WBRAID: "w", GBRAID: "b"}
	if v, k := all.GoogleClickID(); v != "g" || k != "gclid" {
		t.Errorf("gclid must win, got %q/%q", v, k)
	}
	onlyW := analytics.AdClickIDs{WBRAID: "w"}
	if v, k := onlyW.GoogleClickID(); v != "w" || k != "wbraid" {
		t.Errorf("wbraid should be selected, got %q/%q", v, k)
	}
	onlyB := analytics.AdClickIDs{GBRAID: "b"}
	if v, k := onlyB.GoogleClickID(); v != "b" || k != "gbraid" {
		t.Errorf("gbraid should be selected, got %q/%q", v, k)
	}
	// A click with only a TikTok id must yield nothing for Google, so we
	// never send TikTok's id to Google.
	if v, k := (analytics.AdClickIDs{TTCLID: "tt"}).GoogleClickID(); v != "" || k != "" {
		t.Errorf("non-Google ids must not be offered to Google, got %q/%q", v, k)
	}
}

// Round-trip through the JSONB column.
func TestAdClickIDsRoundTrip(t *testing.T) {
	in := analytics.AdClickIDs{GCLID: "g1", TTCLID: "tt1", FBCLID: "fb1"}
	out := analytics.ParseStoredAdClickIDs(in.JSON())
	if out != in {
		t.Errorf("round trip changed the value: %+v -> %+v", in, out)
	}
	// Malformed or absent data degrades to "no ids", never an error or a panic.
	if !analytics.ParseStoredAdClickIDs(nil).Empty() {
		t.Error("nil should parse to empty")
	}
	if !analytics.ParseStoredAdClickIDs([]byte("{not json")).Empty() {
		t.Error("malformed JSON should parse to empty")
	}
}

// applyAdClickIDs derives Meta's fbc from the captured fbclid. The format is exact:
// fb.1.<ms>.<fbclid>. A wrong format lowers match rates without an error, so the
// test checks it exactly.
func TestApplyAdClickIDsDerivesFBC(t *testing.T) {
	when := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	ev := ConversionEvent{OccurredAt: when}
	ids := analytics.AdClickIDs{FBCLID: "abc123", GCLID: "g1", TTCLID: "tt1", LiFatID: "li1"}
	applyAdClickIDs(&ev, ids.JSON())

	wantFBC := "fb.1." + itoa(when.UnixMilli()) + ".abc123"
	if ev.FBC != wantFBC {
		t.Errorf("FBC = %q, want %q", ev.FBC, wantFBC)
	}
	if ev.GCLID != "g1" || ev.GCLIDKind != "gclid" {
		t.Errorf("google id not applied: %q/%q", ev.GCLID, ev.GCLIDKind)
	}
	if ev.TTCLID != "tt1" || ev.LiFatID != "li1" {
		t.Errorf("platform ids not applied: %+v", ev)
	}

	// An event with no ids must be left untouched, so a conversion from
	// organic traffic does not gain a fabricated fbc.
	clean := ConversionEvent{OccurredAt: when}
	applyAdClickIDs(&clean, nil)
	if clean.FBC != "" || clean.GCLID != "" {
		t.Errorf("empty ids must not populate anything, got %+v", clean)
	}
}

func itoa(v int64) string {
	return strings.TrimSpace(fmtInt(v))
}

func fmtInt(v int64) string {
	// Local helper so the test does not depend on strconv import ordering.
	return timeMillisString(v)
}

func timeMillisString(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// Every registered platform must have a Sender, and every Sender a registered
// capability. Otherwise the UI would offer a platform that sends nothing.
func TestRegistryConsistency(t *testing.T) {
	for _, c := range Capabilities() {
		if _, ok := senders[c.Platform]; !ok {
			t.Errorf("platform %q is offered in the registry but has no Sender", c.Platform)
		}
		if len(c.Fields) == 0 {
			t.Errorf("platform %q has no credential fields, so its form would be empty", c.Platform)
		}
		if c.EventNames[EventTypeSale] == "" || c.EventNames[EventTypeLead] == "" {
			t.Errorf("platform %q is missing an event-name mapping", c.Platform)
		}
	}
	for p := range senders {
		if _, ok := CapabilityFor(p); !ok {
			t.Errorf("sender %q has no registered capability, so the UI cannot offer it", p)
		}
	}
	// Spend fetchers must correspond to platforms that claim spend sync.
	for p, c := range capabilities {
		_, hasFetcher := spendFetchers[p]
		if c.SpendSync != hasFetcher {
			t.Errorf("platform %q: SpendSync=%v but fetcher present=%v", p, c.SpendSync, hasFetcher)
		}
	}
}

// Event names must be platform-correct: TikTok calls a purchase CompletePayment, and
// sending Meta's "Purchase" to TikTok would be ignored by TikTok.
func TestEventNameFor(t *testing.T) {
	if got := EventNameFor(PlatformMeta, EventTypeSale); got != "Purchase" {
		t.Errorf("meta sale = %q, want Purchase", got)
	}
	if got := EventNameFor(PlatformTikTok, EventTypeSale); got != "CompletePayment" {
		t.Errorf("tiktok sale = %q, want CompletePayment", got)
	}
	if got := EventNameFor(PlatformTikTok, EventTypeLead); got != "SubmitForm" {
		t.Errorf("tiktok lead = %q, want SubmitForm", got)
	}
	// Unknown platform falls back rather than sending an empty event name.
	if got := EventNameFor("nope", EventTypeSale); got != "Purchase" {
		t.Errorf("fallback sale = %q, want Purchase", got)
	}
}

// Failure text shown to a marketer must be actionable, and anything unrecognised must
// pass through verbatim rather than being replaced by a vague invention.
func TestHumanizeFailure(t *testing.T) {
	if got := humanizeFailure("meta: auth rejected (401): bad token"); !strings.Contains(got, "reconnect") {
		t.Errorf("auth failure should tell the user to reconnect, got %q", got)
	}
	if got := humanizeFailure("google ads: conversion x cannot be uploaded because the original click carried no Google click ID (gclid)"); !strings.Contains(got, "Google ad") {
		t.Errorf("missing gclid should be explained, got %q", got)
	}
	// An unrecognised error is preserved exactly, because it is the only
	// diagnostic information available.
	weird := "meta: unexpected (418): teapot"
	if got := humanizeFailure(weird); got != weird {
		t.Errorf("unknown error should pass through verbatim, got %q", got)
	}
	if got := humanizeFailure(""); got != "" {
		t.Errorf("empty should stay empty, got %q", got)
	}
}

// TikTok spend parsing must respect the body code and normalise the day field.
func TestParseTikTokSpend(t *testing.T) {
	body := []byte(`{"code":0,"message":"OK","data":{"page_info":{"total_page":2},"list":[
		{"dimensions":{"campaign_id":"c1","stat_time_day":"2026-08-17 00:00:00"},
		 "metrics":{"spend":"12.34","campaign_name":"Summer"}},
		{"dimensions":{"campaign_id":"","stat_time_day":"2026-08-17 00:00:00"},
		 "metrics":{"spend":"9.99","campaign_name":"No ID"}}
	]}}`)
	rows, pages, err := parseTikTokSpend(body)
	if err != nil {
		t.Fatalf("parseTikTokSpend: %v", err)
	}
	if pages != 2 {
		t.Errorf("total_page = %d, want 2", pages)
	}
	// The row with no campaign id must be dropped.
	if len(rows) != 1 {
		t.Fatalf("expected 1 usable row, got %d: %+v", len(rows), rows)
	}
	if rows[0].CampaignID != "c1" || rows[0].SpendMinor != 1234 || rows[0].Date != "2026-08-17" {
		t.Errorf("row mismatch: %+v", rows[0])
	}

	// A non-zero code is a failure even though the HTTP status was fine.
	if _, _, err := parseTikTokSpend([]byte(`{"code":40105,"message":"bad token","data":{}}`)); err == nil {
		t.Fatal("non-zero code must be reported as an error")
	}
}

// Google's searchStream returns an ARRAY of chunks, not one object. A naive
// object-shaped decode fails on every real response.
func TestParseGoogleSpend(t *testing.T) {
	body := []byte(`[
	  {"results":[
	    {"campaign":{"id":"111","name":"Brand"},"metrics":{"costMicros":"12340000"},"segments":{"date":"2026-08-17"}},
	    {"campaign":{"id":"222","name":"Generic"},"metrics":{"costMicros":"500000"},"segments":{"date":"2026-08-17"}}
	  ]},
	  {"results":[
	    {"campaign":{"id":"111","name":"Brand"},"metrics":{"costMicros":"1000000"},"segments":{"date":"2026-08-18"}}
	  ]}
	]`)
	rows, err := parseGoogleSpend(body)
	if err != nil {
		t.Fatalf("parseGoogleSpend: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("expected 3 rows across both chunks, got %d", len(rows))
	}
	if rows[0].CampaignID != "111" || rows[0].SpendMinor != 1234 {
		t.Errorf("row 0 mismatch: %+v", rows[0])
	}
	if rows[1].SpendMinor != 50 {
		t.Errorf("row 1 spend = %d, want 50", rows[1].SpendMinor)
	}
	if rows[2].Date != "2026-08-18" {
		t.Errorf("row 2 date = %q", rows[2].Date)
	}
}

// LinkedIn returns campaign URNs and an exploded date; both need unpacking.
func TestParseLinkedInSpend(t *testing.T) {
	body := []byte(`{"elements":[
	  {"costInLocalCurrency":"45.50","pivotValues":["urn:li:sponsoredCampaign:987654"],
	   "dateRange":{"start":{"day":17,"month":8,"year":2026}}},
	  {"costInLocalCurrency":"10.00","pivotValues":[],
	   "dateRange":{"start":{"day":17,"month":8,"year":2026}}}
	]}`)
	rows, err := parseLinkedInSpend(body)
	if err != nil {
		t.Fatalf("parseLinkedInSpend: %v", err)
	}
	// The element with no pivot value cannot be attributed and must drop.
	if len(rows) != 1 {
		t.Fatalf("expected 1 usable row, got %d: %+v", len(rows), rows)
	}
	if rows[0].CampaignID != "987654" {
		t.Errorf("campaign id should be unpacked from the URN, got %q", rows[0].CampaignID)
	}
	if rows[0].SpendMinor != 4550 {
		t.Errorf("spend = %d, want 4550", rows[0].SpendMinor)
	}
	if rows[0].Date != "2026-08-17" {
		t.Errorf("date = %q, want 2026-08-17", rows[0].Date)
	}
}

// The OAuth state parameter is the CSRF control for the connect flow. A forged or
// tampered state must be rejected.
func TestOAuthStateSigning(t *testing.T) {
	ConfigureOAuth(OAuthServerConfig{
		StateSecret:     []byte("test-secret-key-at-least-32-bytes!!"),
		RedirectBaseURL: "https://example.test",
	})
	state, err := SignState("ws1|dest1", PlatformGoogle, "user1")
	if err != nil {
		t.Fatalf("SignState: %v", err)
	}
	got, err := VerifyStateValues(state)
	if err != nil {
		t.Fatalf("VerifyStateValues: %v", err)
	}
	if got.WorkspaceID != "ws1|dest1" || got.Platform != PlatformGoogle || got.UserID != "user1" {
		t.Errorf("state round trip mismatch: %+v", got)
	}

	// Tampering with the payload must fail, otherwise the signature is not
	// being checked.
	parts := strings.SplitN(state, ".", 2)
	if _, err := VerifyStateValues("tampered." + parts[1]); err == nil {
		t.Error("a tampered payload must be rejected")
	}
	if _, err := VerifyStateValues(parts[0] + ".badsignature"); err == nil {
		t.Error("a bad signature must be rejected")
	}
	if _, err := VerifyStateValues("nonsense"); err == nil {
		t.Error("a malformed state must be rejected")
	}

	// Two states must differ even with identical inputs, because of the nonce.
	other, _ := SignState("ws1|dest1", PlatformGoogle, "user1")
	if other == state {
		t.Error("state should include a nonce so two requests differ")
	}
}

// A deployment without credentials must report each platform unavailable with a
// reason, and must not offer a connect flow that cannot complete.
func TestOAuthConfiguredReporting(t *testing.T) {
	ConfigureOAuth(OAuthServerConfig{
		StateSecret:     []byte("k"),
		RedirectBaseURL: "https://example.test",
	})
	ok, reason := OAuthConfigured(PlatformGoogle)
	if ok {
		t.Error("google must not be configured without client id/secret/developer token")
	}
	// The reason has to name the developer token specifically, since that is the one
	// requiring Google's approval rather than a console copy-paste.
	if !strings.Contains(reason, "GOOGLE_ADS_DEVELOPER_TOKEN") {
		t.Errorf("reason should name the developer token, got %q", reason)
	}
	if ok, _ := OAuthConfigured(PlatformLinkedIn); ok {
		t.Error("linkedin must not be configured without client id/secret")
	}
	// A token-auth platform is not an OAuth platform.
	if ok, _ := OAuthConfigured(PlatformMeta); ok {
		t.Error("meta does not use OAuth and must report so")
	}

	// With credentials present, the platform becomes available and stops being
	// labelled as blocked in the capability list.
	ConfigureOAuth(OAuthServerConfig{
		StateSecret:          []byte("k"),
		RedirectBaseURL:      "https://example.test",
		GoogleClientID:       "id",
		GoogleClientSecret:   "secret",
		GoogleDeveloperToken: "devtoken",
	})
	if ok, reason := OAuthConfigured(PlatformGoogle); !ok {
		t.Errorf("google should be configured once all three are set, got %q", reason)
	}
	for _, c := range PlatformCapabilities() {
		if c.Platform == PlatformGoogle && c.RequiresExternalApproval {
			t.Error("a fully configured google should no longer be flagged as needing approval")
		}
	}
}

// Google delivery must be blocked with a clear reason when the developer token is
// absent, and the reason must say so, not produce an opaque auth error.
func TestGoogleBlockedWithoutDeveloperToken(t *testing.T) {
	ConfigureOAuth(OAuthServerConfig{StateSecret: []byte("k"), RedirectBaseURL: "https://example.test"})
	err := GoogleSender{}.Send(context.Background(), Destination{ID: "d1", AccessToken: "t", AdAccountID: "123", AccountID: "9"},
		ConversionEvent{EventID: "e1", GCLID: "g", GCLIDKind: "gclid"})
	if err == nil {
		t.Fatal("google must refuse to send without a developer token")
	}
	if !IsPermanent(err) {
		t.Error("a missing developer token will not fix itself; should be permanent")
	}
	if !strings.Contains(err.Error(), "GOOGLE_ADS_DEVELOPER_TOKEN") {
		t.Errorf("error should name the missing token, got %v", err)
	}
}

// A conversion whose click carried no Google click id can never be uploaded. It must
// be dead-lettered with an explanation rather than retried forever.
func TestGoogleRequiresClickID(t *testing.T) {
	ConfigureOAuth(OAuthServerConfig{
		StateSecret: []byte("k"), RedirectBaseURL: "https://example.test",
		GoogleClientID: "id", GoogleClientSecret: "s", GoogleDeveloperToken: "dev",
	})
	err := GoogleSender{}.Send(context.Background(),
		Destination{ID: "d1", AccessToken: "t", AdAccountID: "123-456-7890", AccountID: "9"},
		ConversionEvent{EventID: "e1"}) // no gclid
	if err == nil {
		t.Fatal("expected a refusal when no google click id is present")
	}
	if !IsPermanent(err) {
		t.Error("no retry can invent a gclid; must be permanent")
	}
	if !strings.Contains(err.Error(), "gclid") {
		t.Errorf("error should explain the gclid requirement, got %v", err)
	}
}

// The test-event path must never send a live conversion into a customer's pixel, so a
// Meta/TikTok destination with no test code is refused rather than sent live.
func TestGoogleTestInterpretation(t *testing.T) {
	// A missing-gclid complaint during validateOnly proves the credentials work, so
	// it is reported as a pass. Reporting it as a failure would send the user to fix
	// a configuration that is already correct.
	res := interpretGoogleTest(
		Permanent(errTest("google ads: conversion x cannot be uploaded because the original click carried no Google click ID (gclid)")),
		"Google Ads")
	if !res.OK {
		t.Error("a missing-gclid validation result should be treated as a verified connection")
	}
	if !strings.Contains(res.Message, "verified") {
		t.Errorf("message should say the connection is verified, got %q", res.Message)
	}
	// A real credential failure must still be a failure.
	bad := interpretGoogleTest(errTest("google ads: auth rejected (401)"), "Google Ads")
	if bad.OK {
		t.Error("an auth failure must not be reported as a verified connection")
	}
	// Success stays success.
	if ok := interpretGoogleTest(nil, "Google Ads"); !ok.OK {
		t.Error("nil error should be a pass")
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
