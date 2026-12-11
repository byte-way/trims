package addelivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// Persistence for destinations and deliveries.
//
// The token is encrypted on write (EncryptOrSelf) and decrypted on read
// (MaybeDecrypt), so a database dump never yields a usable Conversions API
// credential and pre-encryption rows still work. MaybeDecrypt is the tolerant read:
// a value written before cryptobox was enabled comes back as itself.

// Enqueue records the intent to deliver one conversion to every enabled
// destination in the workspace for that platform-eligible event.
//
// Called from the conversion recording path, after the conversion is durably
// stored, and best-effort: a failure to enqueue a forward must never fail the
// customer's own conversion. It writes rows only; the worker does the network I/O.
//
// Idempotent per (destination, event_id) via the unique index, so a double-fired
// webhook or a retried ingest call cannot create duplicate deliveries.
func Enqueue(ctx context.Context, workspaceID, eventID, eventType, sourceTable, sourceID string) {
	if db.Pool == nil || workspaceID == "" || eventID == "" {
		return
	}
	// Fan out to every enabled destination. One INSERT..SELECT so N destinations
	// cost one round trip, and ON CONFLICT DO NOTHING makes re-enqueue a no-op.
	_, _ = db.Pool.Exec(ctx, `
		INSERT INTO ad_event_deliveries
			(workspace_id, destination_id, event_id, event_type, source_table, source_id, status, next_retry_at)
		SELECT $1, d.id, $2, $3, $4, $5::uuid, 'pending', NOW()
		  FROM ad_destinations d
		 WHERE d.workspace_id = $1 AND d.enabled = TRUE AND d.deleted_at IS NULL
		ON CONFLICT (destination_id, event_id) DO NOTHING
	`, workspaceID, eventID, eventType, sourceTable, sourceID)
}

// dueDelivery is one claimed row plus everything needed to build and send it,
// joined so the worker does not round-trip per delivery.
type dueDelivery struct {
	id          string
	workspaceID string
	eventID     string
	eventType   string
	sourceTable string
	sourceID    string
	attempts    int
	dest        Destination
}

// claimLease is how long a claimed delivery is hidden from other claims while it is
// being processed. Long enough to cover a slow send (the HTTP client times out at
// 15s), short enough that a crashed worker's rows become deliverable again quickly.
const claimLease = 2 * time.Minute

