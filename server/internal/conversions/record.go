package conversions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/addelivery"
	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/db"
)

// Reusable lead / sale / refund recording.
//
// The public API handlers (HandleTrackLead / HandleTrackSale) and the integration
// handlers (Stripe, Shopify, HubSpot, mobile postbacks) all record conversions
// through these functions, so identity resolution, workspace scoping, idempotency
// and counter maintenance are implemented exactly once.

// ErrCustomerNotFound is returned by RecordSale / RecordRefund when no customer
// matches the supplied identifiers. Callers can decide whether to skip the event
// or to auto-create the customer first.
var ErrCustomerNotFound = errors.New("customer not found")

// ErrIdempotencyUnavailable wraps a failure to claim the event id. Uniqueness
// could not be verified, so the event was not recorded; the caller should retry.
var ErrIdempotencyUnavailable = errors.New("could not verify event uniqueness")

// ErrCustomerLookup wraps a storage failure while resolving the customer. It is
// not proof the customer does not exist; the claim has been released and the
// caller should retry.
var ErrCustomerLookup = errors.New("could not resolve customer")

// dbtx is satisfied by *pgxpool.Pool and pgx.Tx.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// LeadInput is everything needed to upsert a customer + record a lead event.
type LeadInput struct {
	WorkspaceID string
	// External identifier from the integration. For Stripe this is the
	// `dubCustomerExternalId` from customer metadata; for Shopify it's the
	// shop customer id. Required. Resolved through identities first (same as
	// sales), so a customer first identified by email or merged into another row
	// is found rather than duplicated.
	ExternalID string
	// Optional click identifier. Only a click whose link belongs to WorkspaceID
	// is used; a click from another workspace is ignored entirely.
	ClickID string
	// Optional integration-side identifiers stored alongside the customer
	// for future event matching.
	StripeCustomerID   string
	WorkspaceConnectID string
	// Display fields.
	Name      *string
	Email     *string
	Avatar    *string
	Country   *string
	EventName string
	Metadata  json.RawMessage

	// EventID is the integration's idempotency key (e.g. Stripe event id). When
	// empty a key is derived from (customer, event name, UTC day).
	EventID string
	// OccurredAt is when the signup happened. Defaults to now.
	OccurredAt time.Time
	// Source records which pipeline produced this event ('stripe', 'shopify', ...).
	Source string
}

// LeadResult carries the IDs that were created so callers can audit / log.
type LeadResult struct {
	CustomerID string
	LeadID     string
	LinkID     string
	// ClickID is the click id that was recorded ("" when the supplied
	// one was ignored because it belongs to another workspace).
	ClickID string
	// Duplicate is true when this event id was already processed; LeadID then
	// carries the original lead's id and nothing new was written.
	Duplicate bool
}

// clickResolution is the result of resolving a click id inside a workspace.
type clickResolution struct {
	LinkID  string
	Country string
	// Foreign is true when the click exists but its link belongs to another
	// workspace (or to no resolvable link). Such a click is treated as absent.
	Foreign bool
}

// resolveClick maps a click id to its link and country, requiring the link to
// belong to workspaceID. A click that is not (yet) in analytics_events resolves
// to an empty, non-foreign result so its raw id is still kept on the customer.
//
// Reads analytics_events.link_id directly (migration 058) and falls back to the
// short_code join for clicks recorded before that backfill finished.
func resolveClick(ctx context.Context, q dbtx, workspaceID, clickID string) clickResolution {
	clickUUID, ok := analytics.DecodeClickID(clickID)
	if !ok || q == nil {
		return clickResolution{}
	}
	var linkID, country string
	var inWorkspace bool
	err := q.QueryRow(ctx, `
		SELECT COALESCE(l.id::text, ''),
		       COALESCE(ae.country, ''),
		       COALESCE(l.workspace_id = $2::uuid, FALSE)
		  FROM analytics_events ae
		  LEFT JOIN links l
		    ON l.id = COALESCE(ae.link_id, (
		           SELECT l2.id FROM links l2
		            WHERE l2.short_code = ae.short_code
		              AND l2.deleted_at IS NULL
		            ORDER BY (l2.workspace_id = $2::uuid) DESC NULLS LAST
		            LIMIT 1))
		 WHERE ae.id = $1
		 LIMIT 1
	`, clickUUID, workspaceID).Scan(&linkID, &country, &inWorkspace)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			zap.L().Warn("resolve click", zap.Error(err))
		}
		return clickResolution{}
	}
	if !inWorkspace {
		return clickResolution{Foreign: true}
	}
	return clickResolution{LinkID: linkID, Country: country}
}

