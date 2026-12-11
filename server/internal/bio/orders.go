package bio

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Orders, customers, and the attribution that justifies the whole feature.
//
// Every write here is idempotent, because delivery is at-least-once.
// Paddle retries a live delivery up to 60 times across ~3 days, and only a 2xx inside
// five seconds counts as delivered. Every retry carries the same transaction id and the
// same event id. So "the handler already ran" is a normal case, not an error case:
//
//   * order state converges via an UPSERT keyed on provider_transaction_id, which the
//     database enforces with a unique index. A duplicate delivery cannot create a
//     second order or add revenue twice.
//   * counters (sales_count, revenue_minor, page totals, customer lifetime spend) are
//     incremented only on the transition into 'paid'. They are not idempotent by
//     nature, so they are guarded by that transition rather than by the upsert.
//   * side effects that leave the database (the delivery email, the creator
//     notification) are gated on first-sight of the event id in bio_webhook_events,
//     recorded in the same transaction so a crash cannot mark an unsent email sent.
//
// Nothing trusts the client.
// Amount, currency and paid status come from the provider's signed webhook, never from
// a browser. Workspace and page are derived from the product row, never from the
// request. A visitor who can post revenue is an attacker who can invent it.

// OrderInput is a settled payment as read off a provider webhook.
type OrderInput struct {
	// ProviderTransactionID is the dedup key. Required.
	ProviderTransactionID string
	ProviderCheckoutID    string
	Provider              string

	// ProductID identifies what was bought. Workspace and page are read FROM this row
	// rather than taken from the payload, so a forged webhook cannot attach a sale to
	// somebody else's workspace.
	ProductID string

	CustomerEmail string
	CustomerName  string

	AmountMinor int
	Currency    string
	// Paid separates a settled payment from a created-but-unpaid checkout. Only a paid
	// transition moves counters.
	Paid bool

	// Attribution, recovered from the provider's custom data.
	ReferringBlockID string
	ReferringLinkID  string
	UTMSource        string
	UTMMedium        string
	UTMCampaign      string
	VisitorGeo       string
	VisitorDevice    string
}

// OrderResult reports what happened, so the caller can decide whether to run side
// effects.
type OrderResult struct {
	OrderID    string
	CustomerID string
	// NewlyPaid is true only on the transition into paid. The delivery email and the
	// creator notification hang off this, never off "the webhook arrived".
	NewlyPaid bool
}

// ErrUnknownProduct reports a webhook naming a product this deployment does not have.
var ErrUnknownProduct = errors.New("unknown product")

