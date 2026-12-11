package billing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// Paddle billing API (server-side calls).
//
// Env:
//
//	PADDLE_API_KEY   server-side API key (pdl_live_apikey_... / pdl_sdbx_apikey_...)
//	PADDLE_ENV       "sandbox" or "production". When unset, a key containing
//	                 "_sdbx_" selects sandbox, anything else production.
//	PADDLE_API_BASE  optional full override of the API origin (tests).
//
// Routes (authed, admin of the workspace):
//
//	POST /api/billing/manage {workspace_id}       {"url": "<customer portal URL>"}
//	POST /api/billing/cancel {workspace_id}       {"status":"canceled","effective_at":"RFC3339"}
//	POST /api/billing/change-plan {workspace_id, price_id, confirm}, see paddle_change.go
//
// Paddle ids are stored in the subscriptions table's legacy stripe_* columns
// (see paddleUpsertSubscription): stripe_customer_id = ctm_...,
// stripe_subscription_id = sub_..., stripe_price_id = pri_....

// ErrSubscriptionDetailsMissing means the workspace has a subscription row but
// not the Paddle ids needed to act on it (rows written before the webhook
// stored them, or granted/promo plans with no provider subscription).
var ErrSubscriptionDetailsMissing = errors.New("subscription details not available")

// ErrNoSubscription means the workspace has nothing to manage or cancel.
var ErrNoSubscription = errors.New("no subscription")

// ErrPaddleNotConfigured means PADDLE_API_KEY is unset.
var ErrPaddleNotConfigured = errors.New("paddle API not configured")

var paddleHTTPClient = &http.Client{Timeout: 15 * time.Second}

func paddleAPIKey() string { return strings.TrimSpace(os.Getenv("PADDLE_API_KEY")) }

func paddleAPIBase() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("PADDLE_API_BASE")), "/"); v != "" {
		return v
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PADDLE_ENV"))) {
	case "sandbox":
		return "https://sandbox-api.paddle.com"
	case "production", "live":
		return "https://api.paddle.com"
	}
	if strings.Contains(paddleAPIKey(), "_sdbx_") {
		return "https://sandbox-api.paddle.com"
	}
	return "https://api.paddle.com"
}

// paddleAPIError is a non-2xx response from Paddle.
type paddleAPIError struct {
	Status int
	Code   string
	Detail string
}

func (e *paddleAPIError) Error() string {
	return fmt.Sprintf("paddle API %d %s: %s", e.Status, e.Code, e.Detail)
}

func paddleRequest(ctx context.Context, method, path string, body any, out any) error {
	return paddleDo(ctx, paddleHTTPClient, method, path, body, out)
}