// RecordLead resolves (or creates) the customer and inserts a lead_events row
// with its customer/link counters in one transaction.
func RecordLead(ctx context.Context, in LeadInput) (LeadResult, error) {
	if in.EventName == "" {
		in.EventName = "Sign up"
	}
	if in.WorkspaceID == "" || in.ExternalID == "" {
		return LeadResult{}, errors.New("workspaceID and externalID required")
	}
	if db.Pool == nil {
		return LeadResult{}, errors.New("database unavailable")
	}

	occurred := in.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}

	// Idempotency, at the edge, before any write. A caller-supplied EventID (the
	// webhook's own id) is preferred; otherwise derive one that includes the event
	// name so distinct lead events on the same day do not collapse.
	leadKey := NormalizeEventID(in.EventID)
	if leadKey == "" {
		leadKey = DeriveLeadEventID(in.WorkspaceID, in.ExternalID, in.EventName, occurred)
	}
	if err := Claim(ctx, in.WorkspaceID, leadKey, EventTypeLead); err != nil {
		var dup ErrDuplicate
		if errors.As(err, &dup) {
			return LeadResult{LeadID: dup.ResultID, Duplicate: true}, nil
		}
		return LeadResult{}, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
	}

	// Reads that may fail harmlessly happen before the transaction: an error inside
	// a Postgres transaction aborts it.
	click := resolveClick(ctx, db.Pool, in.WorkspaceID, in.ClickID)
	clickID := in.ClickID
	if click.Foreign {
		clickID = ""
	}
	existingID, _, err := findCustomerByExternalID(ctx, in.WorkspaceID, in.ExternalID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		abandonFailed(ctx, in.WorkspaceID, leadKey)
		return LeadResult{}, fmt.Errorf("%w: %v", ErrCustomerLookup, err)
	}

	res, err := recordLeadTx(ctx, in, existingID, clickID, click, occurred, leadKey)
	if err != nil {
		// Release the claim so the caller's retry is not permanently rejected for an
		// event that was never recorded.
		abandonFailed(ctx, in.WorkspaceID, leadKey)
		return LeadResult{}, err
	}

	// Queue for ad-platform delivery. Fire-and-forget: writes rows only, never
	// sends, so a down ad platform can't affect this request.
	addelivery.Enqueue(ctx, in.WorkspaceID, leadKey, EventTypeLead, "lead_events", res.LeadID)
	return res, nil
}

