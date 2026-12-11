package stripeintegration

import (
	"testing"
	"time"

	"github.com/byte-way/trims/server/internal/conversions"
	"github.com/byte-way/trims/server/internal/events"
)

// A redelivered Stripe event records nothing new, so it must not reach
// webhooks or postbacks a second time.
func TestAnnounceSkipsDuplicates(t *testing.T) {
	got := make(chan string, 4)
	orig := events.OnConversion
	events.OnConversion = func(_, eventType string, data map[string]any) {
		got <- eventType + " " + data["invoiceId"].(string)
	}
	t.Cleanup(func() { events.OnConversion = orig })

	announceSale("ws-1", conversions.SaleResult{SaleID: "old", Duplicate: true}, "cus_1", 4900, "usd", "in_old")
	announceSale("ws-1", conversions.SaleResult{SaleID: "new"}, "cus_1", 4900, "usd", "in_new")

	select {
	case e := <-got:
		if e != "sale.created in_new" {
			t.Fatalf("announced %q", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the new sale was not announced")
	}
	select {
	case e := <-got:
		t.Fatalf("the duplicate was announced: %q", e)
	case <-time.After(100 * time.Millisecond):
	}
}
