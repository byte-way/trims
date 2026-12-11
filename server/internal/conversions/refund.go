package conversions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// RefundInput describes a refund to net out of revenue.
//
// A refund is stored as a sale_events row with is_refund = TRUE and a negative
// amount / amount_minor, so every SUM(amount) nets it out. It decrements
// customers.sale_amount and links.sale_amount by the refunded amount; it does
// not decrement the sales counts (the sale still happened).
type RefundInput struct {
	WorkspaceID string
	// Customer identifiers, resolved exactly like SaleInput (workspace-scoped).
	CustomerDBID     string
	StripeCustomerID string
	ExternalID       string

	// Amount is the refunded amount for this event, positive, in minor units.
	// Ignored when CumulativeRefunded > 0.
	Amount int64
	// CumulativeRefunded is the processor-reported running total refunded for
	// RefundOf (Stripe's charge.amount_refunded). When set, only the delta not
	// already recorded for RefundOf is written.
	CumulativeRefunded int64
	// RefundOf is the reference being refunded (charge id, order id, invoice id).
	// Required with CumulativeRefunded.
	RefundOf string

	Currency         string
	PaymentProcessor string
	InvoiceID        string
	EventName        string
	Metadata         json.RawMessage

	// EventID is the idempotency key. When empty: "refund:<RefundOf>:<cumulative>"
	// in cumulative mode, otherwise a derived key.
	EventID    string
	OccurredAt time.Time
	Source     string
}

// RefundResult reports what was written.
type RefundResult struct {
	RefundID   string
	CustomerID string
	LinkID     string
	// Amount is the refunded delta recorded (positive). 0 when nothing
	// new was refunded.
	Amount int64
	// Duplicate is true when this refund (or this cumulative total) was already
	// processed.
	Duplicate bool
}

// RefundDelta returns the portion of a cumulative refunded total that has not
// been recorded yet. Never negative: a redelivered or out-of-order webhook with a
// smaller cumulative total records nothing.
func RefundDelta(cumulative, alreadyRecorded int64) int64 {
	if cumulative <= alreadyRecorded {
		return 0
	}
	return cumulative - alreadyRecorded
}

// refundEventKey builds the idempotency key for a refund.
func refundEventKey(in RefundInput, occurred time.Time) string {
	if k := NormalizeEventID(in.EventID); k != "" {
		return k
	}
	if in.CumulativeRefunded > 0 && in.RefundOf != "" {
		return NormalizeEventID("refund:" + in.RefundOf + ":" + strconv.FormatInt(in.CumulativeRefunded, 10))
	}
	ref := in.RefundOf
	if ref == "" {
		ref = in.ExternalID
	}
	return DeriveEventID(in.WorkspaceID, EventTypeRefund, ref, in.Amount, occurred)
}

// RecordRefund records a refund. See RefundInput.
func RecordRefund(ctx context.Context, in RefundInput) (RefundResult, error) {
	if in.WorkspaceID == "" {
		return RefundResult{}, errors.New("workspaceID required")
	}
	if in.CumulativeRefunded > 0 {
		if in.RefundOf == "" {
			return RefundResult{}, errors.New("refundOf required with a cumulative refunded amount")
		}
	} else if in.Amount <= 0 {
		return RefundResult{}, errors.New("refund amount must be non-zero")
	}
	cur, err := NormalizeCurrency(in.Currency)
	if err != nil {
		return RefundResult{}, err
	}
	in.Currency = cur
	if in.EventName == "" {
		in.EventName = "Refund"
	}
	if db.Pool == nil {
		return RefundResult{}, errors.New("database unavailable")
	}
	occurred := in.OccurredAt
	if occurred.IsZero() {
		occurred = time.Now().UTC()
	}

	key := refundEventKey(in, occurred)
	if err := Claim(ctx, in.WorkspaceID, key, EventTypeRefund); err != nil {
		var dup ErrDuplicate
		if errors.As(err, &dup) {
			return RefundResult{RefundID: dup.ResultID, Duplicate: true}, nil
		}
		return RefundResult{}, fmt.Errorf("%w: %v", ErrIdempotencyUnavailable, err)
	}

	customerDBID, customerLink, err := resolveCustomer(ctx, in.WorkspaceID, in.CustomerDBID, in.StripeCustomerID, in.ExternalID)
	if err != nil {
		abandonFailed(ctx, in.WorkspaceID, key)
		return RefundResult{}, err
	}

	res, err := recordRefundTx(ctx, in, customerDBID, customerLink, occurred, key)
	if err != nil {
		abandonFailed(ctx, in.WorkspaceID, key)
		return RefundResult{}, err
	}
	res.CustomerID = customerDBID
	return res, nil
}