// RecordOrder writes a settled (or pending) order idempotently.
//
// Runs in one transaction covering the order, the customer, and every counter, so a
// failure part-way cannot leave revenue recorded against a product but not a page, or a
// customer whose lifetime spend disagrees with their orders.
func RecordOrder(ctx context.Context, in OrderInput) (*OrderResult, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	txnID := strings.TrimSpace(in.ProviderTransactionID)
	if txnID == "" {
		// Without this there is no dedup key, and a retry would double-count.
		return nil, errors.New("provider transaction id is required")
	}
	if strings.TrimSpace(in.ProductID) == "" {
		return nil, ErrUnknownProduct
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// Workspace and page come from the product row. This is the ownership check as well
	// as the lookup: a webhook cannot name a product and a workspace that disagree.
	var workspaceID string
	var pageID *string
	var deliveryType string
	err = tx.QueryRow(ctx, `
		SELECT workspace_id::text, page_id::text, delivery_type
		  FROM bio_products
		 WHERE id = $1::uuid
	`, in.ProductID).Scan(&workspaceID, &pageID, &deliveryType)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrUnknownProduct
		}
		return nil, err
	}
	if pageID == nil {
		// bio_orders.page_id is NOT NULL: a product detached from a page cannot record
		// a sale, and failing loudly beats inventing a page id.
		return nil, errors.New("product is not attached to a page")
	}

	status := "pending"
	if in.Paid {
		status = "paid"
	}
	if in.Paid && in.AmountMinor == 0 {
		// A settled zero-amount transaction is a free product, not a broken payment.
		// Recorded as its own status so revenue reporting does not count it as a sale.
		status = "free"
	}

	customerID, err := upsertCustomer(ctx, tx, workspaceID, *pageID, in)
	if err != nil {
		return nil, err
	}

	// The upsert. ON CONFLICT on the transaction id is what makes a retry converge.
	//
	// The attribution columns use COALESCE(EXCLUDED, existing) so a later, thinner
	// delivery cannot erase what the first one captured: a refund event carries no
	// UTM data, and losing the attribution of a sale because it was later refunded
	// would corrupt the reporting this feature exists for.
	var orderID string
	var previousStatus string
	// The prior status is captured in a CTE rather than from RETURNING.
	//
	// RETURNING sees the row after the upsert, so reading status from it would always
	// report the new value and the paid transition would never be detected: meaning
	// counters never move and no delivery email is ever sent. A cte reads the statement's
	// starting snapshot, so `prior` is the pre-upsert state.
	//
	// The ON CONFLICT target repeats the index predicate because the unique index is
	// partial. Postgres cannot infer a partial index from the column list alone and
	// fails with 42P10, which is exactly how this was caught.
	err = tx.QueryRow(ctx, `
		WITH prior AS (
			SELECT status FROM bio_orders WHERE provider_transaction_id = $12
		), upserted AS (
		INSERT INTO bio_orders (
			workspace_id, page_id, product_id,
			customer_email, customer_name, customer_id,
			status, amount_minor, currency,
			payment_provider, provider_checkout_id, provider_transaction_id,
			referring_trims_link_id, referring_block_id,
			utm_source, utm_medium, utm_campaign, visitor_geo, visitor_device
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid,
			$4, NULLIF($5,''), $6::uuid,
			$7, $8, $9,
			$10, NULLIF($11,''), $12,
			NULLIF($13,'')::uuid, NULLIF($14,'')::uuid,
			NULLIF($15,''), NULLIF($16,''), NULLIF($17,''), NULLIF($18,''), NULLIF($19,'')
		)
		ON CONFLICT (provider_transaction_id) WHERE provider_transaction_id IS NOT NULL
		DO UPDATE SET
			status         = EXCLUDED.status,
			amount_minor   = EXCLUDED.amount_minor,
			currency       = EXCLUDED.currency,
			customer_email = EXCLUDED.customer_email,
			customer_name  = COALESCE(EXCLUDED.customer_name, bio_orders.customer_name),
			customer_id    = COALESCE(EXCLUDED.customer_id, bio_orders.customer_id),
			referring_trims_link_id = COALESCE(bio_orders.referring_trims_link_id, EXCLUDED.referring_trims_link_id),
			referring_block_id      = COALESCE(bio_orders.referring_block_id, EXCLUDED.referring_block_id),
			utm_source     = COALESCE(bio_orders.utm_source, EXCLUDED.utm_source),
			utm_medium     = COALESCE(bio_orders.utm_medium, EXCLUDED.utm_medium),
			utm_campaign   = COALESCE(bio_orders.utm_campaign, EXCLUDED.utm_campaign),
			visitor_geo    = COALESCE(bio_orders.visitor_geo, EXCLUDED.visitor_geo),
			visitor_device = COALESCE(bio_orders.visitor_device, EXCLUDED.visitor_device),
			updated_at     = NOW()
		RETURNING id
		)
		SELECT upserted.id::text, COALESCE((SELECT prior.status FROM prior), '')
		  FROM upserted
	`,
		workspaceID, *pageID, in.ProductID,
		strings.ToLower(strings.TrimSpace(in.CustomerEmail)), in.CustomerName, customerID,
		status, in.AmountMinor, normalizeCurrency(in.Currency),
		providerOrPaddle(in.Provider), in.ProviderCheckoutID, txnID,
		in.ReferringLinkID, in.ReferringBlockID,
		in.UTMSource, in.UTMMedium, in.UTMCampaign, in.VisitorGeo, in.VisitorDevice,
	).Scan(&orderID, &previousStatus)
	if err != nil {
		return nil, err
	}

	// The paid transition. Detected by comparing against the status the row held before
	// this statement, which the RETURNING subquery captured. Counters move exactly once
	// no matter how many times the webhook is delivered.
	newlyPaid := status == "paid" && previousStatus != "paid"

	if newlyPaid {
		if _, err := tx.Exec(ctx, `
			UPDATE bio_products
			   SET sales_count = sales_count + 1,
			       revenue_minor = revenue_minor + $2,
			       updated_at = NOW()
			 WHERE id = $1::uuid
		`, in.ProductID, in.AmountMinor); err != nil {
			return nil, err
		}
		// bio_pages.total_revenue is NUMERIC in major units, so the stored minor amount
		// is converted with the currency's real exponent rather than a hardcoded 100.
		if _, err := tx.Exec(ctx, `
			UPDATE bio_pages
			   SET total_revenue = total_revenue + $2,
			       updated_at = NOW()
			 WHERE id = $1::uuid
		`, *pageID, MinorToMajor(int64(in.AmountMinor), in.Currency)); err != nil {
			return nil, err
		}
		if customerID != "" {
			if _, err := tx.Exec(ctx, `
				UPDATE bio_customers
				   SET total_orders = total_orders + 1,
				       total_spent_minor = total_spent_minor + $2,
				       last_seen_at = NOW(),
				       updated_at = NOW()
				 WHERE id = $1::uuid
			`, customerID, in.AmountMinor); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &OrderResult{OrderID: orderID, CustomerID: customerID, NewlyPaid: newlyPaid}, nil
}

// upsertCustomer finds or creates the buyer within the workspace.
//
// Keyed on (workspace_id, lower(email)), which migration 066 already enforces. The
// first-touch attribution columns are written only on insert: "where did this customer
// come from" means the first time, and letting a later purchase overwrite it would turn
// acquisition reporting into last-touch by accident.
func upsertCustomer(ctx context.Context, tx pgx.Tx, workspaceID, pageID string, in OrderInput) (string, error) {
	email := strings.ToLower(strings.TrimSpace(in.CustomerEmail))
	if email == "" {
		// A sale without a buyer email is still a sale. Recorded without a customer
		// rather than refused.
		return "", nil
	}
	var id string
	err := tx.QueryRow(ctx, `
		INSERT INTO bio_customers (workspace_id, email, name, first_page_id, first_source, source_type, last_seen_at)
		VALUES ($1::uuid, $2, NULLIF($3,''), $4::uuid, NULLIF($5,''), 'purchase', NOW())
		ON CONFLICT (workspace_id, email) DO UPDATE SET
			name = COALESCE(bio_customers.name, EXCLUDED.name),
			last_seen_at = NOW(),
			updated_at = NOW()
		RETURNING id::text
	`, workspaceID, email, in.CustomerName, pageID, in.ReferringBlockID).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}

// The event ledger

// ClaimWebhookEvent records first-sight of a provider event id and reports whether the
// caller now owns it.
//
// Returns false when the event has already been processed, which is the signal to skip
// non-idempotent side effects and return 2xx anyway: the work is done, and returning
// an error would only make the provider retry something already complete.
//
// The insert is the lock: event_id is the primary key, so two concurrent deliveries of
// the same event race and exactly one wins.
func ClaimWebhookEvent(ctx context.Context, tx pgx.Tx, eventID, provider, eventType, workspaceID string) (bool, error) {
	if strings.TrimSpace(eventID) == "" {
		// No id means no dedup is possible. Treated as unclaimed so state still
		// converges through the order upsert, while side effects stay gated.
		return false, nil
	}
	var ws any
	if strings.TrimSpace(workspaceID) != "" {
		ws = workspaceID
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO bio_webhook_events (event_id, provider, event_type, workspace_id)
		VALUES ($1, $2, $3, $4::uuid)
		ON CONFLICT (event_id) DO NOTHING
	`, eventID, providerOrPaddle(provider), eventType, ws)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// WebhookEventSeen reports whether an event id has already been processed.
func WebhookEventSeen(ctx context.Context, eventID string) (bool, error) {
	if db.Pool == nil || strings.TrimSpace(eventID) == "" {
		return false, nil
	}
	var exists bool
	err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM bio_webhook_events WHERE event_id = $1)`, eventID).Scan(&exists)
	return exists, err
}

func providerOrPaddle(p string) string {
	if s := strings.ToLower(strings.TrimSpace(p)); s != "" {
		return s
	}
	return "paddle"
}

func normalizeCurrency(c string) string {
	if s := strings.ToLower(strings.TrimSpace(c)); s != "" {
		return s
	}
	return "usd"
}