// claimDue atomically claims a batch of deliveries that are ready to attempt.
//
// FOR UPDATE SKIP LOCKED lets multiple workers run without handing the same delivery
// to two of them: each claims a disjoint set.
//
// It advances next_retry_at by a short lease and does not touch attempts. Two
// reasons, both learned the hard way:
//
//   - Leasing (not status-flipping) means a worker that crashes or a tick that times
//     out mid-batch leaves the row to be re-claimed after the lease, rather than
//     stuck in a transient state forever.
//   - attempts must count sends, not claims. Incrementing it here would let a tick
//     that claimed 50 rows but processed 10 before its deadline burn 40 rows' retry
//     budget without ever calling the platform, dead-lettering deliveries that were
//     never attempted. So attempts is incremented only in markFailed, on a
//     real failure.
func claimDue(ctx context.Context, limit int) ([]dueDelivery, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		WITH due AS (
			SELECT de.id
			  FROM ad_event_deliveries de
			  JOIN ad_destinations d ON d.id = de.destination_id
			 WHERE de.status IN ('pending','failed')
			   AND de.next_retry_at <= NOW()
			   AND d.enabled = TRUE AND d.deleted_at IS NULL
			 ORDER BY de.next_retry_at
			 LIMIT $1
			 FOR UPDATE OF de SKIP LOCKED
		)
		UPDATE ad_event_deliveries de
		   -- make_interval(secs => $2) rather than ($2 || ' seconds')::interval.
		   -- The concatenation form makes Postgres infer $2 as TEXT, and pgx cannot
		   -- encode a Go int into text (OID 25) -- which made every claim fail with
		   -- "cannot find encode plan", so the worker never claimed a single delivery.
		   -- make_interval takes a real integer, so the type is unambiguous.
		   SET next_retry_at = NOW() + make_interval(secs => $2), updated_at = NOW()
		  FROM due
		 WHERE de.id = due.id
		RETURNING de.id::text, de.workspace_id::text, de.event_id, de.event_type,
		          de.source_table, de.source_id::text, de.attempts,
		          de.destination_id::text
	`, limit, int(claimLease.Seconds()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var claimed []dueDelivery
	destIDs := map[string]bool{}
	for rows.Next() {
		var d dueDelivery
		if err := rows.Scan(&d.id, &d.workspaceID, &d.eventID, &d.eventType,
			&d.sourceTable, &d.sourceID, &d.attempts, &d.dest.ID); err != nil {
			return nil, err
		}
		claimed = append(claimed, d)
		destIDs[d.dest.ID] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(claimed) == 0 {
		return nil, nil
	}

	// Resolve destinations once each, decrypting the credentials here.
	destCache := map[string]Destination{}
	for id := range destIDs {
		dest, err := loadDestination(ctx, id)
		if err != nil {
			continue
		}
		destCache[id] = dest
	}
	for i := range claimed {
		claimed[i].dest = destCache[claimed[i].dest.ID]
	}
	return claimed, nil
}

// loadDestination reads one destination with its credentials decrypted.
//
// Single place that decrypts, so there is exactly one code path where a token exists
// in plaintext and it is easy to audit. Nullable columns are read into pointers
// because most are unset for any given platform: a Meta destination has no refresh
// token, a Google one has no test code.
func loadDestination(ctx context.Context, id string) (Destination, error) {
	var dest Destination
	var token, refresh, testCode, adAccount, loginCustomer, scopes *string
	err := db.Pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, platform, COALESCE(name,''), account_id,
		       access_token, refresh_token, token_expires_at, oauth_scopes,
		       test_code, ad_account_id, login_customer_id, enabled
		  FROM ad_destinations WHERE id = $1::uuid
	`, id).Scan(&dest.ID, &dest.WorkspaceID, &dest.Platform, &dest.Name, &dest.AccountID,
		&token, &refresh, &dest.TokenExpiresAt, &scopes,
		&testCode, &adAccount, &loginCustomer, &dest.Enabled)
	if err != nil {
		return dest, err
	}
	if token != nil {
		dest.AccessToken = cryptobox.MaybeDecrypt(*token)
	}
	if refresh != nil {
		dest.RefreshToken = cryptobox.MaybeDecrypt(*refresh)
	}
	if testCode != nil {
		dest.TestCode = *testCode
	}
	if adAccount != nil {
		dest.AdAccountID = *adAccount
	}
	if loginCustomer != nil {
		dest.LoginCustomerID = *loginCustomer
	}
	if scopes != nil {
		dest.OAuthScopes = *scopes
	}
	return dest, nil
}

// buildEvent assembles the platform-neutral ConversionEvent for a claimed
// delivery, reading the live conversion row so a payload is never sent from a
// stale serialised copy.
//
// Joins the customer for the email and the originating click for IP / user-agent
// (the visitor's, captured at click time: the strongest CAPI match signals after
// email).
func buildEvent(ctx context.Context, d dueDelivery) (ConversionEvent, error) {
	ev := ConversionEvent{EventID: d.eventID, EventType: d.eventType}

	// EventName is mapped per platform: Meta wants "Purchase", TikTok wants
	// "CompletePayment" for the same thing. The registry owns that mapping so a new
	// platform's vocabulary lives in one place.
	ev.EventName = EventNameFor(d.dest.Platform, d.eventType)

	if d.sourceTable == "sale_events" {
		var amount int64
		var currency, email, clickID, ip, ua *string
		var adIDs []byte
		var occurred *time.Time
		err := db.Pool.QueryRow(ctx, `
			SELECT se.amount, se.currency, se.occurred_at,
			       c.email, se.click_id,
			       ae.ip, ae.user_agent, ae.ad_click_ids
			  FROM sale_events se
			  LEFT JOIN customers c ON c.id = se.customer_id
			  LEFT JOIN analytics_events ae ON ae.id = se.click_id::uuid
			 WHERE se.id = $1::uuid
		`, d.sourceID).Scan(&amount, &currency, &occurred, &email, &clickID, &ip, &ua, &adIDs)
		if err != nil {
			return ev, err
		}
		ev.AmountMinor = amount
		ev.Currency = deref(currency)
		if occurred != nil {
			ev.OccurredAt = *occurred
		}
		ev.Email = deref(email)
		ev.ClickID = deref(clickID)
		ev.ClientIP = deref(ip)
		ev.UserAgent = deref(ua)
		applyAdClickIDs(&ev, adIDs)
		return ev, nil
	}

	// lead_events
	var email, clickID, ip, ua *string
	var adIDs []byte
	var occurred *time.Time
	err := db.Pool.QueryRow(ctx, `
		SELECT le.occurred_at, c.email, le.click_id, ae.ip, ae.user_agent, ae.ad_click_ids
		  FROM lead_events le
		  LEFT JOIN customers c ON c.id = le.customer_id
		  LEFT JOIN analytics_events ae ON ae.id = le.click_id::uuid
		 WHERE le.id = $1::uuid
	`, d.sourceID).Scan(&occurred, &email, &clickID, &ip, &ua, &adIDs)
	if err != nil {
		return ev, err
	}
	if occurred != nil {
		ev.OccurredAt = *occurred
	}
	ev.Email = deref(email)
	ev.ClickID = deref(clickID)
	ev.ClientIP = deref(ip)
	ev.UserAgent = deref(ua)
	applyAdClickIDs(&ev, adIDs)
	return ev, nil
}

