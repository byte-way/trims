package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// Paddle billing (merchant of record). Checkout is opened client-side with
// Paddle.js; the server only needs to receive Paddle's signed webhook and
// update the workspace's plan.
//
// Env:
//
//	PADDLE_WEBHOOK_SECRET     notification destination secret (pdl_ntfset_...)
//	PADDLE_PRICE_PRO_MONTHLY  pri_..., plan "pro"
//	PADDLE_PRICE_PRO_ANNUAL   pri_..., plan "pro"
//	PADDLE_PRICE_INT_MONTHLY  pri_..., plan "intermediate" (Business)
//	PADDLE_PRICE_INT_ANNUAL   pri_..., plan "intermediate" (Business)
//	PADDLE_PRICE_ADV_MONTHLY  pri_..., plan "advanced" (Premium)
//	PADDLE_PRICE_ADV_ANNUAL   pri_..., plan "advanced" (Premium)
//
// Route: POST /api/billing/paddle/webhook

// paddlePlanForPrice maps a Paddle price ID to an internal plan name, or ""
// when the price is not one we sell.
//
// There is no fallback to custom_data.plan: the browser sets it
// when it opens the checkout (web/src/lib/paddle.ts), so a checkout for the
// cheapest price could claim any plan. An unset env var must not match an empty
// price id either, or an event without items would map to "pro". The live Pro,
// Business and Premium price ids are recognised without env vars, as in
// priceForPaddlePrice, because only the frontend is configured with them.
func paddlePlanForPrice(priceID string) string {
	priceID = strings.TrimSpace(priceID)
	if priceID == "" {
		return ""
	}
	env := func(name string) bool {
		v := strings.TrimSpace(os.Getenv(name))
		return v != "" && v == priceID
	}
	plan := ""
	switch {
	case env("PADDLE_PRICE_PRO_MONTHLY"), env("PADDLE_PRICE_PRO_ANNUAL"),
		priceID == livePaddlePriceProMonthly, priceID == livePaddlePriceProAnnual:
		plan = "pro"
	case env("PADDLE_PRICE_INT_MONTHLY"), env("PADDLE_PRICE_INT_ANNUAL"),
		priceID == livePaddlePriceIntMonthly, priceID == livePaddlePriceIntAnnual:
		plan = "intermediate"
	case env("PADDLE_PRICE_ADV_MONTHLY"), env("PADDLE_PRICE_ADV_ANNUAL"),
		priceID == livePaddlePriceAdvMonthly, priceID == livePaddlePriceAdvAnnual:
		plan = "advanced"
	}
	// Only a real paid plan from the plan table may come out of here.
	if _, ok := planLimitsMap[plan]; !ok || plan == "basic" {
		return ""
	}
	return plan
}

// paddleWebhookTolerance is how far the Paddle-Signature ts may be from now.
// Paddle signs every delivery, retries included, with a fresh ts, so a real
// delivery is always current and an older signed body is a replay.
const paddleWebhookTolerance = 5 * time.Minute

// paddleEventSeenTTL outlives Paddle's live retry window (about 3 days), so a
// redelivery of an event that was already applied is acknowledged without being
// applied again. Applied late, an old subscription.updated would switch a
// canceled plan back on.
const paddleEventSeenTTL = 4 * 24 * time.Hour

const paddleEventSeenPrefix = "paddle:webhook:event:"

var paddleUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// paddleLiveStatus reports whether a subscription status carries entitlements.
func paddleLiveStatus(status string) bool {
	switch status {
	case "active", "trialing", "past_due":
		return true
	}
	return false
}

// paddleEvent is the subset of a Paddle Billing webhook we consume.
type paddleEvent struct {
	EventID   string `json:"event_id"`
	EventType string `json:"event_type"`
	Data      struct {
		ID         string         `json:"id"`     // sub_...
		Status     string         `json:"status"` // active | canceled | past_due | trialing
		CustomerID string         `json:"customer_id"`
		CustomData map[string]any `json:"custom_data"`
		Items      []struct {
			Price struct {
				ID string `json:"id"`
			} `json:"price"`
		} `json:"items"`
		CurrentBillingPeriod struct {
			EndsAt string `json:"ends_at"`
		} `json:"current_billing_period"`
		// Set when a cancellation is scheduled for the end of the period
		// (POST /api/billing/cancel, or the customer canceling in the portal).
		ScheduledChange *struct {
			Action      string `json:"action"`
			EffectiveAt string `json:"effective_at"`
		} `json:"scheduled_change"`
	} `json:"data"`
}

