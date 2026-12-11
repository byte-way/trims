package billing

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/usage"
	"github.com/byte-way/trims/server/internal/wsauth"
	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v76"
	portalsession "github.com/stripe/stripe-go/v76/billingportal/session"
	checkoutsession "github.com/stripe/stripe-go/v76/checkout/session"
	stripeinvoice "github.com/stripe/stripe-go/v76/invoice"
	"go.uber.org/zap"
)

// Billing endpoints, routed by billingRouter in internal/app:
//
//	GET  /api/billing           current plan, usage and payment
//	POST /api/billing/checkout  create a Stripe Checkout session
//	POST /api/billing/portal    create a Stripe Customer Portal URL
//	GET  /api/billing/invoices  list invoice history
//
// The Paddle endpoints are in paddle.go and paddle_api.go.

var logger *zap.Logger

func init() {
	logger, _ = zap.NewProduction()
}

// Plan limits (matches frontend spec)
type PlanLimits struct {
	LinksPerMonth int  `json:"links_per_month"`
	Domains       int  `json:"domains"`
	Workspaces    int  `json:"workspaces"`
	Members       int  `json:"members"`
	Clients       int  `json:"clients"`
	RetentionDays int  `json:"retention_days"`
	Unlimited     bool `json:"unlimited"`
}

var planLimitsMap = map[string]PlanLimits{
	// RetentionDays must match saas.defaultFreePlan().AnalyticsRetentionDays (30).
	// It said 365 while the enforcer clamps to 30, so the billing endpoint
	// advertised a year of history the analytics API refuses to serve.
	// Members is 1: team invites are gated off on free (FeatureTeamMembers).
	"basic":        {LinksPerMonth: -1, Domains: 1, Workspaces: 1, Members: 1, Clients: 0, RetentionDays: 30, Unlimited: false},
	"pro":          {LinksPerMonth: -1, Domains: 5, Workspaces: 3, Members: 5, Clients: 3, RetentionDays: 730},
	"intermediate": {LinksPerMonth: -1, Domains: 25, Workspaces: 10, Members: 20, Clients: 25, RetentionDays: 1095},
	"advanced":     {LinksPerMonth: -1, Domains: -1, Workspaces: -1, Members: -1, Clients: -1, RetentionDays: 3650, Unlimited: true},
}

// Response types

type BillingResponse struct {
	// Plan is the plan the workspace is entitled to right now (same rules as the
	// feature gates): "basic" once a canceled subscription's period has ended.
	Plan string `json:"plan"`
	// PlanName is the customer-facing name: Free, Pro, Business, Premium.
	PlanName string `json:"plan_name"`
	// Price is the list price of the subscribed Paddle price, when known.
	Price *PlanPrice `json:"price,omitempty"`
	// Prices lists the known list prices per plan and interval, e.g.
	// prices.pro.month. Free has no entry.
	Prices map[string]map[string]PlanPrice `json:"prices"`
	// Status is "free" for a workspace without a live paid plan, otherwise the
	// subscription status (active, trialing, past_due). A plan that ended reports
	// "canceled" (a Paddle subscription) or "expired" (a granted plan).
	Status string `json:"status"`
	// SubscriptionStatus is the raw stored status (e.g. "canceled"), "" if none.
	SubscriptionStatus string `json:"subscription_status"`
	// CancelAtPeriodEnd is true when a cancellation is scheduled; the plan stays
	// until RenewalDate / CurrentPeriodEnd.
	CancelAtPeriodEnd bool `json:"cancel_at_period_end"`
	// ScheduledCancelAt is when a scheduled cancellation takes effect (RFC3339).
	ScheduledCancelAt *string `json:"scheduled_cancel_at,omitempty"`
	// EndedAt is when a canceled subscription ended (RFC3339), if known.
	EndedAt          *string         `json:"ended_at,omitempty"`
	CurrentPeriodEnd *string         `json:"current_period_end,omitempty"`
	RenewalDate      *string         `json:"renewal_date,omitempty"`
	Limits           PlanLimits      `json:"limits"`
	Usage            UsageData       `json:"usage"`
	Card             *CardInfo       `json:"card,omitempty"`
	StripePortal     bool            `json:"stripe_portal_available"`
	Features         map[string]bool `json:"features"`
}

