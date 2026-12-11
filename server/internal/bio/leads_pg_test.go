package bio

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Email capture, against real Postgres.
//
// The endpoint calling this is public and unauthenticated, so most of these tests are
// about what it refuses. The specific harms being guarded against:
//
//   * writing arbitrary tags onto real subscribers, poisoning the segments a creator
//     later emails
//   * attaching a lead to a workspace the caller does not own
//   * turning a public form into an oracle for "does this person follow this creator"
//   * an unsubscribe link that lets anyone unsubscribe anyone

// seedCapturePage publishes a page carrying an email_capture block with tags.
func seedCapturePage(t *testing.T, h *harness, slug string, tags []string) (pageID, blockID string) {
	t.Helper()
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: slug, Title: slug,
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}

	schema, _, err := GetSchema(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("GetSchema: %v", err)
	}
	props := map[string]any{"title": "Join the list"}
	if tags != nil {
		anyTags := make([]any, 0, len(tags))
		for _, tg := range tags {
			anyTags = append(anyTags, tg)
		}
		props["tags"] = anyTags
	}
	schema.Sections = append(schema.Sections, Section{Type: "email_capture", Visible: true, Props: props})

	if _, err := SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: h.ws, PageID: page.ID, UserID: h.user, Schema: schema, Source: "manual",
	}); err != nil {
		t.Fatalf("SaveSchema: %v", err)
	}
	if err := Publish(ctx, h.ws, page.ID); err != nil {
		t.Fatalf("Publish: %v", err)
	}

	// Read the published schema back for the id the validator assigned.
	saved, _, err := GetSchema(ctx, h.ws, page.ID)
	if err != nil {
		t.Fatalf("GetSchema after publish: %v", err)
	}
	for _, s := range saved.Sections {
		if s.Type == "email_capture" {
			blockID = s.ID
		}
	}
	if blockID == "" {
		t.Fatal("the capture block has no id after saving")
	}
	return page.ID, blockID
}

func TestPGCaptureLeadStoresSubscriber(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID, blockID := seedCapturePage(t, h, "leadpage", []string{"newsletter", "spring"})

	res, err := CaptureLead(ctx, LeadInput{
		PageID: pageID, BlockID: blockID, Email: "  Ada@Example.COM ", Name: " Ada L ",
	})
	if err != nil {
		t.Fatalf("CaptureLead: %v", err)
	}
	if !res.Created {
		t.Error("a first-time signup was not reported as new")
	}

	var email, name, sourceType, firstSource string
	var subscribed bool
	var token string
	var tags []string
	if err := h.pool.QueryRow(ctx, `
		SELECT email, COALESCE(name,''), source_type, COALESCE(first_source,''),
		       subscribed, unsubscribe_token, tags
		  FROM bio_customers WHERE id = $1::uuid
	`, res.CustomerID).Scan(&email, &name, &sourceType, &firstSource, &subscribed, &token, &tags); err != nil {
		t.Fatalf("read customer: %v", err)
	}

	// Lower-cased, or the same person becomes two subscribers and gets mailed twice.
	if email != "ada@example.com" {
		t.Errorf("email = %q, want lower-cased and trimmed", email)
	}
	if name != "Ada L" {
		t.Errorf("name = %q, want trimmed", name)
	}
	if sourceType != "email_capture" || firstSource != blockID {
		t.Errorf("source = %q/%q, want email_capture and the block id", sourceType, firstSource)
	}
	if !subscribed {
		t.Error("a new signup is not subscribed")
	}
	// §20: the unsubscribe link must use a random token, never the customer id.
	if token == "" || token == res.CustomerID {
		t.Errorf("unsubscribe_token = %q; it must be random and must not be the customer id, "+
			"or anyone can unsubscribe anyone by guessing", token)
	}
	if len(tags) != 2 {
		t.Errorf("tags = %v, want the two configured on the block", tags)
	}
}