func (e *paddleEvent) firstPriceID() string {
	if len(e.Data.Items) > 0 {
		return e.Data.Items[0].Price.ID
	}
	return ""
}

func (e *paddleEvent) customString(key string) string {
	if e.Data.CustomData == nil {
		return ""
	}
	if v, ok := e.Data.CustomData[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// HandlePaddleWebhook implements POST /api/billing/paddle/webhook.
func HandlePaddleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 262144))
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}

	secret := os.Getenv("PADDLE_WEBHOOK_SECRET")
	if secret == "" {
		logger.Error("PADDLE_WEBHOOK_SECRET not set: rejecting webhook")
		http.Error(w, `{"error":"webhook not configured"}`, http.StatusServiceUnavailable)
		return
	}
	if !verifyPaddleSignature(body, r.Header.Get("Paddle-Signature"), secret, time.Now()) {
		logger.Error("Paddle webhook signature verification failed")
		http.Error(w, `{"error":"invalid signature"}`, http.StatusUnauthorized)
		return
	}

	var ev paddleEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}

	ctx, cancel := db.WithTimeout(context.Background())
	defer cancel()

	// Second replay guard, inside the ts window: an event id is applied once.
	// Without Redis this check is skipped and the ts window still applies.
	seenKey := ""
	if id := strings.TrimSpace(ev.EventID); id != "" {
		seenKey = paddleEventSeenPrefix + id
		if v, _ := cache.GetString(ctx, seenKey); v != "" {
			logger.Info("paddle event already processed", zap.String("event_id", id), zap.String("type", ev.EventType))
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"received":true,"duplicate":true}`))
			return
		}
	}

	var procErr error
	switch ev.EventType {
	// subscription.past_due is handled here rather than left to the default case.
	// It carries status "past_due", which the upsert records; entitlements then
	// survive for the dunning grace window (see saas.PastDueGraceDays) instead of
	// ending on the first failed charge. Paddle normally also sends
	// subscription.updated for the same transition, but relying on that would make
	// correct behaviour depend on which of two events happens to arrive.
	case "subscription.created", "subscription.activated", "subscription.updated",
		"subscription.resumed", "subscription.past_due":
		procErr = paddleUpsertSubscription(ctx, &ev)
	case "subscription.canceled", "subscription.paused":
		procErr = paddleCancelSubscription(ctx, &ev)
	default:
		logger.Info("unhandled paddle event", zap.String("type", ev.EventType))
	}
	if procErr != nil {
		// Database trouble. A non-2xx makes Paddle retry, where a 2xx would drop the
		// event for good. Refusals (unknown price, wrong workspace) are not errors:
		// retrying them cannot help.
		logger.Error("paddle: failed to apply event", zap.String("event_id", ev.EventID),
			zap.String("type", ev.EventType), zap.Error(procErr))
		http.Error(w, `{"error":"processing failed"}`, http.StatusInternalServerError)
		return
	}
	if seenKey != "" {
		_ = cache.SetEx(ctx, seenKey, "1", paddleEventSeenTTL)
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"received":true}`))
}