func recordLeadTx(ctx context.Context, in LeadInput, existingID, clickID string, click clickResolution, occurred time.Time, leadKey string) (LeadResult, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return LeadResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var clickLink any
	if click.LinkID != "" {
		clickLink = click.LinkID
	}

	// First-touch: link_id and country are only filled when not yet recorded, so
	// a later sale inherits the link the customer originally came from.
	var customerDBID, customerLink string
	if existingID != "" {
		err = tx.QueryRow(ctx, `
			UPDATE customers SET
				name                 = COALESCE($3, name),
				email                = COALESCE($4, email),
				avatar               = COALESCE($5, avatar),
				click_id             = COALESCE(click_id, $6),
				country              = COALESCE($7, NULLIF(country, ''), NULLIF($8, '')),
				stripe_customer_id   = COALESCE($9, stripe_customer_id),
				workspace_connect_id = COALESCE($10, workspace_connect_id),
				link_id              = COALESCE(link_id, $11::uuid),
				updated_at           = NOW()
			 WHERE id = $1 AND workspace_id = $2
			RETURNING id::text, COALESCE(link_id::text, '')
		`, existingID, in.WorkspaceID, in.Name, in.Email, in.Avatar, nilIfEmpty(clickID),
			in.Country, click.Country, nilIfEmpty(in.StripeCustomerID), nilIfEmpty(in.WorkspaceConnectID),
			clickLink).Scan(&customerDBID, &customerLink)
	} else {
		err = tx.QueryRow(ctx, `
			INSERT INTO customers (
				workspace_id, external_id, name, email, avatar, click_id,
				country, stripe_customer_id, workspace_connect_id, link_id
			)
			VALUES ($1, $2, $3, $4, $5, $6, COALESCE($7, NULLIF($8, '')), $9, $10, $11::uuid)
			ON CONFLICT (workspace_id, external_id) DO UPDATE SET
				name                 = COALESCE(EXCLUDED.name, customers.name),
				email                = COALESCE(EXCLUDED.email, customers.email),
				avatar               = COALESCE(EXCLUDED.avatar, customers.avatar),
				country              = COALESCE($7, NULLIF(customers.country, ''), EXCLUDED.country),
				click_id             = COALESCE(customers.click_id, EXCLUDED.click_id),
				stripe_customer_id   = COALESCE(EXCLUDED.stripe_customer_id, customers.stripe_customer_id),
				workspace_connect_id = COALESCE(EXCLUDED.workspace_connect_id, customers.workspace_connect_id),
				link_id              = COALESCE(customers.link_id, EXCLUDED.link_id),
				updated_at           = NOW()
			RETURNING id::text, COALESCE(link_id::text, '')
		`, in.WorkspaceID, in.ExternalID, in.Name, in.Email, in.Avatar, nilIfEmpty(clickID),
			in.Country, click.Country, nilIfEmpty(in.StripeCustomerID), nilIfEmpty(in.WorkspaceConnectID),
			clickLink).Scan(&customerDBID, &customerLink)
	}
	if err != nil {
		return LeadResult{}, err
	}

	// The lead is credited to the click's link when there is one, otherwise to the
	// customer's first-touch link.
	linkID := click.LinkID
	if linkID == "" {
		linkID = customerLink
	}
	var linkIDArg any
	if linkID != "" {
		linkIDArg = linkID
	}

	// Ledger row, counters and the claim's result pointer in one statement. Lock
	// the claim first so cancellation cleanup waits for this transaction's commit
	// or rollback before deciding whether the event can be retried.
	var leadID string
	err = tx.QueryRow(ctx, `
		WITH owned_claim AS (
			SELECT workspace_id, event_id FROM conversion_dedupe
			WHERE workspace_id = $1 AND event_id = $9
			FOR UPDATE
		), recorded AS (
			INSERT INTO lead_events (workspace_id, customer_id, link_id, click_id, event_name, metadata,
			                         occurred_at, source, event_id)
			SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9 FROM owned_claim
			RETURNING id, customer_id, link_id
		), customer_count AS (
			UPDATE customers c SET leads = c.leads + 1, updated_at = NOW()
			FROM recorded e WHERE c.id = e.customer_id
		), link_count AS (
			UPDATE links l SET leads = l.leads + 1, last_lead_at = NOW()
			FROM recorded e WHERE l.id = e.link_id
		), completed_claim AS (
			UPDATE conversion_dedupe d SET result_id = e.id::text
			FROM recorded e
			WHERE d.workspace_id = $1 AND d.event_id = $9 AND d.result_id IS NULL
		)
		SELECT id::text FROM recorded
	`, in.WorkspaceID, customerDBID, linkIDArg, nilIfEmpty(clickID), in.EventName, nullableJSON(in.Metadata),
		occurred, sourceOrDefault(in.Source), leadKey).Scan(&leadID)
	if err != nil {
		return LeadResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return LeadResult{}, err
	}
	return LeadResult{CustomerID: customerDBID, LeadID: leadID, LinkID: linkID, ClickID: clickID}, nil
}