// The tag guard. Tags come from the stored published schema, never from the caller, so a
// public form cannot be used to write arbitrary segments onto real subscribers.
func TestPGCaptureLeadTagsComeFromTheSchemaNotTheCaller(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID, blockID := seedCapturePage(t, h, "tagpage", []string{"legit"})

	// LeadInput has no tags field at all, that is the design. The closest an attacker can
	// get is naming a block id that is not a capture block, or one that does not exist.
	for _, bogus := range []string{"", "99999999-9999-9999-9999-999999999999"} {
		res, err := CaptureLead(ctx, LeadInput{
			PageID: pageID, BlockID: bogus, Email: "x" + bogus + "@example.com",
		})
		if err != nil {
			t.Fatalf("CaptureLead(%q): %v", bogus, err)
		}
		var tags []string
		h.pool.QueryRow(ctx, `SELECT tags FROM bio_customers WHERE id = $1::uuid`, res.CustomerID).Scan(&tags)
		if len(tags) != 0 {
			t.Errorf("block id %q produced tags %v; only a real capture block's configured "+
				"tags may be applied", bogus, tags)
		}
	}

	// The real block does apply its tags, so the assertions above are about
	// provenance rather than tags being broken.
	res, err := CaptureLead(ctx, LeadInput{PageID: pageID, BlockID: blockID, Email: "real@example.com"})
	if err != nil {
		t.Fatalf("CaptureLead: %v", err)
	}
	var tags []string
	h.pool.QueryRow(ctx, `SELECT tags FROM bio_customers WHERE id = $1::uuid`, res.CustomerID).Scan(&tags)
	if len(tags) != 1 || tags[0] != "legit" {
		t.Fatalf("CONTROL FAILED: the configured tag was not applied, got %v", tags)
	}
}

// A repeat submission is idempotent, reports Created=false, and unions tags rather than
// replacing them: a subscriber who signs up through two blocks belongs to both segments.
func TestPGCaptureLeadIsIdempotentAndUnionsTags(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageA, blockA := seedCapturePage(t, h, "pagea", []string{"from-a"})

	first, err := CaptureLead(ctx, LeadInput{PageID: pageA, BlockID: blockA, Email: "dup@example.com", Name: "Dup"})
	if err != nil {
		t.Fatalf("first: %v", err)
	}
	if !first.Created {
		t.Fatal("CONTROL FAILED: the first signup was not new")
	}

	for i := 0; i < 3; i++ {
		again, err := CaptureLead(ctx, LeadInput{PageID: pageA, BlockID: blockA, Email: "DUP@example.com"})
		if err != nil {
			t.Fatalf("repeat %d: %v", i, err)
		}
		if again.CustomerID != first.CustomerID {
			t.Fatalf("repeat %d created a second subscriber for the same address", i)
		}
		if again.Created {
			t.Errorf("repeat %d reported a new subscriber, which would overstate signups", i)
		}
	}

	var count int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_customers`).Scan(&count)
	if count != 1 {
		t.Errorf("%d subscribers exist after four submissions of one address, want 1", count)
	}
	// A blank name on a repeat must not erase the one already stored.
	var name string
	h.pool.QueryRow(ctx, `SELECT COALESCE(name,'') FROM bio_customers WHERE id = $1::uuid`,
		first.CustomerID).Scan(&name)
	if name != "Dup" {
		t.Errorf("name = %q after a nameless repeat, want it preserved", name)
	}

	// Signing up through a second block on a second page adds that segment.
	pageB, blockB := seedCapturePage(t, h, "pageb", []string{"from-b"})
	if _, err := CaptureLead(ctx, LeadInput{PageID: pageB, BlockID: blockB, Email: "dup@example.com"}); err != nil {
		t.Fatalf("second page: %v", err)
	}
	var tags []string
	h.pool.QueryRow(ctx, `SELECT tags FROM bio_customers WHERE id = $1::uuid`, first.CustomerID).Scan(&tags)
	if len(tags) != 2 {
		t.Errorf("tags = %v, want both segments; replacing would drop them from the first list", tags)
	}
}

// A draft page captures nothing. Otherwise a page nobody can reach can still collect
// addresses, which is not a state a creator ever intended.
func TestPGCaptureLeadRefusesUnpublishedPage(t *testing.T) {
	h := setup(t)
	ctx := context.Background()

	page, err := CreatePage(ctx, CreatePageInput{
		WorkspaceID: h.ws, UserID: h.user, Slug: "unpub", Title: "Draft",
	})
	if err != nil {
		t.Fatalf("CreatePage: %v", err)
	}
	if _, err := CaptureLead(ctx, LeadInput{PageID: page.ID, Email: "a@example.com"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("draft page returned %v, want ErrNotFound", err)
	}
	if _, err := CaptureLead(ctx, LeadInput{
		PageID: "99999999-9999-9999-9999-999999999999", Email: "a@example.com",
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown page returned %v, want ErrNotFound", err)
	}

	var count int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_customers`).Scan(&count)
	if count != 0 {
		t.Errorf("%d subscribers written for unreachable pages, want 0", count)
	}
}

