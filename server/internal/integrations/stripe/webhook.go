// Package stripeintegration is the Dub-style Stripe integration: webhook
// receiver, account-id wiring, and per-installation settings.
//
// Mirrors the design of `reference/dub/apps/web/app/(ee)/api/stripe/integration/webhook/`:
//
//   - Signature is verified with `Stripe-Signature` HMAC.
//   - Event id is recorded for idempotency.
//   - Per-event handlers feed the existing `internal/conversions` pipeline so
//     leads / sales appear in Customers and Conversion Tracking.
package stripeintegration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/conversions"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// IntegrationSlug uniquely identifies the Stripe integration in the
// integrations table. Kept here as a single source of truth.
const IntegrationSlug = "stripe"

// Stripe webhook signing tolerance: events older than this are rejected
// (matches Stripe SDK default).
const signatureTolerance = 5 * time.Minute

// signingSecret returns the configured webhook secret. Set via env var
// `STRIPE_APP_WEBHOOK_SECRET`. In dev we fall back to `whsec_dev` so the
// signature scheme can still be exercised locally.
func signingSecret() string {
	if v := os.Getenv("STRIPE_APP_WEBHOOK_SECRET"); v != "" {
		return v
	}
	return ""
}

// HTTP entrypoint

// HandleWebhook implements POST /api/integrations/stripe/webhook.
//
// Reads the raw body, verifies the Stripe-Signature header against
// STRIPE_APP_WEBHOOK_SECRET, and dispatches the event to the relevant
// handler. Always responds 200 for unrelated events so Stripe doesn't retry.
func HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Read body once, raw: required for signature verification.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "unable to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	secret := signingSecret()
	if secret == "" {
		zap.L().Error("stripe webhook secret not configured (STRIPE_APP_WEBHOOK_SECRET)")
		http.Error(w, "webhook receiver not configured", http.StatusServiceUnavailable)
		return
	}

	if err := verifySignature(body, r.Header.Get("Stripe-Signature"), secret); err != nil {
		zap.L().Warn("stripe signature verification failed", zap.Error(err))
		http.Error(w, "signature verification failed", http.StatusBadRequest)
		return
	}

	var event stripeEvent
	if err := json.Unmarshal(body, &event); err != nil {
		http.Error(w, "invalid event JSON", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	// Idempotency: drop events we've already processed.
	if processed, _ := integrations.IsEventProcessed(ctx, IntegrationSlug, event.ID); processed {
		httpjson.Write(w, http.StatusOK, map[string]any{"event": event.Type, "response": "duplicate"})
		return
	}

	result := dispatch(ctx, event)

	// Audit log every event keyed on (slug, event.ID).
	integrations.LogWebhookEvent(
		ctx,
		result.WorkspaceID,
		IntegrationSlug,
		event.Type,
		event.ID,
		http.StatusOK,
		result.Response,
		body,
	)

	httpjson.Write(w, http.StatusOK, map[string]any{
		"event":    event.Type,
		"response": result.Response,
	})
}

// HandleConnect implements PATCH /api/integrations/stripe to wire a
// `stripe_connect_id` onto the caller's workspace and toggle the install
// state. Mirrors Dub's `/api/stripe/integration` PATCH.
func HandleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	wsID, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	if wsID == "" {
		wsID = r.URL.Query().Get("workspaceId")
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if wsID == "" || userID == "" {
		http.Error(w, "workspace required", http.StatusBadRequest)
		return
	}

	var body struct {
		StripeAccountID *string         `json:"stripeAccountId"`
		WorkspaceID     string          `json:"workspaceId,omitempty"`
		StripeMode      string          `json:"stripeMode,omitempty"`
		Settings        json.RawMessage `json:"settings,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	if body.WorkspaceID != "" {
		wsID = body.WorkspaceID
	}
	if trusted := wsauth.TrustedWorkspace(r); trusted != "" {
		wsID = trusted
	}
	// Connecting/disconnecting Stripe rewires where revenue is attributed: admin only.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}
	if body.StripeMode == "" {
		body.StripeMode = "live"
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	if body.StripeAccountID == nil || *body.StripeAccountID == "" {
		// Disconnect: clear the column and uninstall the integration row.
		if _, err := db.Pool.Exec(ctx,
			`UPDATE workspaces SET stripe_connect_id = NULL, updated_at = NOW() WHERE id = $1`,
			wsID); err != nil {
			http.Error(w, "failed to disconnect", http.StatusInternalServerError)
			return
		}
		_, _ = integrations.Uninstall(ctx, integrations.UninstallRequest{
			WorkspaceID: wsID,
			UserID:      userID,
			Slug:        IntegrationSlug,
		})
		httpjson.Write(w, http.StatusOK, map[string]any{"stripeConnectId": nil})
		return
	}

	// A Stripe account id is not accepted from the request body.
	//
	// Nothing in the body proves the caller owns the account. Account ids are not
	// secret (they appear on Stripe-hosted pages and receipts), so accepting one
	// would let any workspace admin claim a merchant's id and have
	// FindWorkspaceByStripeAccount route that merchant's checkout, invoice and
	// customer events (names, emails, amounts) into their workspace.
	//
	// Connecting has to come from a flow Stripe vouches for (Connect OAuth, or the
	// Stripe App's signed install), which does not exist yet; the integrations UI is
	// not released either. Until it does, only an id the workspace already holds is
	// accepted, so its settings can still be saved, and disconnect still works.
	var current *string
	if err := db.Pool.QueryRow(ctx,
		`SELECT stripe_connect_id FROM workspaces WHERE id = $1`, wsID).Scan(&current); err != nil {
		http.Error(w, "failed to load workspace", http.StatusInternalServerError)
		return
	}
	if current == nil || *current != *body.StripeAccountID {
		httpjson.Write(w, http.StatusForbidden, map[string]any{
			"error": "Connecting a Stripe account is not available yet. It needs Stripe's own sign-in to prove the account is yours.",
		})
		return
	}

	// Build the settings payload for the installation row. If the caller
	// supplied an explicit `settings` blob (e.g. from the Stripe settings
	// UI) we merge `stripeMode` into it; otherwise we just record the mode.
	settings := map[string]any{
		"stripeMode": body.StripeMode,
	}
	if len(body.Settings) > 0 {
		var supplied map[string]any
		if err := json.Unmarshal(body.Settings, &supplied); err == nil {
			for k, v := range supplied {
				if k == "stripeMode" {
					continue
				}
				settings[k] = v
			}
		}
	}
	settingsJSON, _ := json.Marshal(settings)
	if _, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID: wsID,
		UserID:      userID,
		Slug:        IntegrationSlug,
		Settings:    settingsJSON,
	}); err != nil && !errors.Is(err, integrations.ErrComingSoon) {
		zap.L().Warn("install stripe row", zap.Error(err))
	}

	httpjson.Write(w, http.StatusOK, map[string]any{
		"stripeConnectId": *body.StripeAccountID,
		"stripeMode":      body.StripeMode,
	})
}

// Event dispatch

type dispatchResult struct {
	WorkspaceID string
	Response    string
}

func dispatch(ctx context.Context, event stripeEvent) dispatchResult {
	switch event.Type {
	case "checkout.session.completed":
		return handleCheckoutSessionCompleted(ctx, event)
	case "invoice.paid":
		return handleInvoicePaid(ctx, event)
	case "customer.created":
		return handleCustomerCreated(ctx, event)
	case "customer.updated":
		return handleCustomerCreated(ctx, event) // same path; idempotent upsert
	case "customer.subscription.deleted":
		return handleSubscriptionDeleted(ctx, event)
	case "charge.refunded":
		return handleChargeRefunded(ctx, event)
	case "account.application.deauthorized":
		return handleAccountDeauthorized(ctx, event)
	default:
		return dispatchResult{Response: "unsupported event, skipped"}
	}
}

// Per-event handlers

func handleCustomerCreated(ctx context.Context, event stripeEvent) dispatchResult {
	c, err := event.customer()
	if err != nil {
		return dispatchResult{Response: fmt.Sprintf("invalid customer payload: %v", err)}
	}

	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	if wsID == "" {
		return dispatchResult{Response: fmt.Sprintf("workspace not found for stripe account %s", event.Account)}
	}

	externalID := c.metadataString("dubCustomerExternalId")
	if externalID == "" {
		externalID = c.metadataString("dubCustomerId")
	}

	// Customer was provisioned through the Dub flow (lead already recorded).
	// Just back-fill the Stripe customer id.
	if externalID != "" {
		if err := conversions.AttachStripeCustomer(ctx, wsID, externalID, c.ID, event.Account); err == nil {
			return dispatchResult{
				WorkspaceID: wsID,
				Response:    fmt.Sprintf("attached stripe customer %s to %s", c.ID, externalID),
			}
		}
		// fall through to create a new customer if none existed yet
	}

	clickID := c.metadataString("dubClickId")
	if clickID == "" {
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    "no externalId or clickId in customer metadata, skipping",
		}
	}

	res, err := conversions.RecordLead(ctx, conversions.LeadInput{
		WorkspaceID:        wsID,
		ExternalID:         orFallback(externalID, c.ID),
		ClickID:            clickID,
		StripeCustomerID:   c.ID,
		WorkspaceConnectID: event.Account,
		Name:               strPtrOrNil(c.Name),
		Email:              strPtrOrNil(c.Email),
		Source:             "stripe",
		EventName:          "Sign up",
	})
	if err != nil {
		zap.L().Error("record lead from stripe customer.created", zap.Error(err))
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    fmt.Sprintf("failed to record lead: %v", err),
		}
	}
	announceLead(wsID, res, orFallback(externalID, c.ID), c.Email, c.Name)
	return dispatchResult{
		WorkspaceID: wsID,
		Response:    fmt.Sprintf("lead %s recorded for customer %s", res.LeadID, res.CustomerID),
	}
}

func handleCheckoutSessionCompleted(ctx context.Context, event stripeEvent) dispatchResult {
	cs, err := event.checkoutSession()
	if err != nil {
		return dispatchResult{Response: fmt.Sprintf("invalid checkout payload: %v", err)}
	}
	if cs.PaymentStatus != "" && cs.PaymentStatus != "paid" {
		return dispatchResult{Response: fmt.Sprintf("payment_status=%s, skipping", cs.PaymentStatus)}
	}
	if cs.AmountTotal <= 0 {
		return dispatchResult{Response: "amount_total <= 0, skipping"}
	}

	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	if wsID == "" {
		return dispatchResult{Response: fmt.Sprintf("workspace not found for stripe account %s", event.Account)}
	}

	// Resolve customer: by client_reference_id (dub_id_<click>) or by
	// stripeCustomerId (matches a previously-recorded lead).
	var saleErr error
	var saleRes conversions.SaleResult

	if strings.HasPrefix(cs.ClientReferenceID, "dub_id_") {
		clickID := strings.TrimPrefix(cs.ClientReferenceID, "dub_id_")
		// First record a lead so the customer exists, then a sale on top.
		lead, err := conversions.RecordLead(ctx, conversions.LeadInput{
			WorkspaceID:        wsID,
			ExternalID:         orFallback(cs.CustomerID, clickID),
			ClickID:            clickID,
			StripeCustomerID:   cs.CustomerID,
			WorkspaceConnectID: event.Account,
			Name:               strPtrOrNil(cs.customerName()),
			Email:              strPtrOrNil(cs.customerEmail()),
			Source:             "stripe",
			EventName:          "Sign up",
		})
		if err != nil {
			return dispatchResult{
				WorkspaceID: wsID,
				Response:    fmt.Sprintf("failed to record lead from client_reference_id: %v", err),
			}
		}
		announceLead(wsID, lead, orFallback(cs.CustomerID, clickID), cs.customerEmail(), cs.customerName())
		saleRes, saleErr = conversions.RecordSale(ctx, conversions.SaleInput{
			WorkspaceID:      wsID,
			CustomerDBID:     lead.CustomerID,
			Amount:           cs.AmountTotal,
			Currency:         cs.Currency,
			PaymentProcessor: "stripe",
			InvoiceID:        cs.Invoice,
			Source:           "stripe",
			EventName:        eventNameFromCheckoutMode(cs.Mode),
		})
	} else if cs.CustomerID != "" {
		saleRes, saleErr = conversions.RecordSale(ctx, conversions.SaleInput{
			WorkspaceID:      wsID,
			StripeCustomerID: cs.CustomerID,
			Amount:           cs.AmountTotal,
			Currency:         cs.Currency,
			PaymentProcessor: "stripe",
			InvoiceID:        cs.Invoice,
			Source:           "stripe",
			EventName:        eventNameFromCheckoutMode(cs.Mode),
		})
	} else {
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    "no customer or click reference on checkout, skipping",
		}
	}

	if saleErr != nil {
		if errors.Is(saleErr, conversions.ErrCustomerNotFound) {
			return dispatchResult{
				WorkspaceID: wsID,
				Response:    "no matching customer found, skipping",
			}
		}
		zap.L().Error("record sale from checkout", zap.Error(saleErr))
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    fmt.Sprintf("failed to record sale: %v", saleErr),
		}
	}
	announceSale(wsID, saleRes, orFallback(cs.CustomerID, strings.TrimPrefix(cs.ClientReferenceID, "dub_id_")),
		cs.AmountTotal, cs.Currency, cs.Invoice)
	return dispatchResult{
		WorkspaceID: wsID,
		Response: fmt.Sprintf(
			"sale %s recorded (customer %s, amount %d %s)",
			saleRes.SaleID, saleRes.CustomerID, cs.AmountTotal, cs.Currency,
		),
	}
}

func handleInvoicePaid(ctx context.Context, event stripeEvent) dispatchResult {
	inv, err := event.invoice()
	if err != nil {
		return dispatchResult{Response: fmt.Sprintf("invalid invoice payload: %v", err)}
	}
	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	if wsID == "" {
		return dispatchResult{Response: fmt.Sprintf("workspace not found for stripe account %s", event.Account)}
	}
	amount := inv.AmountPaid
	if amount <= 0 {
		amount = inv.Total
	}
	if amount <= 0 {
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    fmt.Sprintf("invoice %s has zero amount, skipping", inv.ID),
		}
	}
	res, err := conversions.RecordSale(ctx, conversions.SaleInput{
		WorkspaceID:      wsID,
		StripeCustomerID: inv.CustomerID,
		Amount:           amount,
		Currency:         inv.Currency,
		PaymentProcessor: "stripe",
		InvoiceID:        inv.ID,
		Source:           "stripe",
		EventName:        "Invoice paid",
		Recurring:        inv.SubscriptionID != "",
	})
	if err != nil {
		if errors.Is(err, conversions.ErrCustomerNotFound) {
			return dispatchResult{
				WorkspaceID: wsID,
				Response:    fmt.Sprintf("no matching customer for stripe id %s", inv.CustomerID),
			}
		}
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    fmt.Sprintf("failed to record sale: %v", err),
		}
	}
	announceSale(wsID, res, inv.CustomerID, amount, inv.Currency, inv.ID)
	return dispatchResult{
		WorkspaceID: wsID,
		Response: fmt.Sprintf(
			"sale %s recorded for invoice %s (%d %s)",
			res.SaleID, inv.ID, amount, inv.Currency,
		),
	}
}

func handleSubscriptionDeleted(ctx context.Context, event stripeEvent) dispatchResult {
	sub, err := event.subscription()
	if err != nil {
		return dispatchResult{Response: fmt.Sprintf("invalid subscription payload: %v", err)}
	}
	// Scope the update to the workspace owning this Stripe account: Stripe
	// customer ids are only unique per Stripe account, not across TRIMS tenants.
	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	if wsID == "" {
		return dispatchResult{Response: fmt.Sprintf("workspace not found for stripe account %s", event.Account)}
	}
	if err := conversions.MarkSubscriptionCanceled(ctx, wsID, sub.CustomerID); err != nil {
		return dispatchResult{WorkspaceID: wsID, Response: fmt.Sprintf("failed to mark cancellation: %v", err)}
	}
	return dispatchResult{
		WorkspaceID: wsID,
		Response:    fmt.Sprintf("subscription cancelled for customer %s", sub.CustomerID),
	}
}

func handleChargeRefunded(ctx context.Context, event stripeEvent) dispatchResult {
	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	ch, err := event.charge()
	if err != nil {
		return dispatchResult{Response: fmt.Sprintf("invalid charge payload: %v", err)}
	}
	if ch.AmountRefunded <= 0 || ch.ID == "" {
		return dispatchResult{WorkspaceID: wsID, Response: "no refund amount on charge"}
	}
	if wsID == "" {
		return dispatchResult{Response: "workspace not found, skipping"}
	}
	res, err := conversions.RecordRefund(ctx, refundInputFromCharge(wsID, ch))
	if err != nil {
		if errors.Is(err, conversions.ErrCustomerNotFound) {
			return dispatchResult{WorkspaceID: wsID, Response: "no matching customer for refund"}
		}
		return dispatchResult{WorkspaceID: wsID, Response: fmt.Sprintf("failed to record refund: %v", err)}
	}
	if res.Duplicate || res.Amount == 0 {
		return dispatchResult{
			WorkspaceID: wsID,
			Response:    fmt.Sprintf("refund for charge %s already recorded (amount_refunded %d)", ch.ID, ch.AmountRefunded),
		}
	}
	return dispatchResult{
		WorkspaceID: wsID,
		Response: fmt.Sprintf("refund %s recorded for charge %s (%d %s)",
			res.RefundID, ch.ID, res.Amount, ch.Currency),
	}
}

// refundInputFromCharge maps a Stripe charge.refunded payload onto a refund.
//
// Stripe reports amount_refunded as the cumulative total for the charge, and
// sends charge.refunded once per (partial) refund. The refund is therefore keyed
// on (charge, cumulative total) and RecordRefund writes only the delta not yet
// recorded for the charge: a $10 then $5 partial refund records -$10 and -$5,
// not -$10 and -$15, and a redelivery records nothing.
func refundInputFromCharge(wsID string, ch stripeCharge) conversions.RefundInput {
	return conversions.RefundInput{
		WorkspaceID:        wsID,
		StripeCustomerID:   ch.CustomerID,
		CumulativeRefunded: ch.AmountRefunded,
		RefundOf:           ch.ID,
		Currency:           ch.Currency,
		PaymentProcessor:   "stripe",
		InvoiceID:          ch.InvoiceID,
		EventID:            fmt.Sprintf("stripe_refund_%s_%d", ch.ID, ch.AmountRefunded),
		Source:             "stripe",
		EventName:          "Refund",
		Metadata:           json.RawMessage(`{"refund":true}`),
	}
}

func handleAccountDeauthorized(ctx context.Context, event stripeEvent) dispatchResult {
	wsID, _ := conversions.FindWorkspaceByStripeAccount(ctx, event.Account)
	if wsID == "" {
		return dispatchResult{Response: "workspace not found, skipping"}
	}
	if _, err := db.Pool.Exec(ctx,
		`UPDATE workspaces SET stripe_connect_id = NULL, updated_at = NOW() WHERE id = $1`,
		wsID); err != nil {
		return dispatchResult{WorkspaceID: wsID, Response: fmt.Sprintf("failed to clear connect id: %v", err)}
	}
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM installed_integrations ii
		   USING integrations i
		   WHERE ii.integration_id = i.id
		     AND ii.workspace_id = $1
		     AND i.slug = $2`,
		wsID, IntegrationSlug); err != nil {
		return dispatchResult{WorkspaceID: wsID, Response: fmt.Sprintf("failed to delete installation: %v", err)}
	}
	return dispatchResult{
		WorkspaceID: wsID,
		Response:    fmt.Sprintf("stripe deauthorized for workspace %s", wsID),
	}
}

// Stripe event payload: minimal subset we care about

type stripeEvent struct {
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Created  int64           `json:"created"`
	LiveMode bool            `json:"livemode"`
	Account  string          `json:"account"`
	Data     stripeEventData `json:"data"`
}

type stripeEventData struct {
	Object json.RawMessage `json:"object"`
}

type stripeCustomer struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Email    string            `json:"email"`
	Metadata map[string]string `json:"metadata"`
}