// applyAdClickIDs copies the ad platform's own click identifiers, captured at click
// time, onto the outgoing event.
//
// Each id only ever reaches the platform that issued it (the Meta sender reads FBC,
// the Google sender reads GCLID) so this fills them all in and the senders select.
// Meta's `fbc` is not stored directly: it is derived here from the captured fbclid in
// the exact format Meta requires (fb.1.<ms timestamp>.<fbclid>), because that format
// is what Meta matches on and reconstructing it wrongly lowers match rates.
func applyAdClickIDs(ev *ConversionEvent, raw []byte) {
	ids := analytics.ParseStoredAdClickIDs(raw)
	if ids.Empty() {
		return
	}
	ev.GCLID, ev.GCLIDKind = ids.GoogleClickID()
	ev.TTCLID = ids.TTCLID
	ev.LiFatID = ids.LiFatID
	if ids.FBCLID != "" && ev.FBC == "" {
		when := ev.OccurredAt
		if when.IsZero() {
			when = time.Now()
		}
		ev.FBC = fmt.Sprintf("fb.1.%d.%s", when.UnixMilli(), ids.FBCLID)
	}
}

// markDelivered / markFailed / markDead update a delivery's outcome and mirror the
// summary onto the destination so the dashboard can show last status without
// aggregating the deliveries table.
func markDelivered(ctx context.Context, d dueDelivery) {
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_event_deliveries SET status='delivered', last_response='ok', updated_at=NOW() WHERE id=$1::uuid`, d.id)
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_destinations SET last_status='delivered', last_delivered_at=NOW(), last_error=NULL, updated_at=NOW() WHERE id=$1::uuid`, d.dest.ID)
}

func markFailed(ctx context.Context, d dueDelivery, reason string, dead bool) {
	status := StatusFailed
	var next any
	if dead {
		status = StatusDead
	} else {
		// attempts is incremented here, on a real send failure, not at claim time.
		// d.attempts is the count before this failure, so the next attempt number is
		// d.attempts+1, which is what the backoff schedule keys on.
		delay := backoff(d.attempts + 1)
		next = time.Now().Add(delay + jitter(delay))
	}
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_event_deliveries SET status=$2, attempts=attempts+1, last_response=$3, next_retry_at=$4, updated_at=NOW() WHERE id=$1::uuid`,
		d.id, status, trim(reason), next)
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_destinations SET last_status=$2, last_error=$3, updated_at=NOW() WHERE id=$1::uuid`,
		d.dest.ID, status, trim(reason))
}

func markSkipped(ctx context.Context, d dueDelivery, reason string) {
	_, _ = db.Pool.Exec(ctx,
		`UPDATE ad_event_deliveries SET status='skipped', last_response=$2, updated_at=NOW() WHERE id=$1::uuid`,
		d.id, trim(reason))
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// trim bounds stored error text. Cutting at a byte offset can split a UTF-8
// character; Postgres then rejects the parameter, markFailed's writes fail
// , and the delivery is re-sent every lease (2 minutes) forever. So the
// cut is made valid UTF-8.
func trim(s string) string {
	if len(s) > 500 {
		return strings.ToValidUTF8(s[:500], "")
	}
	return s
}

// EncryptToken is the write-side helper the API layer uses before storing a token.
func EncryptToken(plaintext string) string {
	return cryptobox.EncryptOrSelf(plaintext)
}
