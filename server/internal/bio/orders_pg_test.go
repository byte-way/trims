package bio

import (
	"context"
	"testing"
)

// The order pipeline, against real Postgres.
//
// These are the tests that matter most in the package, because the thing under test is
// money. Paddle retries a live delivery up to 60 times over ~3 days and every retry
// carries the same transaction id, so "this handler runs twice" is not a hypothetical:
// it is the documented delivery contract. A pipeline that double-counts on retry
// overstates a creator's revenue, and nothing about that is visible until they reconcile
// against their own provider dashboard and find TRIMS disagrees.
//
// Run: TRIMS_TEST_DATABASE_URL pointed at a LOCAL Postgres.

// seedProduct creates a page and a product to sell.
func seedProduct(t *testing.T, h *harness, priceMinor int, currency string) (pageID, productID string) {
	t.Helper()
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "shopfront", Title: "Shop",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	err = h.pool.QueryRow(ctx, `
		INSERT INTO bio_products (workspace_id, page_id, product_type, name,
		                          unit_price_minor, currency, payment_provider, delivery_type)
		VALUES ($1::uuid, $2::uuid, 'digital_download', 'Preset pack', $3, $4, 'paddle', 'url')
		RETURNING id::text`, h.ws, page.ID, priceMinor, currency).Scan(&productID)
	if err != nil {
		t.Fatalf("insert product: %v", err)
	}
	return page.ID, productID
}

func paidOrder(productID, txnID string, amount int, currency string) OrderInput {
	return OrderInput{
		ProviderTransactionID: txnID,
		ProviderCheckoutID:    txnID,
		Provider:              "paddle",
		ProductID:             productID,
		CustomerEmail:         "Buyer@Example.com",
		CustomerName:          "Ada Buyer",
		AmountMinor:           amount,
		Currency:              currency,
		Paid:                  true,
		ReferringBlockID:      "",
		UTMSource:             "instagram",
		UTMMedium:             "bio",
		UTMCampaign:           "spring",
		VisitorGeo:            "PT",
		VisitorDevice:         "mobile",
	}
}

// The happy path, and the attribution that justifies selling inside TRIMS.
func TestPGRecordOrderCapturesAttribution(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID, productID := seedProduct(t, h, 2500, "usd")

	res, err := RecordOrder(ctx, paidOrder(productID, "txn_001", 2500, "usd"))
	if err != nil {
		t.Fatalf("RecordOrder: %v", err)
	}
	if !res.NewlyPaid {
		t.Error("first paid delivery did not report NewlyPaid, so no delivery email would be sent")
	}
	if res.CustomerID == "" {
		t.Error("no customer was created for a sale with an email")
	}

	var status, utm, geo, currency string
	var amount int
	if err := h.pool.QueryRow(ctx, `
		SELECT status, COALESCE(utm_source,''), COALESCE(visitor_geo,''), currency, amount_minor
		  FROM bio_orders WHERE provider_transaction_id = 'txn_001'
	`).Scan(&status, &utm, &geo, &currency, &amount); err != nil {
		t.Fatalf("read order: %v", err)
	}
	if status != "paid" || amount != 2500 || currency != "usd" {
		t.Errorf("order = status %q amount %d currency %q; want paid/2500/usd", status, amount, currency)
	}
	// The moat. Without this, a bio sale is just a sale and the feature has no reason
	// to live inside a link analytics product.
	if utm != "instagram" || geo != "PT" {
		t.Errorf("attribution lost: utm_source=%q geo=%q", utm, geo)
	}

	// Email must be stored lowercased, or the same buyer becomes two customers.
	var email string
	h.pool.QueryRow(ctx, `SELECT email FROM bio_customers WHERE id = $1::uuid`, res.CustomerID).Scan(&email)
	if email != "buyer@example.com" {
		t.Errorf("customer email = %q, want lowercased", email)
	}

	// Counters.
	var sales int
	var revenue int64
	h.pool.QueryRow(ctx, `SELECT sales_count, revenue_minor FROM bio_products WHERE id = $1::uuid`,
		productID).Scan(&sales, &revenue)
	if sales != 1 || revenue != 2500 {
		t.Errorf("product counters = %d sales / %d minor; want 1 / 2500", sales, revenue)
	}
	var pageRevenue float64
	h.pool.QueryRow(ctx, `SELECT total_revenue FROM bio_pages WHERE id = $1::uuid`, pageID).Scan(&pageRevenue)
	if pageRevenue != 25 {
		t.Errorf("page total_revenue = %v, want 25 (major units)", pageRevenue)
	}
}

