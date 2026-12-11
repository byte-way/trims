package billing

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// POST /api/billing/change-plan {workspace_id, price_id, confirm}
//
// Moves a workspace's live Paddle subscription up to a bigger plan by changing
// the items of that one subscription, so Paddle bills only the prorated
// difference. A second checkout would leave two live subscriptions, both
// billing.
//
// confirm=false asks Paddle for a preview (the amount due now, after credit and
// tax) and changes nothing. confirm=true makes the same change.
//
// 404 {"code":"no_subscription"} is the only answer after which the browser may
// open a checkout. Every other refusal, 503 "unavailable" included, means the
// workspace already pays, and a checkout would start a second subscription.

// paddleChargeClient is for calls that charge the card. Paddle answers them
// only after its payment attempt.
var paddleChargeClient = &http.Client{Timeout: 60 * time.Second}

// planRank orders the paid plans. Only moves up are offered: a smaller plan can
// leave a workspace over its limits, so that stays with support.
var planRank = map[string]int{"pro": 1, "intermediate": 2, "advanced": 3}

var planChangeMessages = map[string]string{
	"no_subscription": "This workspace has no paid subscription to change.",
	"unknown_price":   "That plan isn't available.",
	"same_plan":       "You're already on this plan. To switch between monthly and yearly billing, contact support.",
	"downgrade":       "To move to a smaller plan, contact support.",
	"legacy_billing":  "This plan is billed the old way. Contact support to change it.",
	"past_due":        "Your last payment failed. Update your card in Manage billing, then change plans.",
	"pending_change":  "Your subscription has a change waiting to apply. Try again after it applies, or contact support.",
	"declined":        "Your card was declined, so nothing changed. Update your card in Manage billing, then try again.",
	"failed":          "Couldn't change the plan, and nothing changed. Please try again.",
	"unconfirmed":     "We couldn't confirm the change with Paddle. Check Billing in a minute before trying again.",
	"unavailable":     "Plan changes aren't available right now. Contact support to change your plan.",
	"rate_limited":    "Too many plan changes in a short time. Try again in an hour.",
}

func writePlanChangeRefusal(w http.ResponseWriter, status int, code string) {
	httpjson.Write(w, status, map[string]string{"error": planChangeMessages[code], "code": code})
}

// planChangeProblem is why a workspace on curPrice may not move to newPrice
// here, as a planChangeMessages code, or "" when it may.
func planChangeProblem(curPrice, newPrice string) string {
	newPlan := paddlePlanForPrice(newPrice)
	if newPlan == "" {
		return "unknown_price"
	}
	if strings.TrimSpace(curPrice) == strings.TrimSpace(newPrice) {
		return "same_plan"
	}
	// An unknown current price (a custom deal) ranks below every plan.
	curPlan := paddlePlanForPrice(curPrice)
	switch {
	case curPlan == newPlan:
		// Monthly <-> yearly of the same plan. The picker does not offer it.
		return "same_plan"
	case planRank[newPlan] < planRank[curPlan]:
		return "downgrade"
	}
	return ""
}

// planChangeBody is the PATCH body. items replaces the subscription's items, so
// it holds only the new price. Upgrades bill the difference now; on a failed
// charge Paddle keeps the old plan (on_payment_failure defaults to
// prevent_change). A scheduled cancellation is removed: someone who upgrades
// means to stay, and Paddle refuses some changes while one is pending.
func planChangeBody(priceID string, cancelScheduled bool) map[string]any {
	body := map[string]any{
		"items":                  []map[string]any{{"price_id": priceID, "quantity": 1}},
		"proration_billing_mode": "prorated_immediately",
	}
	if cancelScheduled {
		body["scheduled_change"] = nil
	}
	return body
}

type planChangeSubscription struct {
	SubscriptionID  string
	PriceID         string
	Status          string
	CancelScheduled bool
}