// paddleDo is paddleRequest with a chosen client. A plan change that charges the
// card answers only after Paddle's payment attempt, which can outlast the 15s
// default (see paddleChargeClient).
func paddleDo(ctx context.Context, client *http.Client, method, path string, body any, out any) error {
	key := paddleAPIKey()
	if key == "" {
		return ErrPaddleNotConfigured
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, paddleAPIBase()+path, rdr)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error struct {
				Code   string `json:"code"`
				Detail string `json:"detail"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return &paddleAPIError{Status: resp.StatusCode, Code: e.Error.Code, Detail: e.Error.Detail}
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

type paddleSubscription struct {
	ID              string `json:"id"`
	Status          string `json:"status"`
	CanceledAt      string `json:"canceled_at"`
	ScheduledChange *struct {
		Action      string `json:"action"`
		EffectiveAt string `json:"effective_at"`
	} `json:"scheduled_change"`
	CurrentBillingPeriod *struct {
		EndsAt string `json:"ends_at"`
	} `json:"current_billing_period"`
}

// workspacePaddleIDs loads the Paddle customer / subscription ids for a
// workspace. Returns ErrNoSubscription when there is no row, and
// ErrSubscriptionDetailsMissing when the row is not provider-backed by Paddle.
func workspacePaddleIDs(ctx context.Context, workspaceID string) (customerID, subscriptionID, status string, err error) {
	var priceID string
	err = db.Pool.QueryRow(ctx, `
		SELECT COALESCE(stripe_customer_id,''), COALESCE(stripe_subscription_id,''),
		       COALESCE(stripe_price_id,''), COALESCE(status,'')
		  FROM subscriptions WHERE workspace_id = $1::uuid`, workspaceID).
		Scan(&customerID, &subscriptionID, &priceID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", "", ErrNoSubscription
	}
	if err != nil {
		return "", "", "", err
	}
	// Paddle customer ids are ctm_..., price ids pri_.... A Stripe-era row (cus_...)
	// or a granted plan with no provider ids cannot be acted on through Paddle.
	isPaddle := strings.HasPrefix(customerID, "ctm_") || strings.HasPrefix(priceID, "pri_")
	if subscriptionID == "" && customerID == "" {
		return "", "", status, ErrSubscriptionDetailsMissing
	}
	if !isPaddle {
		return "", "", status, ErrSubscriptionDetailsMissing
	}
	return customerID, subscriptionID, status, nil
}

// PaddlePortalURL creates a Paddle customer portal session and returns its
// overview URL.
func PaddlePortalURL(ctx context.Context, customerID, subscriptionID string) (string, error) {
	if customerID == "" {
		return "", ErrSubscriptionDetailsMissing
	}
	body := map[string]any{}
	if subscriptionID != "" {
		body["subscription_ids"] = []string{subscriptionID}
	}
	var out struct {
		Data struct {
			URLs struct {
				General struct {
					Overview string `json:"overview"`
				} `json:"general"`
			} `json:"urls"`
		} `json:"data"`
	}
	if err := paddleRequest(ctx, http.MethodPost, "/customers/"+customerID+"/portal-sessions", body, &out); err != nil {
		return "", err
	}
	if out.Data.URLs.General.Overview == "" {
		return "", errors.New("paddle portal session returned no URL")
	}
	return out.Data.URLs.General.Overview, nil
}

// paddleCancel cancels a subscription. effectiveFrom is "next_billing_period"
// or "immediately". Returns when the cancellation takes effect.
func paddleCancel(ctx context.Context, subscriptionID, effectiveFrom string) (time.Time, error) {
	var out struct {
		Data paddleSubscription `json:"data"`
	}
	err := paddleRequest(ctx, http.MethodPost, "/subscriptions/"+subscriptionID+"/cancel",
		map[string]string{"effective_from": effectiveFrom}, &out)
	if err != nil {
		// Already canceled (or cancel already scheduled) is not a failure for us.
		var cur struct {
			Data paddleSubscription `json:"data"`
		}
		if gerr := paddleRequest(ctx, http.MethodGet, "/subscriptions/"+subscriptionID, nil, &cur); gerr == nil {
			if cur.Data.Status == "canceled" {
				return parseOr(cur.Data.CanceledAt, time.Now().UTC()), nil
			}
			if effectiveFrom == "next_billing_period" && cur.Data.ScheduledChange != nil && cur.Data.ScheduledChange.Action == "cancel" {
				return parseOr(cur.Data.ScheduledChange.EffectiveAt, time.Now().UTC()), nil
			}
		}
		return time.Time{}, err
	}
	d := out.Data
	if d.Status == "canceled" {
		return parseOr(d.CanceledAt, time.Now().UTC()), nil
	}
	if d.ScheduledChange != nil && d.ScheduledChange.EffectiveAt != "" {
		return parseOr(d.ScheduledChange.EffectiveAt, time.Now().UTC()), nil
	}
	if d.CurrentBillingPeriod != nil && d.CurrentBillingPeriod.EndsAt != "" {
		return parseOr(d.CurrentBillingPeriod.EndsAt, time.Now().UTC()), nil
	}
	return time.Now().UTC(), nil
}

func parseOr(s string, def time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(s)); err == nil {
		return t.UTC()
	}
	return def
}

// cancelWorkspaceSubscription cancels the workspace's Paddle subscription.
//
// immediately=false schedules it for the end of the paid period (customer keeps
// the plan until then); immediately=true ends it now and drops the workspace to
// the free plan locally without waiting for the webhook.
//
// Returns the time the cancellation takes effect and whether it is still
// scheduled (in the future). ErrNoSubscription / ErrSubscriptionDetailsMissing
// mean there is nothing Paddle can act on.
func cancelWorkspaceSubscription(ctx context.Context, workspaceID string, immediately bool) (time.Time, bool, error) {
	if db.Pool == nil {
		return time.Time{}, false, errors.New("database unavailable")
	}
	_, subID, status, err := workspacePaddleIDs(ctx, workspaceID)
	if err != nil {
		return time.Time{}, false, err
	}
	if subID == "" {
		return time.Time{}, false, ErrSubscriptionDetailsMissing
	}
	if status == "canceled" || status == "expired" {
		return time.Now().UTC(), false, nil
	}
	effective := "next_billing_period"
	if immediately {
		effective = "immediately"
	}
	at, err := paddleCancel(ctx, subID, effective)
	if err != nil {
		return time.Time{}, false, err
	}
	scheduled := !immediately && at.After(time.Now())
	if !scheduled {
		// current_period_end records when the paid period ended, for the
		// billing page's "ended on" date.
		_, _ = db.Pool.Exec(ctx, `UPDATE subscriptions SET status = 'canceled', cancel_at_period_end = false,
		        current_period_end = LEAST(COALESCE(current_period_end, $2), $2), updated_at = NOW()
		  WHERE workspace_id = $1::uuid`, workspaceID, at)
		_, _ = db.Pool.Exec(ctx, `UPDATE workspaces SET plan = 'basic' WHERE id = $1::uuid`, workspaceID)
	} else {
		// The status stays active until Paddle's subscription.canceled webhook
		// at the period end; cancel_at_period_end marks the scheduled cancel.
		_, _ = db.Pool.Exec(ctx, `UPDATE subscriptions SET cancel_at_period_end = true, current_period_end = $2, updated_at = NOW() WHERE workspace_id = $1::uuid`, workspaceID, at)
	}
	invalidateWorkspacePlanCache(ctx, workspaceID)
	return at, scheduled, nil
}

// CancelWorkspaceSubscription immediately cancels (effective_from:
// immediately) any active, trialing or past_due Paddle subscription of the
// workspace, marks the local row canceled and invalidates the plan caches.
// Used by workspace and account deletion so a deleted workspace is never
// billed again.
//
// Idempotent: returns nil when there is nothing to cancel (no row, a free or
// granted plan, already canceled) and when Paddle is not configured (logged as
// a warning). Any other error means a live subscription could not be canceled.
func CancelWorkspaceSubscription(ctx context.Context, workspaceID string) error {
	if db.Pool == nil || strings.TrimSpace(workspaceID) == "" {
		return nil
	}
	var status string
	err := db.Pool.QueryRow(ctx,
		`SELECT COALESCE(status,'') FROM subscriptions WHERE workspace_id = $1::uuid`, workspaceID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	switch status {
	case "active", "trialing", "past_due":
	default:
		return nil
	}
	if paddleAPIKey() == "" {
		zap.L().Warn("billing: PADDLE_API_KEY not set; cannot cancel Paddle subscription",
			zap.String("workspace_id", workspaceID))
		return nil
	}
	_, _, err = cancelWorkspaceSubscription(ctx, workspaceID, true)
	if err == nil || errors.Is(err, ErrNoSubscription) || errors.Is(err, ErrSubscriptionDetailsMissing) {
		return nil
	}
	if errors.Is(err, ErrPaddleNotConfigured) {
		zap.L().Warn("billing: Paddle not configured; subscription not canceled", zap.String("workspace_id", workspaceID))
		return nil
	}
	return err
}

// decodeWorkspaceID reads the workspace from the JSON body (workspace_id,
// workspaceId or workspace) or the query string (workspace, workspace_id).
func decodeWorkspaceID(r *http.Request) string {
	var body struct {
		WorkspaceID      string `json:"workspace_id"`
		WorkspaceIDCamel string `json:"workspaceId"`
		Workspace        string `json:"workspace"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&body)
	}
	for _, v := range []string{
		body.WorkspaceID, body.WorkspaceIDCamel, body.Workspace,
		r.URL.Query().Get("workspace"), r.URL.Query().Get("workspace_id"),
	} {
		if ws := strings.TrimSpace(v); ws != "" {
			return ws
		}
	}
	return ""
}