func recordRefundTx(ctx context.Context, in RefundInput, customerDBID, customerLink string, occurred time.Time, key string) (RefundResult, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return RefundResult{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	if err := lockClaim(ctx, tx, in.WorkspaceID, key); err != nil {
		return RefundResult{}, err
	}

	// Serialise refunds of the same reference so two concurrent cumulative
	// webhooks cannot both compute their delta from the same baseline.
	if in.RefundOf != "" {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"refund:"+in.WorkspaceID+":"+in.RefundOf); err != nil {
			return RefundResult{}, err
		}
	}

	amount := in.Amount
	if in.CumulativeRefunded > 0 {
		var already int64
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(-SUM(amount), 0)::bigint FROM sale_events
			 WHERE workspace_id = $1 AND is_refund AND refund_of = $2
		`, in.WorkspaceID, in.RefundOf).Scan(&already); err != nil {
			return RefundResult{}, err
		}
		amount = RefundDelta(in.CumulativeRefunded, already)
		if amount == 0 {
			// Nothing new. Keep the claim (stamped) so redeliveries stay no-ops.
			if err := completeClaim(ctx, tx, in.WorkspaceID, key, "noop"); err != nil {
				return RefundResult{}, err
			}
			if err := tx.Commit(ctx); err != nil {
				return RefundResult{}, err
			}
			return RefundResult{Duplicate: true}, nil
		}
	}

	// Credit the refund to the link of the sale being refunded when it can be
	// found, otherwise to the customer's first-touch link.
	linkID := customerLink
	if in.InvoiceID != "" || in.RefundOf != "" {
		var orig string
		err := tx.QueryRow(ctx, `
			SELECT COALESCE(link_id::text, '') FROM sale_events
			 WHERE workspace_id = $1 AND customer_id = $2 AND NOT is_refund
			   AND (invoice_id = $3 OR invoice_id = $4 OR event_id = $4)
			 ORDER BY created_at
			 LIMIT 1
		`, in.WorkspaceID, customerDBID, nilIfEmpty(in.InvoiceID), nilIfEmpty(in.RefundOf)).Scan(&orig)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return RefundResult{}, err
		}
		if orig != "" {
			linkID = orig
		}
	}
	var linkArg any
	if linkID != "" {
		linkArg = linkID
	}

	var refundID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO sale_events (
			workspace_id, customer_id, link_id, event_name,
			amount, currency, payment_processor, invoice_id, recurring, metadata,
			amount_minor, occurred_at, source, event_id, is_refund, refund_of
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, FALSE, $9, $5, $10, $11, $12, TRUE, $13)
		RETURNING id::text
	`, in.WorkspaceID, customerDBID, linkArg, in.EventName,
		-amount, in.Currency, nilIfEmpty(in.PaymentProcessor), nilIfEmpty(in.InvoiceID),
		nullableJSON(in.Metadata), occurred, sourceOrDefault(in.Source), key, nilIfEmpty(in.RefundOf),
	).Scan(&refundID); err != nil {
		return RefundResult{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE customers SET sale_amount = GREATEST(sale_amount - $2, 0), updated_at = NOW()
		 WHERE id = $1`, customerDBID, amount); err != nil {
		return RefundResult{}, err
	}
	if linkID != "" {
		if _, err := tx.Exec(ctx,
			`UPDATE links SET sale_amount = GREATEST(sale_amount - $2, 0) WHERE id = $1`,
			linkID, amount); err != nil {
			return RefundResult{}, err
		}
	}
	if err := completeClaim(ctx, tx, in.WorkspaceID, key, refundID); err != nil {
		return RefundResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RefundResult{}, err
	}
	return RefundResult{RefundID: refundID, LinkID: linkID, Amount: amount}, nil
}