// loadPlanChangeSubscription returns the workspace's live Paddle subscription,
// or ErrNoSubscription when there is none (no row, a granted or promo plan, an
// ended subscription). errLegacyBilling is a live subscription Paddle cannot
// change.
func loadPlanChangeSubscription(ctx context.Context, workspaceID string) (planChangeSubscription, error) {
	var s planChangeSubscription
	var customerID string
	err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(stripe_customer_id,''), COALESCE(stripe_subscription_id,''),
		       COALESCE(stripe_price_id,''), COALESCE(status,''), COALESCE(cancel_at_period_end,false)
		  FROM subscriptions WHERE workspace_id = $1::uuid`, workspaceID).
		Scan(&customerID, &s.SubscriptionID, &s.PriceID, &s.Status, &s.CancelScheduled)
	if errors.Is(err, pgx.ErrNoRows) {
		return s, ErrNoSubscription
	}
	if err != nil {
		return s, err
	}
	if strings.TrimSpace(s.SubscriptionID) == "" || !paddleLiveStatus(s.Status) {
		return s, ErrNoSubscription
	}
	// Stripe ids also start sub_; Paddle's customer is ctm_ and its prices pri_.
	if !strings.HasPrefix(customerID, "ctm_") && !strings.HasPrefix(s.PriceID, "pri_") {
		return s, errLegacyBilling
	}
	return s, nil
}

var errLegacyBilling = errors.New("subscription is not billed by Paddle")

// planChangePreview is what the confirm step shows. Amounts are in the
// currency's lowest unit (cents), as Paddle sends them.
type planChangePreview struct {
	Plan     string `json:"plan"`
	PlanName string `json:"plan_name"`
	Interval string `json:"interval,omitempty"`
	// Action is "charge" (AmountMinor is taken now) or "credit" (it goes to the
	// customer's Paddle balance).
	Action         string `json:"action"`
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	RecurringMinor int64  `json:"recurring_minor"`
	NextBilledAt   string `json:"next_billed_at,omitempty"`
}

// paddlePreviewResponse is the part of PATCH /subscriptions/{id}/preview used.
type paddlePreviewResponse struct {
	Data struct {
		CurrencyCode                string `json:"currency_code"`
		NextBilledAt                string `json:"next_billed_at"`
		RecurringTransactionDetails *struct {
			Totals struct {
				GrandTotal string `json:"grand_total"`
			} `json:"totals"`
		} `json:"recurring_transaction_details"`
		UpdateSummary *struct {
			Result struct {
				Action       string `json:"action"`
				Amount       string `json:"amount"`
				CurrencyCode string `json:"currency_code"`
			} `json:"result"`
		} `json:"update_summary"`
	} `json:"data"`
}

func (p *paddlePreviewResponse) summary() planChangePreview {
	out := planChangePreview{
		Currency:     strings.ToUpper(strings.TrimSpace(p.Data.CurrencyCode)),
		NextBilledAt: strings.TrimSpace(p.Data.NextBilledAt),
	}
	if s := p.Data.UpdateSummary; s != nil {
		out.Action = strings.TrimSpace(s.Result.Action)
		out.AmountMinor = minorUnits(s.Result.Amount)
		if c := strings.TrimSpace(s.Result.CurrencyCode); c != "" {
			out.Currency = strings.ToUpper(c)
		}
	}
	if rt := p.Data.RecurringTransactionDetails; rt != nil {
		out.RecurringMinor = minorUnits(rt.Totals.GrandTotal)
	}
	return out
}

// minorUnits reads Paddle's amount string ("2000", credits "-2000") as a size.
func minorUnits(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0
	}
	if n < 0 {
		return -n
	}
	return n
}

// planChangeCode maps a failed Paddle call to a planChangeMessages code. Only a
// 4xx answer means Paddle refused and changed nothing; a timeout or a 5xx may
// still have applied, so the customer is asked to check before retrying.
func planChangeCode(err error) string {
	if errors.Is(err, ErrPaddleNotConfigured) {
		return "unavailable"
	}
	var apiErr *paddleAPIError
	if !errors.As(err, &apiErr) || apiErr.Status >= 500 {
		return "unconfirmed"
	}
	code := strings.ToLower(apiErr.Code)
	switch {
	case code == "subscription_locked_pending_changes":
		return "pending_change"
	case strings.Contains(code, "past_due"):
		return "past_due"
	case strings.Contains(code, "payment"), strings.Contains(code, "declin"):
		return "declined"
	}
	return "failed"
}

func planChangeStatus(code string) int {
	switch code {
	case "unavailable":
		return http.StatusServiceUnavailable
	case "declined":
		return http.StatusPaymentRequired
	case "pending_change", "past_due":
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

// HandleChangePlan implements POST /api/billing/change-plan.
func HandleChangePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if uid, _ := r.Context().Value(auth.UserIDKey).(string); uid == "" {
		httpjson.Write(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	var req struct {
		WorkspaceID      string `json:"workspace_id"`
		WorkspaceIDCamel string `json:"workspaceId"`
		PriceID          string `json:"price_id"`
		PriceIDCamel     string `json:"priceId"`
		Confirm          bool   `json:"confirm"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		httpjson.Write(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON body"})
		return
	}
	ws := strings.TrimSpace(req.WorkspaceID)
	if ws == "" {
		ws = strings.TrimSpace(req.WorkspaceIDCamel)
	}
	price := strings.TrimSpace(req.PriceID)
	if price == "" {
		price = strings.TrimSpace(req.PriceIDCamel)
	}
	// Admins only, like checkout, manage and cancel.
	if !wsauth.Require(w, r, ws, "admin") {
		return
	}
	newPlan := paddlePlanForPrice(price)
	if newPlan == "" {
		writePlanChangeRefusal(w, http.StatusBadRequest, "unknown_price")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()

	sub, err := loadPlanChangeSubscription(ctx, ws)
	switch {
	case errors.Is(err, ErrNoSubscription):
		writePlanChangeRefusal(w, http.StatusNotFound, "no_subscription")
		return
	case errors.Is(err, errLegacyBilling):
		writePlanChangeRefusal(w, http.StatusConflict, "legacy_billing")
		return
	case err != nil:
		logger.Error("billing change-plan: load subscription", zap.Error(err), zap.String("workspace", ws))
		httpjson.Write(w, http.StatusInternalServerError, map[string]string{"error": "Could not load the subscription. Please try again."})
		return
	}
	// Paddle refuses any change to a past_due subscription.
	if sub.Status == "past_due" {
		writePlanChangeRefusal(w, http.StatusConflict, "past_due")
		return
	}
	if code := planChangeProblem(sub.PriceID, price); code != "" {
		writePlanChangeRefusal(w, http.StatusConflict, code)
		return
	}
	if paddleAPIKey() == "" {
		logger.Error("billing change-plan: PADDLE_API_KEY not set; a paying workspace cannot upgrade",
			zap.String("workspace", ws))
		writePlanChangeRefusal(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	// Each call reaches Paddle's API, which limits the whole account.
	if !cache.AllowN(ctx, "billing:change-plan:"+ws, 20, time.Hour) {
		writePlanChangeRefusal(w, http.StatusTooManyRequests, "rate_limited")
		return
	}

	body := planChangeBody(price, sub.CancelScheduled)
	path := "/subscriptions/" + url.PathEscape(sub.SubscriptionID)
	interval := ""
	if p := priceForPaddlePrice(price); p != nil {
		interval = p.Interval
	}

	if !req.Confirm {
		var out paddlePreviewResponse
		if err := paddleDo(ctx, paddleChargeClient, http.MethodPatch, path+"/preview", body, &out); err != nil {
			code := planChangeCode(err)
			logger.Warn("billing change-plan: preview", zap.Error(err), zap.String("workspace", ws), zap.String("code", code))
			if code == "unconfirmed" {
				code = "failed" // a preview changes nothing
			}
			writePlanChangeRefusal(w, planChangeStatus(code), code)
			return
		}
		preview := out.summary()
		preview.Plan, preview.PlanName, preview.Interval = newPlan, saas.PlanDisplayName(newPlan), interval
		httpjson.Write(w, http.StatusOK, map[string]any{"preview": preview})
		return
	}

	var ev paddleEvent
	if err := paddleDo(ctx, paddleChargeClient, http.MethodPatch, path, body, &ev); err != nil {
		code := planChangeCode(err)
		logger.Error("billing change-plan: update", zap.Error(err), zap.String("workspace", ws),
			zap.String("subscription", sub.SubscriptionID), zap.String("price", price), zap.String("code", code))
		writePlanChangeRefusal(w, planChangeStatus(code), code)
		return
	}
	logger.Info("billing change-plan: subscription changed", zap.String("workspace", ws),
		zap.String("subscription", sub.SubscriptionID), zap.String("from_price", sub.PriceID), zap.String("to_price", price))
	// Record it now, so the new plan shows without waiting for Paddle's
	// subscription.updated webhook, which records the same thing again.
	if ev.Data.ID == sub.SubscriptionID {
		ev.EventType = "subscription.plan_changed"
		if err := paddleUpsertSubscription(ctx, &ev); err != nil {
			logger.Error("billing change-plan: record the change; the webhook will", zap.Error(err), zap.String("workspace", ws))
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]any{
		"changed": true, "plan": newPlan, "plan_name": saas.PlanDisplayName(newPlan), "status": ev.Data.Status,
	})
}