// abandonFailed releases a claim after a failed write. A failed query may have
// exhausted the caller's deadline, so cleanup uses a fresh bounded context. The
// completed result is stamped inside the same transaction as the event, so
// Abandon's result_id is null guard preserves a committed event even if only its
// response was lost to cancellation.
func abandonFailed(ctx context.Context, workspaceID, eventID string) {
	cleanupCtx, cancel := db.WithTimeout(context.WithoutCancel(ctx))
	defer cancel()
	Abandon(cleanupCtx, workspaceID, eventID)
}

// SaleInput captures everything needed to record a sale_events row.
type SaleInput struct {
	WorkspaceID string
	// Identifiers: at least one of (CustomerDBID, StripeCustomerID, ExternalID)
	// must be supplied. Resolution priority follows the order listed. Every
	// lookup is scoped to WorkspaceID.
	CustomerDBID     string
	StripeCustomerID string
	ExternalID       string

	// Sale fields
	EventName        string
	Amount           int64 // minor units of Currency
	Currency         string
	PaymentProcessor string
	InvoiceID        string
	Recurring        bool
	Metadata         json.RawMessage

	// EventID is the integration's idempotency key. When empty, InvoiceID is used
	// (a Stripe invoice / Shopify order id is a natural, stable per-sale key), and
	// only if that is also empty is a key derived from the event's meaning.
	EventID string
	// OccurredAt is when the money moved. Defaults to now.
	OccurredAt time.Time
	// Source records which pipeline produced this event ('stripe', 'shopify', ...).
	Source string
}

// SaleResult contains the IDs created/updated.
type SaleResult struct {
	SaleID     string
	CustomerID string
	LinkID     string
	// Duplicate is true when this event id was already processed; SaleID then
	// carries the original sale's id and no new revenue was recorded.
	Duplicate bool
}

// resolveCustomer finds the customer for a conversion inside workspaceID.
// Returns ErrCustomerNotFound when nothing matches, or an ErrCustomerLookup-
// wrapped error on storage failure.
func resolveCustomer(ctx context.Context, workspaceID, customerDBID, stripeCustomerID, externalID string) (string, string, error) {
	var customerID, linkID string
	if _, perr := uuid.Parse(customerDBID); customerDBID != "" && perr == nil {
		err := db.Pool.QueryRow(ctx,
			`SELECT id::text, COALESCE(link_id::text, '') FROM customers WHERE id = $1::uuid AND workspace_id = $2`,
			customerDBID, workspaceID).Scan(&customerID, &linkID)
		if err == nil {
			return customerID, linkID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("%w: %v", ErrCustomerLookup, err)
		}
	}
	if stripeCustomerID != "" {
		err := db.Pool.QueryRow(ctx, `
			SELECT id::text, COALESCE(link_id::text, '')
			  FROM customers
			 WHERE workspace_id = $1 AND stripe_customer_id = $2
			 ORDER BY updated_at DESC
			 LIMIT 1
		`, workspaceID, stripeCustomerID).Scan(&customerID, &linkID)
		if err == nil {
			return customerID, linkID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("%w: %v", ErrCustomerLookup, err)
		}
	}
	if externalID != "" {
		var err error
		customerID, linkID, err = findCustomerByExternalID(ctx, workspaceID, externalID)
		if err == nil {
			return customerID, linkID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", "", fmt.Errorf("%w: %v", ErrCustomerLookup, err)
		}
	}
	return "", "", ErrCustomerNotFound
}

