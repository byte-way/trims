package bio

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Email capture.
//
// A visitor typing their address into a bio page. The endpoint that calls this is public
// and unauthenticated, which makes almost every decision here a decision about abuse.
//
// Tags and the page come from the schema, not the request.
// An email_capture block can carry `tags`, set by the creator in the builder to segment
// who signed up through which block. Those tags are read from the stored, published
// schema, keyed on the block id the form reports.
//
// Accepting them from the form post instead would let anyone with the endpoint URL write
// arbitrary tags onto real subscribers in someone else's workspace: poisoning the
// segments a creator later emails. Same for the workspace, which is derived from the page
// row. The form supplies only the address, the name, and which block it came from.
//
// It never reveals whether an address is already known.
// Capture is an idempotent upsert and the caller gets the same answer either way. A
// distinguishable "already subscribed" response turns a public form into an oracle for
// testing whether a given person follows a given creator, which for some creators is
// sensitive information.
//
// Re-subscribing is allowed, unsubscribing is not undone.
// Someone who unsubscribed and then fills the form in again is opting back
// in, so `subscribed` is restored. That is a real action by the address owner. What is not
// done is resetting it on any other write path (an order, say) because a purchase is
// not consent to be emailed.

// LeadInput is one form submission.
type LeadInput struct {
	PageID string
	// BlockID names the email_capture block. Used to look its tags up in the stored
	// schema, and recorded as the lead's source.
	BlockID string

	Email string
	Name  string
}

// LeadResult is what the handler reports.
type LeadResult struct {
	CustomerID string
	// Created distinguishes a new subscriber from a repeat submission. For the server log
	// and the creator's counters only: the HTTP response is identical either way.
	Created bool
}

// ErrInvalidEmail reports an address that cannot be stored.
var ErrInvalidEmail = errors.New("that does not look like an email address")