const msgSubscriptionDetailsMissing = "Subscription details not available yet, contact support"

// HandleManage implements POST /api/billing/manage.
func HandleManage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if uid, _ := r.Context().Value(auth.UserIDKey).(string); uid == "" {
		httpjson.Write(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	ws := decodeWorkspaceID(r)
	if !wsauth.Require(w, r, ws, "admin") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if paddleAPIKey() == "" {
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "Billing management is not available for this workspace."})
		return
	}
	customerID, subID, _, err := workspacePaddleIDs(ctx, ws)
	switch {
	case errors.Is(err, ErrNoSubscription),
		errors.Is(err, ErrSubscriptionDetailsMissing),
		err == nil && customerID == "":
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "This workspace has no paid subscription to manage."})
		return
	case err != nil:
		logger.Error("billing manage: load subscription", zap.Error(err))
		httpjson.Write(w, http.StatusInternalServerError, map[string]string{"error": "Could not load the subscription. Please try again."})
		return
	}
	url, err := PaddlePortalURL(ctx, customerID, subID)
	if err != nil {
		logger.Error("billing manage: paddle portal session", zap.Error(err), zap.String("workspace", ws))
		if errors.Is(err, ErrPaddleNotConfigured) {
			httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "Billing management is not available for this workspace."})
			return
		}
		httpjson.Write(w, http.StatusBadGateway, map[string]string{"error": "Could not open the billing portal. Please try again."})
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"url": url})
}