// PlanPrice is the list price of a subscription (excludes tax and discounts;
// Paddle is authoritative for billed amounts).
type PlanPrice struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Interval string  `json:"interval"` // "month" | "year"
	Label    string  `json:"label"`    // e.g. "$19/month"
}

// Live Pro price ids, mirrored from src/lib/paddle.ts (PADDLE_PRICES). The env
// vars win when set; these keep the price visible on deployments where only
// the frontend has them.
const (
	livePaddlePriceProMonthly = "pri_01kxx6ygmk3d0bfnakwqxtbm85"
	livePaddlePriceProAnnual  = "pri_01kxx70vde36ht7fbg671xp99n"
	// Business (plan "intermediate")
	livePaddlePriceIntMonthly = "pri_01m7wfme5sdjyat066s3batjrw"
	livePaddlePriceIntAnnual  = "pri_01m7wfpkkkr8j351vn5n92s5cb"
	// Premium (plan "advanced")
	livePaddlePriceAdvMonthly = "pri_01m7wfvjz1sdgfc7ptpesqekn2"
	livePaddlePriceAdvAnnual  = "pri_01m7wfxvb2vtg8cyk330k43ayf"
)

// priceForPaddlePrice maps a stored Paddle price id to its list price, or nil
// when the id is not one we know the amount of. Amounts match the pricing page
// ($19/month, $180/year for Pro).
func priceForPaddlePrice(priceID string) *PlanPrice {
	priceID = strings.TrimSpace(priceID)
	if priceID == "" {
		return nil
	}
	is := func(env, fallback string) bool {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" && v == priceID {
			return true
		}
		return priceID == fallback
	}
	switch {
	case is("PADDLE_PRICE_PRO_MONTHLY", livePaddlePriceProMonthly):
		return &PlanPrice{Amount: 19, Currency: "USD", Interval: "month", Label: "$19/month"}
	case is("PADDLE_PRICE_PRO_ANNUAL", livePaddlePriceProAnnual):
		return &PlanPrice{Amount: 180, Currency: "USD", Interval: "year", Label: "$180/year"}
	case is("PADDLE_PRICE_INT_MONTHLY", livePaddlePriceIntMonthly):
		return &PlanPrice{Amount: 39, Currency: "USD", Interval: "month", Label: "$39/month"}
	case is("PADDLE_PRICE_INT_ANNUAL", livePaddlePriceIntAnnual):
		return &PlanPrice{Amount: 348, Currency: "USD", Interval: "year", Label: "$348/year"}
	case is("PADDLE_PRICE_ADV_MONTHLY", livePaddlePriceAdvMonthly):
		return &PlanPrice{Amount: 99, Currency: "USD", Interval: "month", Label: "$99/month"}
	case is("PADDLE_PRICE_ADV_ANNUAL", livePaddlePriceAdvAnnual):
		return &PlanPrice{Amount: 948, Currency: "USD", Interval: "year", Label: "$948/year"}
	}
	return nil
}

// planPrices is the per-plan list price table served with GET /api/billing.
func planPrices() map[string]map[string]PlanPrice {
	return map[string]map[string]PlanPrice{
		"pro": {
			"month": {Amount: 19, Currency: "USD", Interval: "month", Label: "$19/month"},
			"year":  {Amount: 180, Currency: "USD", Interval: "year", Label: "$180/year"},
		},
		"intermediate": {
			"month": {Amount: 39, Currency: "USD", Interval: "month", Label: "$39/month"},
			"year":  {Amount: 348, Currency: "USD", Interval: "year", Label: "$348/year"},
		},
		"advanced": {
			"month": {Amount: 99, Currency: "USD", Interval: "month", Label: "$99/month"},
			"year":  {Amount: 948, Currency: "USD", Interval: "year", Label: "$948/year"},
		},
	}
}

type UsageData struct {
	// Period says what LinksUsed counts: "month" (links created since the
	// start of the calendar month, UTC). Domains/members/workspaces are always
	// current totals.
	Period          string `json:"period"`
	LinksUsed       int    `json:"links_used"`
	ClicksThisMonth int    `json:"clicks_this_month"`
	DomainsUsed     int    `json:"domains_used"`
	MembersUsed     int    `json:"members_used"`
	WorkspacesUsed  int    `json:"workspaces_used"`
}