// The central test. A retried delivery must not create a second order or count revenue
// twice, and must not report NewlyPaid again.
func TestPGRecordOrderIsIdempotent(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	_, productID := seedProduct(t, h, 2500, "usd")

	first, err := RecordOrder(ctx, paidOrder(productID, "txn_dup", 2500, "usd"))
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	if !first.NewlyPaid {
		t.Fatal("CONTROL FAILED: first delivery was not NewlyPaid, so the assertions below prove nothing")
	}

	// Paddle re-sends the identical payload. Five times, because 60 is the live budget.
	for i := 0; i < 5; i++ {
		again, err := RecordOrder(ctx, paidOrder(productID, "txn_dup", 2500, "usd"))
		if err != nil {
			t.Fatalf("retry %d: %v", i, err)
		}
		if again.OrderID != first.OrderID {
			t.Fatalf("retry %d created a second order (%s vs %s)", i, again.OrderID, first.OrderID)
		}
		if again.NewlyPaid {
			t.Fatalf("retry %d reported NewlyPaid, so the customer receives another copy of "+
				"their download link on every webhook retry", i)
		}
	}

	var orders int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_orders`).Scan(&orders)
	if orders != 1 {
		t.Errorf("%d orders exist after six deliveries of one transaction, want 1", orders)
	}
	var sales int
	var revenue int64
	h.pool.QueryRow(ctx, `SELECT sales_count, revenue_minor FROM bio_products WHERE id = $1::uuid`,
		productID).Scan(&sales, &revenue)
	if sales != 1 || revenue != 2500 {
		t.Errorf("counters after retries = %d sales / %d minor; want 1 / 2500. Revenue is "+
			"being counted per delivery instead of per sale.", sales, revenue)
	}
	var spent int64
	h.pool.QueryRow(ctx, `SELECT total_spent_minor FROM bio_customers WHERE id = $1::uuid`,
		first.CustomerID).Scan(&spent)
	if spent != 2500 {
		t.Errorf("customer lifetime spend = %d, want 2500", spent)
	}
}

// A pending checkout that later settles must move the counters exactly once, on the
// transition. This is the ordinary Paddle sequence: transaction.created then .completed.
func TestPGPendingThenPaidCountsOnce(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	_, productID := seedProduct(t, h, 999, "usd")

	pending := paidOrder(productID, "txn_seq", 999, "usd")
	pending.Paid = false
	res, err := RecordOrder(ctx, pending)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if res.NewlyPaid {
		t.Error("an unpaid checkout reported NewlyPaid; the download would be delivered before payment")
	}
	var sales int
	h.pool.QueryRow(ctx, `SELECT sales_count FROM bio_products WHERE id = $1::uuid`, productID).Scan(&sales)
	if sales != 0 {
		t.Errorf("sales_count = %d after an unpaid checkout, want 0", sales)
	}

	settled, err := RecordOrder(ctx, paidOrder(productID, "txn_seq", 999, "usd"))
	if err != nil {
		t.Fatalf("settled: %v", err)
	}
	if !settled.NewlyPaid {
		t.Error("the pending -> paid transition did not report NewlyPaid, so nothing is delivered")
	}
	h.pool.QueryRow(ctx, `SELECT sales_count FROM bio_products WHERE id = $1::uuid`, productID).Scan(&sales)
	if sales != 1 {
		t.Errorf("sales_count = %d after settlement, want 1", sales)
	}
}

// A later, thinner delivery must not erase attribution the first one captured. A refund
// event carries no UTM data, and losing the attribution of a sale because it was later
// refunded would corrupt the reporting this feature exists for.
func TestPGLaterDeliveryDoesNotEraseAttribution(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	_, productID := seedProduct(t, h, 500, "usd")

	if _, err := RecordOrder(ctx, paidOrder(productID, "txn_attr", 500, "usd")); err != nil {
		t.Fatalf("first: %v", err)
	}

	thin := OrderInput{
		ProviderTransactionID: "txn_attr", Provider: "paddle", ProductID: productID,
		CustomerEmail: "buyer@example.com", AmountMinor: 500, Currency: "usd", Paid: true,
		// No UTM, no geo: exactly what a refund or a late status event looks like.
	}
	if _, err := RecordOrder(ctx, thin); err != nil {
		t.Fatalf("thin: %v", err)
	}

	var utm, geo string
	h.pool.QueryRow(ctx, `
		SELECT COALESCE(utm_source,''), COALESCE(visitor_geo,'')
		  FROM bio_orders WHERE provider_transaction_id = 'txn_attr'`).Scan(&utm, &geo)
	if utm != "instagram" || geo != "PT" {
		t.Errorf("attribution was overwritten by a later event: utm=%q geo=%q", utm, geo)
	}
}

// A settled zero-amount transaction is a free product, not a sale.
func TestPGZeroAmountIsFreeNotPaid(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	_, productID := seedProduct(t, h, 0, "usd")

	if _, err := RecordOrder(ctx, paidOrder(productID, "txn_free", 0, "usd")); err != nil {
		t.Fatalf("RecordOrder: %v", err)
	}
	var status string
	h.pool.QueryRow(ctx, `SELECT status FROM bio_orders WHERE provider_transaction_id = 'txn_free'`).Scan(&status)
	if status != "free" {
		t.Errorf("status = %q for a zero-amount transaction, want free so it is not counted as revenue", status)
	}
}

// A webhook naming an unknown product must be refused rather than guessed at, and a
// missing transaction id must be refused because without it retries cannot be deduped.
func TestPGRecordOrderRejectsBadInput(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	_, productID := seedProduct(t, h, 100, "usd")

	if _, err := RecordOrder(ctx, paidOrder("11111111-2222-3333-4444-555555555555", "txn_x", 100, "usd")); err == nil {
		t.Error("an order was recorded against a product that does not exist")
	}
	noTxn := paidOrder(productID, "", 100, "usd")
	if _, err := RecordOrder(ctx, noTxn); err == nil {
		t.Error("an order with no provider transaction id was accepted; retries could not be deduped")
	}
}

// The ledger gates non-idempotent side effects. First sight claims it; every later sight
// does not.
func TestPGWebhookEventLedgerClaimsOnce(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	claim := func(id string) bool {
		tx, err := h.pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		defer tx.Rollback(ctx)
		ok, err := ClaimWebhookEvent(ctx, tx, id, "paddle", "transaction.completed", h.ws)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return ok
	}

	if !claim("evt_1") {
		t.Fatal("CONTROL FAILED: first sight of an event did not claim it")
	}
	for i := 0; i < 3; i++ {
		if claim("evt_1") {
			t.Fatalf("attempt %d re-claimed an event already processed; the delivery email "+
				"would be sent again", i)
		}
	}
	if !claim("evt_2") {
		t.Error("a different event id was not claimable")
	}

	seen, err := WebhookEventSeen(ctx, "evt_1")
	if err != nil || !seen {
		t.Errorf("WebhookEventSeen(evt_1) = %v, %v; want true", seen, err)
	}
	// An empty id cannot be deduped and must report unclaimed rather than
	// swallowing the event.
	if claim("") {
		t.Error("an empty event id was claimed")
	}
}

// Zero-decimal currencies. ¥1000 is 1000 minor units and means ¥1000, so the page total
// must be 1000 rather than 10.
func TestPGZeroDecimalCurrencyRevenue(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID, productID := seedProduct(t, h, 1000, "jpy")

	if _, err := RecordOrder(ctx, paidOrder(productID, "txn_jpy", 1000, "jpy")); err != nil {
		t.Fatalf("RecordOrder: %v", err)
	}
	var pageRevenue float64
	h.pool.QueryRow(ctx, `SELECT total_revenue FROM bio_pages WHERE id = $1::uuid`, pageID).Scan(&pageRevenue)
	if pageRevenue != 1000 {
		t.Errorf("JPY page revenue = %v, want 1000. A divide-by-100 has crept in, which "+
			"understates every yen price by two orders of magnitude.", pageRevenue)
	}
}