func (c stripeCustomer) metadataString(key string) string {
	if c.Metadata == nil {
		return ""
	}
	return strings.TrimSpace(c.Metadata[key])
}

type stripeCheckoutSession struct {
	ID                string `json:"id"`
	CustomerID        string `json:"customer"`
	Currency          string `json:"currency"`
	AmountTotal       int64  `json:"amount_total"`
	PaymentStatus     string `json:"payment_status"`
	Mode              string `json:"mode"`
	ClientReferenceID string `json:"client_reference_id"`
	Invoice           string `json:"invoice"`
	CustomerDetails   *struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"customer_details"`
}

func (c stripeCheckoutSession) customerEmail() string {
	if c.CustomerDetails != nil {
		return c.CustomerDetails.Email
	}
	return ""
}
func (c stripeCheckoutSession) customerName() string {
	if c.CustomerDetails != nil {
		return c.CustomerDetails.Name
	}
	return ""
}

type stripeInvoice struct {
	ID             string `json:"id"`
	CustomerID     string `json:"customer"`
	Currency       string `json:"currency"`
	AmountPaid     int64  `json:"amount_paid"`
	Total          int64  `json:"total"`
	SubscriptionID string `json:"subscription"`
}

type stripeSubscription struct {
	ID         string `json:"id"`
	CustomerID string `json:"customer"`
	Status     string `json:"status"`
}

type stripeCharge struct {
	ID             string `json:"id"`
	CustomerID     string `json:"customer"`
	Currency       string `json:"currency"`
	AmountRefunded int64  `json:"amount_refunded"`
	InvoiceID      string `json:"invoice"`
}

func (e stripeEvent) customer() (stripeCustomer, error) {
	var c stripeCustomer
	return c, json.Unmarshal(e.Data.Object, &c)
}
func (e stripeEvent) checkoutSession() (stripeCheckoutSession, error) {
	var c stripeCheckoutSession
	return c, json.Unmarshal(e.Data.Object, &c)
}
func (e stripeEvent) invoice() (stripeInvoice, error) {
	var c stripeInvoice
	return c, json.Unmarshal(e.Data.Object, &c)
}
func (e stripeEvent) subscription() (stripeSubscription, error) {
	var c stripeSubscription
	return c, json.Unmarshal(e.Data.Object, &c)
}
func (e stripeEvent) charge() (stripeCharge, error) {
	var c stripeCharge
	return c, json.Unmarshal(e.Data.Object, &c)
}

// Signature verification

// verifySignature validates Stripe's `t=...,v1=...` header against the secret.
//
// Algorithm (per https://stripe.com/docs/webhooks/signatures):
//
//	signed_payload = `${timestamp}.${body}`
//	expected = HMAC-SHA256(secret, signed_payload)
//	provided v1 hex must equal expected
//
// Events older than `signatureTolerance` are rejected to defend against replay.
func verifySignature(body []byte, header, secret string) error {
	if header == "" {
		return errors.New("missing Stripe-Signature header")
	}

	var timestamp string
	signatures := []string{}
	for _, part := range strings.Split(header, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			timestamp = kv[1]
		case "v1":
			signatures = append(signatures, kv[1])
		}
	}
	if timestamp == "" || len(signatures) == 0 {
		return errors.New("malformed Stripe-Signature header")
	}

	tsInt, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid timestamp: %w", err)
	}
	if delta := time.Since(time.Unix(tsInt, 0)); delta > signatureTolerance || delta < -signatureTolerance {
		return errors.New("timestamp outside tolerance window")
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))

	for _, sig := range signatures {
		if hmac.Equal([]byte(sig), []byte(expected)) {
			return nil
		}
	}
	return errors.New("no matching v1 signature")
}

func eventNameFromCheckoutMode(mode string) string {
	switch mode {
	case "subscription":
		return "Subscription creation"
	case "setup":
		return "Setup"
	default:
		return "Purchase"
	}
}

func orFallback(primary, fallback string) string {
	if strings.TrimSpace(primary) != "" {
		return primary
	}
	return fallback
}

func strPtrOrNil(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// announceLead sends lead.created to the workspace's webhooks, workflows and
// postbacks. A redelivered Stripe event records nothing new, so it sends nothing.
func announceLead(wsID string, res conversions.LeadResult, customerID, email, name string) {
	if res.Duplicate {
		return
	}
	go events.Dispatch(wsID, "lead.created", map[string]any{
		"leadId":        res.LeadID,
		"customerId":    customerID,
		"customerEmail": email,
		"customerName":  name,
		"clickId":       res.ClickID,
	})
}

// announceSale is announceLead for sales.
func announceSale(wsID string, res conversions.SaleResult, customerID string, amount int64, currency, invoiceID string) {
	if res.Duplicate {
		return
	}
	go events.Dispatch(wsID, "sale.created", map[string]any{
		"saleId":           res.SaleID,
		"customerId":       customerID,
		"amount":           amount,
		"currency":         currency,
		"paymentProcessor": "stripe",
		"invoiceId":        invoiceID,
	})
}