// Unsubscribe works by token, is idempotent, and never reveals whether a token is real.
func TestPGUnsubscribeByTokenOnly(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	pageID, blockID := seedCapturePage(t, h, "unsubpage", nil)

	res, err := CaptureLead(ctx, LeadInput{PageID: pageID, BlockID: blockID, Email: "bye@example.com"})
	if err != nil {
		t.Fatalf("CaptureLead: %v", err)
	}
	var token string
	h.pool.QueryRow(ctx, `SELECT unsubscribe_token FROM bio_customers WHERE id = $1::uuid`,
		res.CustomerID).Scan(&token)

	// The customer id must not work as a token.
	if err := Unsubscribe(ctx, res.CustomerID); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	var subscribed bool
	h.pool.QueryRow(ctx, `SELECT subscribed FROM bio_customers WHERE id = $1::uuid`,
		res.CustomerID).Scan(&subscribed)
	if !subscribed {
		t.Fatal("the customer id worked as an unsubscribe token, so anyone can unsubscribe anyone")
	}

	// An unknown token is accepted: an unsubscribe page must not confirm whether
	// a token exists.
	if err := Unsubscribe(ctx, "not-a-real-token"); err != nil {
		t.Errorf("an unknown token returned %v, want nil", err)
	}

	// The real token works, and twice is fine.
	for i := 0; i < 2; i++ {
		if err := Unsubscribe(ctx, token); err != nil {
			t.Fatalf("Unsubscribe attempt %d: %v", i, err)
		}
	}
	var unsubAt *string
	h.pool.QueryRow(ctx, `SELECT subscribed, unsubscribed_at::text FROM bio_customers WHERE id = $1::uuid`,
		res.CustomerID).Scan(&subscribed, &unsubAt)
	if subscribed {
		t.Error("the real token did not unsubscribe")
	}
	if unsubAt == nil {
		t.Error("unsubscribed_at was not recorded")
	}

	// Filling the form in again is a deliberate opt-in by the address owner, so it
	// restores the subscription.
	if _, err := CaptureLead(ctx, LeadInput{PageID: pageID, BlockID: blockID, Email: "bye@example.com"}); err != nil {
		t.Fatalf("resubscribe: %v", err)
	}
	h.pool.QueryRow(ctx, `SELECT subscribed FROM bio_customers WHERE id = $1::uuid`,
		res.CustomerID).Scan(&subscribed)
	if !subscribed {
		t.Error("re-submitting the form did not restore the subscription")
	}
}

// Address shape. Not an RFC 5322 implementation: the only real test of an address is
// delivering to it. This rejects what is definitely broken.
func TestNormalizeEmail(t *testing.T) {
	good := map[string]string{
		"Ada@Example.com":           "ada@example.com",
		"  spaced@example.com  ":    "spaced@example.com",
		"a.b+tag@sub.example.co.uk": "a.b+tag@sub.example.co.uk",
		"x@y.io":                    "x@y.io",
		// Unusual but deliverable, and rejecting these is the classic over-strict-regex
		// mistake.
		"first'last@example.com": "first'last@example.com",
		"weird!#$%@example.com":  "weird!#$%@example.com",
	}
	for in, want := range good {
		got, ok := NormalizeEmail(in)
		if !ok {
			t.Errorf("NormalizeEmail(%q) rejected a valid address", in)
			continue
		}
		if got != want {
			t.Errorf("NormalizeEmail(%q) = %q, want %q", in, got, want)
		}
	}

	bad := []string{
		"", "   ", "noatsign", "@example.com", "user@", "user@nodot",
		"user@.example.com", "user@example.com.", ".user@example.com", "user.@example.com",
		"a..b@example.com",
		"has space@example.com", "user@exam ple.com",
		"a@b.com,c@d.com",       // a list, not an address
		"<a@b.com>",             // a header, not an address
		"a@b.com\nBcc: c@d.com", // header injection
		strings.Repeat("a", 250) + "@example.com",
		strings.Repeat("a", 65) + "@example.com", // local part over 64
	}
	for _, in := range bad {
		if got, ok := NormalizeEmail(in); ok {
			t.Errorf("NormalizeEmail(%q) accepted it as %q", in, got)
		}
	}
}

// The block must be usable at the current phase, or the builder offers a control that
// Validate then refuses.
func TestEmailCaptureBlockIsAvailable(t *testing.T) {
	if !KnownBlockType("email_capture") {
		t.Fatal("email_capture is not a known block type")
	}
	for _, b := range AvailableBlockTypes(currentPhase) {
		if b == "email_capture" {
			return
		}
	}
	t.Errorf("email_capture is not available at phase %d", currentPhase)
}

// A capture block round-trips its tags, which is what the capture path reads.
func TestEmailCaptureTagsRoundTrip(t *testing.T) {
	s := DefaultSchema("List")
	s.Sections = append(s.Sections, Section{
		Type: "email_capture", Visible: true,
		Props: map[string]any{
			"title": "Join", "tags": []any{"a", "b"},
		},
	})
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back PageSchema
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	got := back.Sections[len(back.Sections)-1]
	tags, _ := got.Props["tags"].([]any)
	if len(tags) != 2 {
		t.Errorf("tags round-tripped to %v, want two entries", got.Props["tags"])
	}
}
