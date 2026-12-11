package billing

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// A second subscription of the same customer may take a workspace over only when
// it is created. A renewal of the older one must not bind it back, or the
// workspace would flip between two subscriptions that both keep billing.
func TestPaddleBindDecision(t *testing.T) {
	cases := []struct {
		name                                         string
		curSub, curCustomer, curStatus, sub, ctm, ev string
		superseded                                   string
		refused                                      bool
	}{
		{"first subscription", "", "", "", "sub_new", "ctm_a", "subscription.created", "", false},
		{"same subscription again", "sub_new", "ctm_a", "active", "sub_new", "ctm_a", "subscription.updated", "", false},
		{"old one has ended", "sub_old", "ctm_a", "canceled", "sub_new", "ctm_a", "subscription.updated", "", false},
		{"another customer's live subscription", "sub_old", "ctm_b", "active", "sub_new", "ctm_a", "subscription.created", "", true},
		{"live row without a customer", "sub_old", "", "active", "sub_new", "ctm_a", "subscription.created", "", true},
		{"second checkout by the same customer", "sub_old", "ctm_a", "active", "sub_new", "ctm_a", "subscription.created", "sub_old", false},
		{"activation of the second one", "sub_old", "ctm_a", "trialing", "sub_new", "ctm_a", "subscription.activated", "sub_old", false},
		{"renewal of the superseded one", "sub_new", "ctm_a", "active", "sub_old", "ctm_a", "subscription.updated", "", true},
		{"past_due old one is still live", "sub_old", "ctm_a", "past_due", "sub_new", "ctm_a", "subscription.updated", "", true},
	}
	for _, c := range cases {
		superseded, reason := paddleBindDecision(c.curSub, c.curCustomer, c.curStatus, c.sub, c.ctm, c.ev)
		if (reason != "") != c.refused {
			t.Errorf("%s: refused=%v (%q), want refused=%v", c.name, reason != "", reason, c.refused)
		}
		if superseded != c.superseded {
			t.Errorf("%s: superseded=%q, want %q", c.name, superseded, c.superseded)
		}
	}
}

func TestPlanChangeProblem(t *testing.T) {
	cases := []struct {
		name, cur, next, want string
	}{
		{"pro to business", livePaddlePriceProMonthly, livePaddlePriceIntMonthly, ""},
		{"pro monthly to business yearly", livePaddlePriceProMonthly, livePaddlePriceIntAnnual, ""},
		{"business to premium", livePaddlePriceIntAnnual, livePaddlePriceAdvMonthly, ""},
		{"custom current price", "pri_01customdealcustomdeal00000", livePaddlePriceIntMonthly, ""},
		{"same price", livePaddlePriceIntMonthly, livePaddlePriceIntMonthly, "same_plan"},
		{"monthly to yearly of one plan", livePaddlePriceProMonthly, livePaddlePriceProAnnual, "same_plan"},
		{"business to pro", livePaddlePriceIntMonthly, livePaddlePriceProMonthly, "downgrade"},
		{"unknown target", livePaddlePriceProMonthly, "pri_01notoursnotoursnotours0000", "unknown_price"},
		{"empty target", livePaddlePriceProMonthly, "", "unknown_price"},
	}
	for _, c := range cases {
		if got := planChangeProblem(c.cur, c.next); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
		if c.want != "" && planChangeMessages[c.want] == "" {
			t.Errorf("%s: no message for %q", c.name, c.want)
		}
	}
}

// items replaces the subscription's items, so it must hold the new price only,
// and a pending cancellation is removed with an explicit null.
func TestPlanChangeBody(t *testing.T) {
	raw, _ := json.Marshal(planChangeBody(livePaddlePriceIntMonthly, false))
	s := string(raw)
	if !strings.Contains(s, `"items":[{"price_id":"`+livePaddlePriceIntMonthly+`","quantity":1}]`) {
		t.Errorf("items: %s", s)
	}
	if !strings.Contains(s, `"proration_billing_mode":"prorated_immediately"`) {
		t.Errorf("proration: %s", s)
	}
	if strings.Contains(s, "scheduled_change") || strings.Contains(s, "on_payment_failure") {
		t.Errorf("unexpected field: %s", s)
	}
	raw, _ = json.Marshal(planChangeBody(livePaddlePriceIntMonthly, true))
	if !strings.Contains(string(raw), `"scheduled_change":null`) {
		t.Errorf("scheduled cancellation kept: %s", raw)
	}
}

func TestPreviewSummary(t *testing.T) {
	var p paddlePreviewResponse
	if err := json.Unmarshal([]byte(`{"data":{"currency_code":"usd","next_billed_at":"2027-01-08T10:00:00Z",
		"recurring_transaction_details":{"totals":{"grand_total":"3900"}},
		"update_summary":{"credit":{"amount":"-1900","currency_code":"USD"},"charge":{"amount":"3900","currency_code":"USD"},
		"result":{"action":"charge","amount":"2000","currency_code":"USD"}}}}`), &p); err != nil {
		t.Fatal(err)
	}
	got := p.summary()
	if got.Action != "charge" || got.AmountMinor != 2000 || got.Currency != "USD" ||
		got.RecurringMinor != 3900 || got.NextBilledAt != "2027-01-08T10:00:00Z" {
		t.Errorf("summary: %+v", got)
	}
	var none paddlePreviewResponse
	if got := none.summary(); got.Action != "" || got.AmountMinor != 0 {
		t.Errorf("empty summary: %+v", got)
	}
	if minorUnits("-450") != 450 || minorUnits("x") != 0 {
		t.Error("minorUnits")
	}
}

// Only a 4xx from Paddle means nothing changed. A timeout or a 5xx may have
// applied, and the customer must check before paying again.
func TestPlanChangeCode(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrPaddleNotConfigured, "unavailable"},
		{errors.New("dial tcp: i/o timeout"), "unconfirmed"},
		{&paddleAPIError{Status: 502, Code: "bad_gateway"}, "unconfirmed"},
		{&paddleAPIError{Status: 400, Code: "subscription_locked_pending_changes"}, "pending_change"},
		{&paddleAPIError{Status: 400, Code: "subscription_update_when_past_due"}, "past_due"},
		{&paddleAPIError{Status: 400, Code: "subscription_payment_declined"}, "declined"},
		{&paddleAPIError{Status: 400, Code: "bad_request"}, "failed"},
	}
	for _, c := range cases {
		if got := planChangeCode(c.err); got != c.want {
			t.Errorf("%v: %q, want %q", c.err, got, c.want)
		}
		if planChangeMessages[c.want] == "" {
			t.Errorf("no message for %q", c.want)
		}
	}
}
