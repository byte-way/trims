package events

import (
	"testing"
	"time"
)

// Dispatch hands lead.created and sale.created to the postback hook, and no
// other event. The hook runs before the webhook lookup, so no database is needed.
func TestDispatchSendsConversionsToTheHook(t *testing.T) {
	got := make(chan string, 4)
	orig := OnConversion
	OnConversion = func(_, eventType string, _ map[string]any) { got <- eventType }
	t.Cleanup(func() { OnConversion = orig })

	for _, e := range []string{"link.created", "lead.created", "sale.created", "link.clicked"} {
		Dispatch("ws-1", e, nil)
	}

	seen := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for len(seen) < 2 {
		select {
		case e := <-got:
			seen[e] = true
		case <-deadline:
			t.Fatalf("hook saw %v, want lead.created and sale.created", seen)
		}
	}
	if !seen["lead.created"] || !seen["sale.created"] {
		t.Fatalf("hook saw %v", seen)
	}
	select {
	case e := <-got:
		t.Fatalf("hook also got %q", e)
	case <-time.After(100 * time.Millisecond):
	}
}