// CaptureLead records a subscriber against a published page.
func CaptureLead(ctx context.Context, in LeadInput) (*LeadResult, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	email, ok := NormalizeEmail(in.Email)
	if !ok {
		return nil, ErrInvalidEmail
	}
	name := strings.TrimSpace(in.Name)
	if len(name) > 120 {
		name = name[:120]
	}

	// The page must exist, be published, and not be deleted. Resolved here so the
	// workspace comes from the row rather than the request.
	var workspaceID string
	err := db.Pool.QueryRow(ctx, `
		SELECT workspace_id::text FROM bio_pages
		 WHERE id = $1::uuid AND status = 'published' AND deleted_at IS NULL
	`, in.PageID).Scan(&workspaceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	// Tags are read from the published schema, never from the caller. See the note above.
	tags := leadTagsForBlock(ctx, in.PageID, in.BlockID)

	var res LeadResult
	// xmax = 0 is true only for a freshly inserted row, which is how "new subscriber"
	// is distinguished from "submitted again" without a second query.
	//
	// Tags are UNIONed rather than replaced: a subscriber who signs up through two
	// different blocks belongs to both segments, and overwriting would drop them
	// from the first one.
	err = db.Pool.QueryRow(ctx, `
		INSERT INTO bio_customers (
			workspace_id, email, name, first_page_id, first_source, source_type,
			tags, subscribed, last_seen_at
		) VALUES (
			$1::uuid, $2, NULLIF($3,''), $4::uuid, NULLIF($5,''), 'email_capture',
			$6, TRUE, NOW()
		)
		ON CONFLICT (workspace_id, email) DO UPDATE SET
			name = COALESCE(NULLIF(EXCLUDED.name,''), bio_customers.name),
			tags = ARRAY(SELECT DISTINCT unnest(bio_customers.tags || EXCLUDED.tags)),
			-- Filling the form in again is a deliberate opt-in by the address owner, so
			-- an earlier unsubscribe is reversed. Only on THIS path.
			subscribed = TRUE,
			unsubscribed_at = NULL,
			last_seen_at = NOW(),
			updated_at = NOW()
		RETURNING id::text, (xmax = 0)
	`, workspaceID, email, name, in.PageID, in.BlockID, tags).Scan(&res.CustomerID, &res.Created)
	if err != nil {
		return nil, err
	}

	// Start any welcome sequence this workspace has configured.
	//
	// Not fatal, and not conditional on res.Created.
	// Not fatal: the visitor asked to be added to a list, and that has happened. Reporting a
	// failure because a flow enrolment did not take would lose the address over a downstream
	// concern they have no idea exists.
	//
	// Not conditional on this being a new customer either. Somebody who unsubscribed and
	// then signed up again is opting back in, and the unique constraint on
	// (flow_id, customer_id) is what stops a genuine duplicate, so calling this every time
	// is both safe and the only way a resubscriber ever gets the sequence.
	if err := EnrollCustomer(ctx, workspaceID, res.CustomerID, TriggerNewSubscriber); err != nil {
		reportEnrollFailure(ctx, res.CustomerID, err)
	}
	return &res, nil
}

// reportEnrollFailure surfaces an enrolment failure without failing the capture.
//
// Indirected through a variable so internal/app can attach a logger; nil means silent, which
// is acceptable because the consequence is one subscriber missing a welcome email rather than
// anything a visitor experiences.
var reportEnrollFailure = func(context.Context, string, error) {}

// SetEnrollWarner installs the enrolment failure reporter.
func SetEnrollWarner(fn func(context.Context, string, error)) {
	if fn != nil {
		reportEnrollFailure = fn
	}
}

// leadTagsForBlock reads the tags a creator configured on the capture block.
//
// Best-effort: a page whose schema cannot be read still captures the address. Losing a
// segment label is a nuisance; losing the subscriber is the actual harm.
func leadTagsForBlock(ctx context.Context, pageID, blockID string) []string {
	if strings.TrimSpace(blockID) == "" {
		return []string{}
	}
	schema, err := publishedSchema(ctx, pageID)
	if err != nil || schema == nil {
		return []string{}
	}
	for _, s := range schema.Sections {
		if s.ID != blockID || s.Type != "email_capture" {
			continue
		}
		raw, _ := s.Props["tags"].([]any)
		out := make([]string, 0, len(raw))
		for _, v := range raw {
			t, _ := v.(string)
			t = strings.TrimSpace(t)
			// Bounded: tags are indexed and displayed, and a creator pasting a paragraph
			// into the field should not produce an unreadable segment name.
			if t != "" && len(t) <= 40 && len(out) < 10 {
				out = append(out, t)
			}
		}
		return out
	}
	return []string{}
}

// publishedSchema loads the schema a visitor is being served.
//
// Joins published_version_id, not current_version_id: an unpublished edit that added tags
// must not affect a live form, and an unpublished edit that removed a block must not stop
// the block currently on the page from working.
func publishedSchema(ctx context.Context, pageID string) (*PageSchema, error) {
	var raw []byte
	err := db.Pool.QueryRow(ctx, `
		SELECT v.schema_json
		  FROM bio_pages p
		  JOIN bio_page_versions v ON v.id = p.published_version_id
		 WHERE p.id = $1::uuid AND p.status = 'published' AND p.deleted_at IS NULL
	`, pageID).Scan(&raw)
	if err != nil {
		return nil, err
	}
	var s PageSchema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// NormalizeEmail lower-cases, trims, and does a shape check.
//
// Not a full RFC 5322 validator. The complete grammar accepts things no mail
// provider will deliver to, and every regex claiming to implement it rejects addresses
// that are valid. The only real test of an address is sending to it, so this
// rejects what is definitely broken (no @, nothing before or after it, no dot in the
// domain, whitespace, or absurd length) and lets the mail provider judge the rest.
//
// Lower-cased because the local part is technically case-sensitive and no real provider
// treats it that way; storing both cases would make one person two subscribers and mail
// them twice.
func NormalizeEmail(raw string) (string, bool) {
	e := strings.ToLower(strings.TrimSpace(raw))
	if e == "" || len(e) > 254 {
		return "", false
	}
	if strings.ContainsAny(e, " \t\r\n,;<>\"") {
		return "", false
	}
	at := strings.LastIndex(e, "@")
	if at <= 0 || at == len(e)-1 {
		return "", false
	}
	local, domain := e[:at], e[at+1:]
	if len(local) > 64 || strings.Contains(domain, "@") {
		return "", false
	}
	dot := strings.LastIndex(domain, ".")
	if dot <= 0 || dot == len(domain)-1 {
		return "", false
	}
	// A trailing or leading dot in either half is always wrong, and a "domain" of "a..b"
	// never resolves.
	if strings.HasPrefix(domain, ".") || strings.Contains(e, "..") ||
		strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") {
		return "", false
	}
	return e, true
}

// Unsubscribe marks a subscriber as opted out, by token.
//
// Keyed on the random token, not the customer id. A link built from a sequential or
// guessable id lets anybody unsubscribe anybody, and an unsubscribe link is sent in plain
// text to an inbox that may be shared or forwarded.
//
// Returns no error for an unknown token. An unsubscribe page must not reveal whether a
// token is real, and someone clicking an old link twice should see "you're unsubscribed"
// rather than an error.
func Unsubscribe(ctx context.Context, token string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	t := strings.TrimSpace(token)
	if t == "" {
		return nil
	}
	_, err := db.Pool.Exec(ctx, `
		UPDATE bio_customers
		   SET subscribed = FALSE, unsubscribed_at = COALESCE(unsubscribed_at, NOW()), updated_at = NOW()
		 WHERE unsubscribe_token = $1
	`, t)
	return err
}
