package conversions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Conversion idempotency.
//
// The same sale can arrive twice (a provider retry, a double-fired webhook, a
// client retrying after a timeout), and each copy would add to the revenue
// totals. So every conversion claims an event id first, and a second claim for
// the same id is refused. The claim runs before the event is stored, as one
// INSERT ... ON CONFLICT in Postgres.

// Event type constants written to conversion_dedupe.event_type.
const (
	EventTypeLead    = "lead"
	EventTypeSale    = "sale"
	EventTypeRefund  = "refund"
	EventTypeRenewal = "renewal"
)

// ErrDuplicate reports that this event has already been processed. It carries the
// original result, so a retry gets the same answer as the first call instead of
// an error the caller must handle.
type ErrDuplicate struct {
	EventID  string
	ResultID string
}

func (e ErrDuplicate) Error() string {
	return fmt.Sprintf("conversion %s already processed", e.EventID)
}

// DeriveEventID builds a stable idempotency key for an event that did not carry
// one: a hash of the workspace, the type, the customer id, the amount and the UTC
// day.
//
// Day granularity catches the common duplicate, a retry minutes later, at the
// cost of merging two real same-day purchases of the same amount by one customer.
// A caller with repeat same-day purchases should pass its own event id, and then
// this never runs.
func DeriveEventID(workspaceID, eventType, naturalRef string, amountMinor int64, occurredAt time.Time) string {
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	h := sha256.New()
	// Length-prefixed so the fields cannot be confused with each other. Plain
	// concatenation would make ("ab","c") and ("a","bc") hash identically, so a
	// customer id ending in a digit could collide with an amount.
	for _, part := range []string{
		workspaceID,
		strings.ToLower(strings.TrimSpace(eventType)),
		strings.TrimSpace(naturalRef),
		fmt.Sprintf("%d", amountMinor),
		occurredAt.UTC().Format("2006-01-02"),
	} {
		fmt.Fprintf(h, "%d:%s|", len(part), part)
	}
	return "auto_" + hex.EncodeToString(h.Sum(nil)[:16])
}

// DeriveLeadEventID is DeriveEventID for leads, with the event name folded into the
// natural reference, so "Sign up" and "Trial started" for the same customer on the
// same day get different keys. The name is case- and whitespace-normalised so a
// retry that only differs in casing still dedupes. Sale keys leave the
// name out: existing derived sale keys must keep matching retries.
func DeriveLeadEventID(workspaceID, externalID, eventName string, occurredAt time.Time) string {
	name := strings.ToLower(strings.Join(strings.Fields(eventName), " "))
	ref := fmt.Sprintf("%d:%s|%s", len(strings.TrimSpace(externalID)), strings.TrimSpace(externalID), name)
	return DeriveEventID(workspaceID, EventTypeLead, ref, 0, occurredAt)
}

// NormalizeEventID trims and bounds a caller-supplied key. It lands in a TEXT
// primary key, so an overlong key is hashed rather than rejected.
func NormalizeEventID(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if len(v) > 200 {
		sum := sha256.Sum256([]byte(v))
		return "trunc_" + hex.EncodeToString(sum[:16])
	}
	return v
}

// Claim reserves an event id for processing. It returns nil when the caller owns
// the event, and ErrDuplicate (with the original result id) when it was already
// handled.
//
// The claim is written before the event and released by Abandon if the event
// insert fails, so a retry can never slip in between the two writes. Any failure
// other than a conflict fails the request: admitting an event whose uniqueness
// could not be checked is how revenue gets doubled.
func Claim(ctx context.Context, workspaceID, eventID, eventType string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	if workspaceID == "" || eventID == "" {
		return errors.New("workspaceID and eventID required")
	}

	var inserted bool
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO conversion_dedupe (workspace_id, event_id, event_type)
		VALUES ($1, $2, $3)
		ON CONFLICT (workspace_id, event_id) DO NOTHING
		RETURNING true
	`, workspaceID, eventID, eventType).Scan(&inserted)

	if err == nil && inserted {
		return nil
	}
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("claim conversion: %w", err)
	}

	// ErrNoRows means ON CONFLICT DO NOTHING suppressed the insert: someone else
	// owns this event id. Read back what it produced so the caller can replay the
	// original response.
	var resultID *string
	if err := db.Pool.QueryRow(ctx,
		`SELECT result_id FROM conversion_dedupe WHERE workspace_id = $1 AND event_id = $2`,
		workspaceID, eventID).Scan(&resultID); err != nil {
		// The row exists (we just conflicted on it) but is unreadable. Still a
		// duplicate: report it as one without a result rather than admitting the
		// event.
		return ErrDuplicate{EventID: eventID}
	}
	dup := ErrDuplicate{EventID: eventID}
	if resultID != nil {
		dup.ResultID = *resultID
	}
	return dup
}

// Abandon releases a claim whose event failed to persist, so a retry can still
// record the conversion instead of being told it was already processed.
func Abandon(ctx context.Context, workspaceID, eventID string) {
	if db.Pool == nil || workspaceID == "" || eventID == "" {
		return
	}
	_, _ = db.Pool.Exec(ctx,
		`DELETE FROM conversion_dedupe
		  WHERE workspace_id = $1 AND event_id = $2 AND result_id IS NULL`,
		workspaceID, eventID)
}