// RecordSale resolves the customer, inserts a sale_events row, and bumps the
// per-customer / per-link counters in one transaction. Returns
// ErrCustomerNotFound if no match. Amount must be positive; use RecordRefund for
// refunds.
func RecordSale(ctx context.Context, in SaleInput) (SaleResult, error) {
	if in.WorkspaceID == "" {
		return SaleResult{}, errors.New("workspaceID required")
	}
	if in.Amount <= 0 {
		return SaleResult{}, errors.New("amount must be positive")
	}
	cur, err := NormalizeCurrency(in.Currency)
	if err != nil {
		return SaleResult{}, err
	}
	in.Currency = cur
	if in.EventName == "" {
		in.EventName = "Purchase"
	}
	if db.Pool == nil {
		return SaleResult{}, errors.New("database unavailable")
	}

	occurred := in.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}

	// Idempotency, before any write. Prefer the caller's EventID, then the
	// invoice/order id, then a derived key.
	eventKey := NormalizeEventID(in.EventID)
	if eventKey == "" {
		eventKey = NormalizeEventID(in.InvoiceID)
	}
	if eventKey == "" {
		eventKey = DeriveEventID(in.WorkspaceID, EventTypeSale, in.ExternalID, in.Amount, occurred)
	}
	if err := Claim(ctx, in.WorkspaceID, eventKey, EventTypeSale); err != nil {
		var dup ErrDuplicate
		if errors.As(err, &dup) {
			return SaleResult{SaleID: dup.ResultID, Duplicate: true}, nil
		}
		return SaleResult{}, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
	}

	customerDBID, linkID, err := resolveCustomer(ctx, in.WorkspaceID, in.CustomerDBID, in.StripeCustomerID, in.ExternalID)
	if err != nil {
		// Release the claim: no sale was recorded, so a retry after the customer is
		// created (the common Stripe ordering) must be allowed through.
		abandonFailed(ctx, in.WorkspaceID, eventKey)
		return SaleResult{}, err
	}

	saleID, err := recordSaleTx(ctx, in, customerDBID, linkID, occurred, eventKey)
	if err != nil {
		abandonFailed(ctx, in.WorkspaceID, eventKey)
		return SaleResult{}, err
	}

	// Queue for delivery to connected ad destinations (Meta CAPI, ...) after the
	// conversion is durably written. Same eventKey, so the platform dedupes.
	addelivery.Enqueue(ctx, in.WorkspaceID, eventKey, EventTypeSale, "sale_events", saleID)
	return SaleResult{SaleID: saleID, CustomerID: customerDBID, LinkID: linkID}, nil
}

func recordSaleTx(ctx context.Context, in SaleInput, customerDBID, linkID string, occurred time.Time, eventKey string) (string, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := lockClaim(ctx, tx, in.WorkspaceID, eventKey); err != nil {
		return "", err
	}

	var linkIDArg any
	if linkID != "" {
		linkIDArg = linkID
	}
	// amount_minor mirrors amount (the original, in the billing system's own minor
	// units). amount_usd_minor stays NULL until FX normalisation lands.
	var saleID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO sale_events (
			workspace_id, customer_id, link_id, event_name,
			amount, currency, payment_processor, invoice_id, recurring, metadata,
			amount_minor, occurred_at, source, event_id
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $5, $11, $12, $13)
		RETURNING id::text
	`,
		in.WorkspaceID, customerDBID, linkIDArg, in.EventName,
		in.Amount, in.Currency,
		nilIfEmpty(in.PaymentProcessor), nilIfEmpty(in.InvoiceID),
		in.Recurring, nullableJSON(in.Metadata),
		occurred, sourceOrDefault(in.Source), eventKey,
	).Scan(&saleID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE customers
		   SET sales = sales + 1,
		       sale_amount = sale_amount + $2,
		       first_sale_at = COALESCE(first_sale_at, NOW()),
		       subscription_canceled_at = NULL,
		       updated_at = NOW()
		 WHERE id = $1
	`, customerDBID, in.Amount); err != nil {
		return "", err
	}
	if linkID != "" {
		if _, err := tx.Exec(ctx,
			`UPDATE links SET sales = sales + 1, sale_amount = sale_amount + $2 WHERE id = $1`,
			linkID, in.Amount); err != nil {
			return "", err
		}
	}
	if err := completeClaim(ctx, tx, in.WorkspaceID, eventKey, saleID); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return saleID, nil
}