type CardInfo struct {
	Brand    string `json:"brand"`
	Last4    string `json:"last4"`
	ExpMonth int    `json:"exp_month"`
	ExpYear  int    `json:"exp_year"`
}

type Invoice struct {
	ID     string  `json:"id"`
	Date   string  `json:"date"`
	Period string  `json:"period"`
	Amount float64 `json:"amount"`
	Status string  `json:"status"`
	PDFURL string  `json:"pdf_url,omitempty"`
}

// GET /api/billing
func HandleGetBilling(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		http.Error(w, "workspace parameter required", http.StatusBadRequest)
		return
	}
	// Plan, usage and renewal date are workspace-private. This read any
	// workspace's billing for any signed-in caller who knew its id.
	if !wsauth.Require(w, r, workspaceID, "viewer") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Fetch the stored subscription row (may be absent).
	var subStatus, priceID, customerID string
	var cancelAtEnd bool
	var periodEnd *time.Time
	err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(s.status, ''), COALESCE(s.stripe_price_id, ''),
		       COALESCE(s.stripe_customer_id, ''), COALESCE(s.cancel_at_period_end, false),
		       s.current_period_end
		FROM workspaces w
		LEFT JOIN subscriptions s ON s.workspace_id = w.id
		WHERE w.id = $1`, workspaceID).Scan(&subStatus, &priceID, &customerID, &cancelAtEnd, &periodEnd)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "database error", http.StatusInternalServerError)
		return
	}

	// The plan shown is the plan the workspace is entitled to, resolved by the
	// same rules every feature gate uses. subscriptions.plan alone is not enough:
	// a cancel webhook only flips the status, so a canceled workspace would keep
	// reporting "pro" after its paid period ended.
	entitled, perr := saas.GetWorkspacePlan(ctx, workspaceID)
	plan := "basic"
	if perr == nil && entitled.Name != "" && entitled.Name != "free" {
		plan = entitled.Name
	}
	// A canceled/expired subscription is never an entitlement, whatever a
	// stale cache says: report Free with status "canceled" and the end date.
	ended := subStatus == "canceled" || subStatus == "expired"
	if ended && !strings.HasPrefix(customerID, "ctm_") && !strings.HasPrefix(priceID, "pri_") && plan != "basic" {
		// Granted/promo plan on a row whose provider status is stale: the
		// entitlement resolver is authoritative there.
		ended = false
	}
	if ended {
		plan = "basic"
	}
	status := "free"
	switch {
	case ended:
		// "canceled" for a Paddle subscription that ended, "expired" for a
		// granted plan (promo code, operator override) that ran out.
		status = subStatus
	case plan != "basic":
		status = subStatus
		if status == "" {
			// Granted plan with no provider row: it is live.
			status = "active"
		}
	}

	limits := planLimitsMap[plan]
	if limits.LinksPerMonth == 0 {
		limits = planLimitsMap["basic"]
	}

	// Gather usage
	usage := getUsage(ctx, workspaceID)

	var renewal, periodEndStr, scheduledCancel, endedAt *string
	if periodEnd != nil && plan != "basic" {
		s := periodEnd.Format("Jan 2, 2006")
		renewal = &s
		p := periodEnd.UTC().Format(time.RFC3339)
		periodEndStr = &p
		if cancelAtEnd {
			scheduledCancel = &p
		}
	}
	if ended && periodEnd != nil {
		p := periodEnd.UTC().Format(time.RFC3339)
		endedAt = &p
		periodEndStr = &p
	}

	var price *PlanPrice
	if plan != "basic" {
		price = priceForPaddlePrice(priceID)
	}

	resp := BillingResponse{
		Plan:               plan,
		PlanName:           saas.PlanDisplayName(plan),
		Price:              price,
		Prices:             planPrices(),
		Status:             status,
		SubscriptionStatus: subStatus,
		CancelAtPeriodEnd:  cancelAtEnd && plan != "basic",
		ScheduledCancelAt:  scheduledCancel,
		EndedAt:            endedAt,
		CurrentPeriodEnd:   periodEndStr,
		RenewalDate:        renewal,
		Limits:             limits,
		Usage:              usage,
		// "Manage billing" needs a Paddle customer, which a canceled customer
		// still has (invoices, resubscribe).
		StripePortal: strings.HasPrefix(customerID, "ctm_"),
		Features:     saas.ResolveFeatures(plan),
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

// getUsage fills the dashboard's "usage this month" card.
//
// Every figure comes from internal/usage, which is also what the enforcement
// paths use, so the card and the checks agree (soft-deleted domains do not count
// against the allowance on either).
//
// Errors are logged rather than discarded, so a database hiccup is visible
// instead of reporting zero usage across the board.
func getUsage(ctx context.Context, workspaceID string) UsageData {
	data := UsageData{Period: "month"}

	for _, f := range []struct {
		label string
		into  *int
		fetch func(context.Context, string) (int, error)
	}{
		{"links this month", &data.LinksUsed, usage.LinksThisMonth},
		{"domains", &data.DomainsUsed, usage.Domains},
		{"members", &data.MembersUsed, usage.Members},
		{"workspaces", &data.WorkspacesUsed, usage.WorkspacesForOwnerOf},
	} {
		n, err := f.fetch(ctx, workspaceID)
		if err != nil {
			zap.L().Warn("billing usage count failed",
				zap.String("metric", f.label),
				zap.String("workspace_id", workspaceID),
				zap.Error(err))
			continue
		}
		*f.into = n
	}

	return data
}

// POST /api/billing/checkout
func HandleCheckout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req struct {
		Plan        string `json:"plan"`
		Annual      bool   `json:"annual"`
		WorkspaceID string `json:"workspace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"Invalid request"}`, http.StatusBadRequest)
		return
	}
	if req.WorkspaceID == "" {
		http.Error(w, `{"error":"workspace_id is required"}`, http.StatusBadRequest)
		return
	}
	if !wsauth.Require(w, r, req.WorkspaceID, "admin") {
		return
	}

	// Map plan+billing period to Stripe price ID
	priceID := getPriceID(req.Plan, req.Annual)
	if priceID == "" {
		http.Error(w, `{"error":"Invalid plan"}`, http.StatusBadRequest)
		return
	}

	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")

	params := &stripe.CheckoutSessionParams{
		PaymentMethodTypes: stripe.StringSlice([]string{"card"}),
		Mode:               stripe.String(string(stripe.CheckoutSessionModeSubscription)),
		LineItems: []*stripe.CheckoutSessionLineItemParams{
			{
				Price:    stripe.String(priceID),
				Quantity: stripe.Int64(1),
			},
		},
		SuccessURL: stripe.String(os.Getenv("FRONTEND_URL") + "/billing?success=true&session_id={CHECKOUT_SESSION_ID}"),
		CancelURL:  stripe.String(os.Getenv("FRONTEND_URL") + "/billing?canceled=true"),
		Metadata: map[string]string{
			"workspace_id": req.WorkspaceID,
			"plan":         req.Plan,
		},
	}

	// Resolve user email for Stripe customer creation
	var userEmail string
	_ = db.Pool.QueryRow(r.Context(), `SELECT email FROM users WHERE id = $1`, userID).Scan(&userEmail)
	if userEmail != "" {
		params.CustomerEmail = stripe.String(userEmail)
	}

	sess, err := checkoutsession.New(params)
	if err != nil {
		logger.Error("Stripe checkout error", zap.Error(err))
		http.Error(w, `{"error":"Failed to create checkout session"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"checkout_url": sess.URL,
	})
}

// POST /api/billing/portal
func HandlePortal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")

	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		// Also accept from JSON body for POST
		var body struct {
			WorkspaceID string `json:"workspace_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		workspaceID = body.WorkspaceID
	}
	if workspaceID == "" {
		http.Error(w, `{"error":"workspace parameter required"}`, http.StatusBadRequest)
		return
	}
	if !wsauth.Require(w, r, workspaceID, "admin") {
		return
	}

	// Fetch the workspace's Stripe customer ID from the subscriptions table
	var customerID string
	err := db.Pool.QueryRow(r.Context(),
		`SELECT stripe_customer_id FROM subscriptions WHERE workspace_id = $1 AND status = 'active' ORDER BY created_at DESC LIMIT 1`,
		workspaceID,
	).Scan(&customerID)

	if err != nil || customerID == "" {
		http.Error(w, `{"error":"No active subscription found"}`, http.StatusNotFound)
		return
	}

	params := &stripe.BillingPortalSessionParams{
		Customer:  stripe.String(customerID),
		ReturnURL: stripe.String(os.Getenv("FRONTEND_URL") + "/billing"),
	}

	ps, err := portalsession.New(params)
	if err != nil {
		http.Error(w, `{"error":"Failed to create portal session"}`, http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{
		"portal_url": ps.URL,
	})
}

func getPriceID(plan string, annual bool) string {
	if annual {
		switch plan {
		case "pro":
			return os.Getenv("STRIPE_PRICE_PRO_ANNUAL")
		case "intermediate":
			return os.Getenv("STRIPE_PRICE_INT_ANNUAL")
		case "advanced":
			return os.Getenv("STRIPE_PRICE_ADV_ANNUAL")
		}
	} else {
		switch plan {
		case "pro":
			return os.Getenv("STRIPE_PRICE_PRO_MONTHLY")
		case "intermediate":
			return os.Getenv("STRIPE_PRICE_INT_MONTHLY")
		case "advanced":
			return os.Getenv("STRIPE_PRICE_ADV_MONTHLY")
		}
	}
	return ""
}

// GET /api/billing/invoices
func HandleInvoices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		http.Error(w, "workspace parameter required", http.StatusBadRequest)
		return
	}
	if !wsauth.Require(w, r, workspaceID, "admin") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Fetch stripe_customer_id for this workspace
	var stripeCustomerID string
	err := db.Pool.QueryRow(ctx, `
		SELECT stripe_customer_id FROM subscriptions
		WHERE workspace_id = $1 AND stripe_customer_id IS NOT NULL
		ORDER BY created_at DESC LIMIT 1`, workspaceID).Scan(&stripeCustomerID)
	if err != nil || stripeCustomerID == "" {
		// No subscription = no invoices
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]Invoice{})
		return
	}

	stripe.Key = os.Getenv("STRIPE_SECRET_KEY")

	// Query real Stripe invoices
	var invoices []Invoice
	params := &stripe.InvoiceListParams{
		Customer: stripe.String(stripeCustomerID),
	}
	params.Filters.AddFilter("limit", "", "24")

	iter := stripeInvoiceList(params)
	for iter.Next() {
		inv := iter.Invoice()
		pdfURL := ""
		if inv.InvoicePDF != "" {
			pdfURL = inv.InvoicePDF
		}
		invoices = append(invoices, Invoice{
			ID:     inv.ID,
			Date:   time.Unix(inv.Created, 0).Format("Jan 2, 2006"),
			Period: time.Unix(inv.PeriodStart, 0).Format("Jan 2006"),
			Amount: float64(inv.AmountPaid) / 100.0,
			Status: string(inv.Status),
			PDFURL: pdfURL,
		})
	}
	if err := iter.Err(); err != nil {
		logger.Error("stripe invoice list error", zap.Error(err))
		// Fall back to empty list rather than error
		invoices = []Invoice{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(invoices)
}

// invalidateWorkspacePlanCache clears the cached plan for every user attached
// to a workspace (its owner plus all members). The plan cache is keyed by
// userID, so invalidating by customer ID would be a no-op and leave users on a
// stale plan for up to the cache TTL.
func invalidateWorkspacePlanCache(ctx context.Context, workspaceID string) {
	if strings.TrimSpace(workspaceID) == "" {
		return
	}
	saas.InvalidateWorkspacePlanCache(workspaceID)
	rows, err := db.Pool.Query(ctx, `
		SELECT owner_id::text FROM workspaces WHERE id = $1 AND owner_id IS NOT NULL
		UNION
		SELECT user_id::text FROM workspace_members WHERE workspace_id = $1
	`, workspaceID)
	if err != nil {
		logger.Warn("failed to resolve workspace users for cache invalidation", zap.Error(err))
		return
	}
	defer rows.Close()
	for rows.Next() {
		var uid string
		if rows.Scan(&uid) == nil && uid != "" {
			saas.InvalidatePlanCache(uid)
		}
	}
}

// stripeInvoiceList wraps the Stripe invoice.List call for testability.
func stripeInvoiceList(params *stripe.InvoiceListParams) *stripeinvoice.Iter {
	return stripeinvoice.List(params)
}