// paddleWorkspaceForSubscription returns the workspace whose row already holds
// this Paddle subscription id, or "" when none does.
func paddleWorkspaceForSubscription(ctx context.Context, subscriptionID string) (string, error) {
	subscriptionID = strings.TrimSpace(subscriptionID)
	if subscriptionID == "" {
		return "", nil
	}
	var wsID string
	err := db.Pool.QueryRow(ctx,
		`SELECT workspace_id::text FROM subscriptions WHERE stripe_subscription_id = $1 LIMIT 1`,
		subscriptionID).Scan(&wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return wsID, err
}

// paddleBindWorkspace picks the workspace for a subscription no row holds yet.
//
// custom_data.workspace_id is set by the browser that opened the checkout, so
// it is a claim, not proof. Anyone with a Paddle subscription of their own
// could name another workspace and overwrite its billing row (its customer and
// subscription ids, which "Manage billing" and "Cancel" then act on). The first
// binding is therefore refused when that workspace already has a live Paddle
// subscription from a different Paddle customer, or when this event has no
// known price or no live status (it would grant nothing). Returns "" when
// refused; the reason is logged.
//
// superseded is the live subscription of the same customer that this one takes
// the workspace from, for the caller to cancel (see paddleBindDecision).
func paddleBindWorkspace(ctx context.Context, ev *paddleEvent, plan, status string) (wsID, superseded string, err error) {
	wsID = ev.customString("workspace_id")
	subID := strings.TrimSpace(ev.Data.ID)
	refuse := func(reason string) (string, string, error) {
		logger.Error("paddle: not binding subscription to workspace: "+reason,
			zap.String("subscription", subID), zap.String("workspace", wsID),
			zap.String("price", ev.firstPriceID()), zap.String("status", status))
		return "", "", nil
	}
	switch {
	case wsID == "":
		return refuse("custom_data.workspace_id missing")
	case !paddleUUIDRe.MatchString(wsID):
		return refuse("custom_data.workspace_id is not a workspace id")
	case plan == "":
		return refuse("unknown price id")
	case !paddleLiveStatus(status):
		return refuse("subscription is not live")
	}
	var exists bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1::uuid AND deleted_at IS NULL)`, wsID).Scan(&exists); err != nil {
		return "", "", err
	}
	if !exists {
		return refuse("workspace does not exist")
	}
	var curSub, curCustomer, curStatus string
	err = db.Pool.QueryRow(ctx, `
		SELECT COALESCE(stripe_subscription_id, ''), COALESCE(stripe_customer_id, ''), COALESCE(status, '')
		  FROM subscriptions WHERE workspace_id = $1::uuid`, wsID).Scan(&curSub, &curCustomer, &curStatus)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", "", err
	}
	superseded, reason := paddleBindDecision(curSub, curCustomer, curStatus, subID, ev.Data.CustomerID, ev.EventType)
	if reason != "" {
		return refuse(reason)
	}
	return wsID, superseded, nil
}

// paddleBindDecision decides whether a subscription that no row holds yet may
// take a workspace whose row holds curSub. reason is "" when it may; superseded
// is then the live subscription it replaces, if any.
//
// A live subscription of another Paddle customer is never replaced. One of the
// same customer is a second subscription for this workspace, from a checkout
// opened while the first was live, and only the new one's creation may take
// over. A later event of the older one, such as its renewal, must not bind it
// back, or the workspace would flip between the two while both kept billing.
func paddleBindDecision(curSub, curCustomer, curStatus, subID, customerID, eventType string) (superseded, reason string) {
	if curSub == "" || curSub == subID || !paddleLiveStatus(curStatus) {
		return "", ""
	}
	if curCustomer == "" || curCustomer != strings.TrimSpace(customerID) {
		return "", "workspace already has a live subscription from another Paddle customer"
	}
	switch eventType {
	case "subscription.created", "subscription.activated":
		return curSub, ""
	}
	return "", "workspace already moved to another live subscription from this customer"
}

// cancelSupersededSubscription stops the subscription a workspace just moved
// off, at the end of the period it has paid for, so it never bills again. Both
// were charged for the current period; the warning names them for a refund.
func cancelSupersededSubscription(workspaceID, oldSubID, newSubID string) {
	fields := []zap.Field{zap.String("workspace", workspaceID),
		zap.String("old_subscription", oldSubID), zap.String("new_subscription", newSubID)}
	if paddleAPIKey() == "" {
		logger.Error("paddle: workspace has two live subscriptions and PADDLE_API_KEY is unset; cancel the old one in the Paddle dashboard", fields...)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	at, err := paddleCancel(ctx, oldSubID, "next_billing_period")
	if err != nil {
		logger.Error("paddle: could not cancel a superseded subscription; cancel it in the Paddle dashboard",
			append(fields, zap.Error(err))...)
		return
	}
	logger.Warn("paddle: canceled a superseded subscription at its period end; both were charged for this period, consider a refund",
		append(fields, zap.Time("effective_at", at))...)
}

func paddleUpsertSubscription(ctx context.Context, ev *paddleEvent) error {
	status := paddleStoredStatus(ev.Data.Status)
	plan := paddlePlanForPrice(ev.firstPriceID())
	if claimed := ev.customString("plan"); claimed != "" && claimed != plan {
		// custom_data.plan is informational only; never used for entitlement.
		logger.Warn("paddle: custom_data.plan differs from the plan of the price",
			zap.String("claimed", claimed), zap.String("plan", plan), zap.String("price", ev.firstPriceID()))
	}

	// A subscription already bound to a workspace stays with that workspace;
	// custom_data is only consulted for the first binding.
	wsID, err := paddleWorkspaceForSubscription(ctx, ev.Data.ID)
	if err != nil {
		return err
	}
	superseded := ""
	if wsID == "" {
		if wsID, superseded, err = paddleBindWorkspace(ctx, ev, plan, status); err != nil || wsID == "" {
			return err
		}
	} else if paddleLiveStatus(status) {
		// A late delivery must not bring an ended subscription back. Event-id
		// dedupe only stops the same event twice; an older subscription.updated
		// retried after the cancellation is a different event. Paddle is asked
		// when it can be: a paused subscription that was resumed is live there.
		var stored string
		if err := db.Pool.QueryRow(ctx,
			`SELECT COALESCE(status,'') FROM subscriptions WHERE workspace_id = $1 AND stripe_subscription_id = $2`,
			wsID, ev.Data.ID).Scan(&stored); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if (stored == "canceled" || stored == "expired") && paddleConfirmsEnded(ctx, ev.Data.ID) {
			logger.Warn("paddle: ignoring a late event for a subscription Paddle reports as ended",
				zap.String("subscription", ev.Data.ID), zap.String("type", ev.EventType), zap.String("status", status))
			return nil
		}
	}
	if plan == "" {
		// Bound subscription moved to a price we don't know (e.g. a custom
		// price): keep the stored plan, still record status and period.
		logger.Warn("paddle: unknown price on a bound subscription; keeping the stored plan",
			zap.String("subscription", ev.Data.ID), zap.String("price", ev.firstPriceID()))
	}
	// Treat trialing/active as an unlocked plan; anything else stays but the
	// GET billing endpoint surfaces the raw status.
	var periodEnd *time.Time
	if ev.Data.CurrentBillingPeriod.EndsAt != "" {
		if t, err := time.Parse(time.RFC3339, ev.Data.CurrentBillingPeriod.EndsAt); err == nil {
			periodEnd = &t
		}
	}

	cancelScheduled := ev.Data.ScheduledChange != nil && ev.Data.ScheduledChange.Action == "cancel"

	// Reuse the generic stripe_* text columns to store Paddle IDs so the
	// existing schema and GET /api/billing keep working unchanged. These ids are
	// what POST /api/billing/manage and /cancel act on. NULLIF/COALESCE keeps a
	// stored id when an event arrives without one.
	// plan stays as stored when this price is unknown ($5 = ''). The INSERT
	// branch only runs for a first binding, which paddleBindWorkspace refuses
	// without a known price, so it never writes an empty plan.
	_, err = db.Pool.Exec(ctx, `
		INSERT INTO subscriptions (id, workspace_id, stripe_customer_id, stripe_subscription_id, stripe_price_id, plan, status, current_period_end, cancel_at_period_end, created_at)
		VALUES (gen_random_uuid(), $1, NULLIF($2,''), NULLIF($3,''), NULLIF($4,''), $5, $6, $7, $8, NOW())
		ON CONFLICT (workspace_id)
		DO UPDATE SET stripe_customer_id = COALESCE(NULLIF($2,''), subscriptions.stripe_customer_id),
		              stripe_subscription_id = COALESCE(NULLIF($3,''), subscriptions.stripe_subscription_id),
		              stripe_price_id = COALESCE(NULLIF($4,''), subscriptions.stripe_price_id),
		              plan = COALESCE(NULLIF($5,''), subscriptions.plan), status = $6,
		              current_period_end = COALESCE($7, subscriptions.current_period_end), cancel_at_period_end = $8,
		              updated_at = NOW()`,
		wsID, ev.Data.CustomerID, ev.Data.ID, ev.firstPriceID(), plan, status, periodEnd, cancelScheduled)
	if err != nil {
		return err
	}
	// workspaces.plan follows the entitlement, not the price. Paddle sends
	// subscription.updated (status canceled) alongside subscription.canceled, in
	// either order. This wrote the paid plan whatever the status, so whenever the
	// update landed second, a canceled workspace was back on "Pro" in every
	// screen that reads the column, while its features were (correctly) gone.
	if wsPlan := workspacePlanForStatus(plan, status, periodEnd, time.Now()); wsPlan != "" {
		if _, err := db.Pool.Exec(ctx, `UPDATE workspaces SET plan = $1 WHERE id = $2`, wsPlan, wsID); err != nil {
			return err
		}
	}
	invalidateWorkspacePlanCache(ctx, wsID)
	logger.Info("paddle subscription updated", zap.String("workspace", wsID), zap.String("plan", plan), zap.String("status", status))
	if superseded != "" {
		// Only once the new subscription is stored, and off the webhook's clock:
		// Paddle wants its answer within seconds.
		go cancelSupersededSubscription(wsID, superseded, ev.Data.ID)
	}
	return nil
}

// paddleStoredStatus maps a Paddle subscription status to the stored one.
// subscriptions.status allows active, trialing, past_due, canceled and expired.
// A paused subscription grants nothing and is stored as canceled, as the
// subscription.paused event already is; storing "paused" failed that CHECK,
// returned 500, and Paddle retried the delivery for days. A resumed one
// arrives as active again.
func paddleStoredStatus(status string) string {
	switch status = strings.TrimSpace(status); status {
	case "":
		return "active"
	case "paused":
		return "canceled"
	}
	return status
}

// workspacePlanForStatus is the plan to write to workspaces.plan for a
// subscription with this plan, stored status and period end: the plan while it
// is granted (the same rules as saas.GetWorkspacePlan, past_due grace window
// included), the free plan ('basic') once it is not. "" (an unknown price on a
// live subscription) means keep the stored plan.
func workspacePlanForStatus(plan, status string, periodEnd *time.Time, now time.Time) string {
	switch status {
	case "active", "trialing":
		return plan
	case "past_due":
		grace := saas.PastDueGraceDays()
		if grace > 0 && (periodEnd == nil || periodEnd.After(now.AddDate(0, 0, -grace))) {
			return plan
		}
	}
	return "basic"
}

func paddleCancelSubscription(ctx context.Context, ev *paddleEvent) error {
	// Only the workspace that holds this subscription id is canceled.
	// custom_data.workspace_id is set by the browser at checkout, so trusting it
	// would let a customer cancel a subscription of their own while naming another
	// workspace, and would downgrade a workspace that has moved to a newer
	// subscription.
	wsID, err := paddleWorkspaceForSubscription(ctx, ev.Data.ID)
	if err != nil {
		return err
	}
	if wsID == "" {
		logger.Warn("paddle cancel event for a subscription no workspace holds",
			zap.String("subscription", ev.Data.ID))
		return nil
	}
	// Keep the ids (manage/portal still works for a canceled customer) and stop
	// reporting a pending cancellation once it has happened.
	if _, err := db.Pool.Exec(ctx, `UPDATE subscriptions SET status = 'canceled', cancel_at_period_end = false, updated_at = NOW() WHERE workspace_id = $1 AND stripe_subscription_id = $2`, wsID, ev.Data.ID); err != nil {
		return err
	}
	if _, err := db.Pool.Exec(ctx, `UPDATE workspaces SET plan = 'basic' WHERE id = $1`, wsID); err != nil {
		return err
	}
	invalidateWorkspacePlanCache(ctx, wsID)
	logger.Info("paddle subscription canceled", zap.String("workspace", wsID))
	return nil
}

// verifyPaddleSignature validates the `Paddle-Signature: ts=...;h1=...` header.
// signed_payload = `${ts}:${rawBody}` , HMAC-SHA256 with the destination secret.
// ts must be within paddleWebhookTolerance of now, so a captured delivery
// cannot be replayed later.
func verifyPaddleSignature(payload []byte, sigHeader, secret string, now time.Time) bool {
	if sigHeader == "" || secret == "" {
		return false
	}
	var ts, h1 string
	for _, part := range strings.Split(sigHeader, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch strings.TrimSpace(kv[0]) {
		case "ts":
			ts = strings.TrimSpace(kv[1])
		case "h1":
			h1 = strings.TrimSpace(kv[1])
		}
	}
	if ts == "" || h1 == "" {
		return false
	}
	tsUnix, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return false
	}
	if age := now.Sub(time.Unix(tsUnix, 0)); age > paddleWebhookTolerance || age < -paddleWebhookTolerance {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte(":"))
	mac.Write(payload)
	expected := hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(h1))
}