// lockClaim takes a row lock on the claim so Abandon (run on failure) waits for
// this transaction to finish before deciding whether the event can be retried.
func lockClaim(ctx context.Context, q dbtx, workspaceID, eventKey string) error {
	_, err := q.Exec(ctx,
		`SELECT 1 FROM conversion_dedupe WHERE workspace_id = $1 AND event_id = $2 FOR UPDATE`,
		workspaceID, eventKey)
	return err
}

// completeClaim stamps the produced row's id on the claim inside the event's own
// transaction, so a committed event can never have its claim abandoned.
func completeClaim(ctx context.Context, q dbtx, workspaceID, eventKey, resultID string) error {
	_, err := q.Exec(ctx,
		`UPDATE conversion_dedupe SET result_id = $3
		  WHERE workspace_id = $1 AND event_id = $2 AND result_id IS NULL`,
		workspaceID, eventKey, resultID)
	return err
}

// MarkSubscriptionCanceled flags the customer as having a cancelled
// subscription. Used by Stripe `customer.subscription.deleted`. Scoped to the
// workspace that owns the Stripe connection.
func MarkSubscriptionCanceled(ctx context.Context, workspaceID, stripeCustomerID string) error {
	if workspaceID == "" || stripeCustomerID == "" {
		return errors.New("workspaceID and stripeCustomerID required")
	}
	_, err := db.Pool.Exec(ctx,
		`UPDATE customers SET subscription_canceled_at = NOW(), updated_at = NOW()
		   WHERE workspace_id = $1 AND stripe_customer_id = $2`,
		workspaceID, stripeCustomerID)
	return err
}

// AttachStripeCustomer links a Stripe customer ID to an existing TRIMS
// customer row. Returns ErrCustomerNotFound if no row matches.
func AttachStripeCustomer(ctx context.Context, workspaceID, externalID, stripeCustomerID, workspaceConnectID string) error {
	tag, err := db.Pool.Exec(ctx, `
		UPDATE customers
		   SET stripe_customer_id   = $3,
		       workspace_connect_id = COALESCE($4, workspace_connect_id),
		       updated_at           = NOW()
		 WHERE workspace_id = $1 AND external_id = $2
	`, workspaceID, externalID, stripeCustomerID, nilIfEmpty(workspaceConnectID))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrCustomerNotFound
	}
	return nil
}

// FindWorkspaceByStripeAccount returns the TRIMS workspace that has the given
// Stripe Connect account id wired up via the integration settings.
func FindWorkspaceByStripeAccount(ctx context.Context, stripeAccountID string) (string, error) {
	if stripeAccountID == "" {
		return "", errors.New("stripeAccountID required")
	}
	var wsID string
	err := db.Pool.QueryRow(ctx,
		`SELECT id::text FROM workspaces WHERE stripe_connect_id = $1 LIMIT 1`,
		stripeAccountID).Scan(&wsID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return wsID, nil
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// sourceOrDefault labels which pipeline produced an event. Allowlisted so the
// column stays groupable; unknown values become "api".
func sourceOrDefault(s string) string {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "sdk", "api", "stripe", "shopify", "hubspot", "manual", "postback", "script":
		return v
	default:
		return "api"
	}
}

func nullableJSON(data json.RawMessage) any {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	return data
}