// HandleCancel implements POST /api/billing/cancel (cancel at period end).
func HandleCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Write(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if uid, _ := r.Context().Value(auth.UserIDKey).(string); uid == "" {
		httpjson.Write(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	ws := decodeWorkspaceID(r)
	if !wsauth.Require(w, r, ws, "admin") {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	at, scheduled, err := cancelWorkspaceSubscription(ctx, ws, false)
	switch {
	case err == nil:
		st := "canceled"
		if scheduled {
			st = "scheduled"
		}
		httpjson.Write(w, http.StatusOK, map[string]string{"status": st, "effective_at": at.UTC().Format(time.RFC3339)})
	case errors.Is(err, ErrNoSubscription):
		httpjson.Write(w, http.StatusNotFound, map[string]string{"error": "This workspace has no paid subscription to cancel."})
	case errors.Is(err, ErrSubscriptionDetailsMissing):
		httpjson.Write(w, http.StatusConflict, map[string]string{"error": msgSubscriptionDetailsMissing})
	case errors.Is(err, ErrPaddleNotConfigured):
		logger.Error("billing cancel: PADDLE_API_KEY not set")
		httpjson.Write(w, http.StatusServiceUnavailable, map[string]string{"error": "Cancellation is not available right now. Please contact support."})
	default:
		logger.Error("billing cancel: paddle", zap.Error(err), zap.String("workspace", ws))
		httpjson.Write(w, http.StatusBadGateway, map[string]string{"error": "Could not cancel the subscription. Please try again."})
	}
}
