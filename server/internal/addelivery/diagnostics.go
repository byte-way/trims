package addelivery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/db"
)

// Test events and delivery diagnostics.
//
// Two things a marketer needs and had no way to get before:
//
//	1. "Did I set this up right?" Answered by SendTestEvent, which performs a real
//	   API call with a synthetic conversion and returns the platform's own verdict
//	   synchronously. Not queued: the entire value is an immediate yes/no while the
//	   person is still looking at the form.
//	2. "Why is nothing arriving?" Answered by ListDeliveries, which surfaces the
//	   per-event log with the platform's own error text, and by the counters and
//	   last-error fields on the destination view.
//
// Why a test must not touch live reporting. Sending a fake purchase into a live pixel
// corrupts the customer's own ad optimisation, which is worse than not testing at all.
// So the test path uses each platform's test facility where one exists (Meta and
// TikTok's test_event_code, Google's validateOnly flag) and refuses to run where none
// does (LinkedIn), rather than quietly sending a real fake conversion.

// TestResult is the outcome of a verification attempt, written for a human.
type TestResult struct {
	OK bool `json:"ok"`
	// Message is a plain-language result shown directly in the UI.
	Message string `json:"message"`
	// Detail carries the platform's own response when it rejected the event, for
	// support. Empty on success.
	Detail string `json:"detail,omitempty"`
}

// SendTestEvent verifies a destination end to end without affecting live reporting.
//
// The synthetic event carries an obvious marker email and a unique event
// id, so if it ever did reach live reporting it is identifiable. Amount is a token
// value rather than zero because some platforms reject a purchase with no value, and a
// test that fails for the wrong reason is worse than no test.
func SendTestEvent(ctx context.Context, workspaceID, destID string) (TestResult, error) {
	if db.Pool == nil {
		return TestResult{}, errors.New("database unavailable")
	}

	// Ownership check before anything else: a destination id alone must never be
	// enough to make this server talk to another tenant's ad account.
	var owned bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM ad_destinations
		   WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL)`,
		destID, workspaceID).Scan(&owned); err != nil || !owned {
		return TestResult{}, errors.New("destination not found")
	}

	dest, err := loadDestination(ctx, destID)
	if err != nil {
		return TestResult{}, errors.New("destination not found")
	}

	cap, known := CapabilityFor(dest.Platform)
	if !known {
		return TestResult{OK: false, Message: "This platform is not supported."}, nil
	}
	if !cap.TestEvents {
		// Refuse. Offering a test that sends a real conversion would
		// be worse than saying the platform has no test mode.
		return TestResult{
			OK: false,
			Message: cap.Label + " has no test mode for conversions, so a test event would count as real data. " +
				"Enable the destination and confirm with your first live conversion instead.",
		}, nil
	}

	// Renew an expired OAuth token first, so a test does not fail purely because the
	// cached access token aged out.
	if dest.NeedsRefresh() {
		if err := RefreshAccessToken(ctx, &dest); err != nil {
			res := TestResult{OK: false,
				Message: "Couldn't refresh the connection to " + cap.Label + ". Try reconnecting.",
				Detail:  err.Error()}
			recordTestResult(ctx, destID, res)
			return res, nil
		}
	}

	sender, ok := senders[dest.Platform]
	if !ok {
		return TestResult{OK: false, Message: "No delivery is implemented for " + cap.Label + " yet."}, nil
	}

	ev := ConversionEvent{
		EventID:     fmt.Sprintf("trims_test_%d", time.Now().UnixNano()),
		EventType:   EventTypeSale,
		EventName:   EventNameFor(dest.Platform, EventTypeSale),
		OccurredAt:  time.Now(),
		AmountMinor: 100,
		Currency:    "usd",
		// Obvious marker, and a domain reserved by RFC 2606 so it can never belong to
		// a real person.
		Email: "trims-integration-test@example.com",
		// Meta and TikTok both require at least one non-email signal in practice;
		// documented placeholders keep the test from failing on match data rather than
		// on the thing being tested.
		ClientIP:  "203.0.113.1",
		UserAgent: "TRIMS-Integration-Test/1.0",
	}

	// Platform-specific test routing.
	switch dest.Platform {
	case PlatformMeta, PlatformTikTok:
		// Both need a test code to stay out of live reporting. Refuse rather than send
		// live: polluting a customer's pixel is not an acceptable default.
		if strings.TrimSpace(dest.TestCode) == "" {
			return TestResult{
				OK: false,
				Message: "Add a test event code first, so the test doesn't count as real data. " +
					"You'll find it in " + cap.Label + "'s Events Manager under Test Events.",
			}, nil
		}
	case PlatformGoogle:
		// Google has no test code; it has validateOnly, which checks the whole request
		// including credentials and the conversion action without recording anything.
		// A missing gclid is expected for a synthetic event, so that specific
		// complaint is translated below rather than reported as a failure.
		err := googleUpload(ctx, dest, ev, true)
		res := interpretGoogleTest(err, cap.Label)
		recordTestResult(ctx, destID, res)
		return res, nil
	}

	sendErr := sender.Send(ctx, dest, ev)
	res := TestResult{OK: sendErr == nil}
	if sendErr == nil {
		res.Message = "Success. " + cap.Label + " accepted the test conversion: check the Test Events view in " +
			cap.Label + " to see it, then switch this destination on."
	} else {
		res.Message = cap.Label + " rejected the test conversion."
		res.Detail = sendErr.Error()
	}
	recordTestResult(ctx, destID, res)
	return res, nil
}

// interpretGoogleTest translates a validateOnly outcome into a human answer.
//
// The synthetic test event has no gclid, and Google's own model makes that a hard
// rejection. But reaching that specific rejection proves the credentials, developer
// token, customer id and conversion action are all valid: it is the last check
// Google performs. So it is reported as a pass with an explanation, because telling a
// user their correct configuration failed would send them to fix something that
// is not broken.
func interpretGoogleTest(err error, label string) TestResult {
	if err == nil {
		return TestResult{OK: true,
			Message: "Success. " + label + " validated the connection and the conversion action."}
	}
	msg := err.Error()
	if strings.Contains(msg, "carried no Google click ID") || strings.Contains(msg, "gclid") {
		return TestResult{OK: true,
			Message: "Connection verified. " + label + " accepted your credentials and conversion action. " +
				"Real conversions will upload whenever the original click came from a Google ad: Google requires " +
				"its own click ID (gclid), which test events don't have."}
	}
	return TestResult{OK: false,
		Message: label + " rejected the connection test.",
		Detail:  msg}
}

// recordTestResult stores the outcome so the dashboard can show whether a destination
// has ever been proven to work.
func recordTestResult(ctx context.Context, destID string, res TestResult) {
	status := "failed"
	if res.OK {
		status = "passed"
	}
	detail := res.Detail
	if detail == "" && !res.OK {
		detail = res.Message
	}
	_, _ = db.Pool.Exec(ctx, `
		UPDATE ad_destinations
		   SET last_test_at = NOW(), last_test_status = $2, last_test_error = NULLIF($3,''), updated_at = NOW()
		 WHERE id = $1::uuid`, destID, status, trim(detail))
}

// Delivery log

// DeliveryView is one delivery attempt, for the diagnostics table.
type DeliveryView struct {
	ID        string `json:"id"`
	EventID   string `json:"eventId"`
	EventType string `json:"eventType"`
	Status    string `json:"status"`
	Attempts  int    `json:"attempts"`
	// Reason is the platform's own message, translated where it has a known
	// plain-language equivalent.
	Reason      string     `json:"reason,omitempty"`
	NextRetryAt *time.Time `json:"nextRetryAt,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

// ListDeliveries returns the most recent delivery attempts for a destination,
// newest first. Workspace-scoped so one tenant cannot read another's delivery log.
func ListDeliveries(ctx context.Context, workspaceID, destID string, limit int) ([]DeliveryView, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT de.id::text, de.event_id, de.event_type, de.status, de.attempts,
		       COALESCE(de.last_response,''), de.next_retry_at, de.created_at, de.updated_at
		  FROM ad_event_deliveries de
		  JOIN ad_destinations d ON d.id = de.destination_id
		 WHERE de.destination_id = $1::uuid AND d.workspace_id = $2::uuid
		 ORDER BY de.updated_at DESC
		 LIMIT $3
	`, destID, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []DeliveryView{}
	for rows.Next() {
		var v DeliveryView
		if err := rows.Scan(&v.ID, &v.EventID, &v.EventType, &v.Status, &v.Attempts,
			&v.Reason, &v.NextRetryAt, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		v.Reason = humanizeFailure(v.Reason)
		out = append(out, v)
	}
	return out, rows.Err()
}

// humanizeFailure rewrites the most common platform errors into something a marketer
// can act on, while keeping anything unrecognised verbatim.
//
// Verbatim-by-default is deliberate: inventing a friendly message for an error we do
// not recognise would hide the only diagnostic information available. This only
// translates failures whose cause and fix are unambiguous.
func humanizeFailure(raw string) string {
	if raw == "" || raw == "ok" {
		return raw
	}
	l := strings.ToLower(raw)
	switch {
	case strings.Contains(l, "no user-matching data"), strings.Contains(l, "no user identifier"):
		return "Couldn't be matched: this conversion had no email address or ad click ID, so the platform can't tie it to a person."
	case strings.Contains(l, "carried no google click id"):
		return "Not uploaded: the original click didn't come from a Google ad, and Google requires its own click ID (gclid) for offline conversions."
	case strings.Contains(l, "auth rejected"), strings.Contains(l, "token rejected"),
		strings.Contains(l, "invalid_grant"), strings.Contains(l, "reconnect this destination"):
		return "Authentication failed. The access token was revoked or expired: reconnect this destination."
	case strings.Contains(l, "permission denied"), strings.Contains(l, "w_conversions"),
		strings.Contains(l, "ads_read"):
		return "Permission denied. The connected account is missing a required permission."
	case strings.Contains(l, "has no access token"), strings.Contains(l, "not connected"):
		return "Not connected yet. Add the access token for this destination."
	case strings.Contains(l, "no pixel id"), strings.Contains(l, "no pixel code"),
		strings.Contains(l, "no conversion action"), strings.Contains(l, "no conversion rule"):
		return "Missing configuration: this destination has no target ID set."
	case strings.Contains(l, "developer token"):
		return "Waiting on Google: the server needs an approved Google Ads developer token before conversions can upload."
	case strings.Contains(l, "retryable"), strings.Contains(l, "rate limit"),
		strings.Contains(l, "code 41"), strings.Contains(l, "timeout"),
		strings.Contains(l, "context deadline exceeded"):
		return "Temporary problem at the ad platform. TRIMS will retry automatically."
	case strings.Contains(l, "destination disabled"):
		return "Skipped because the destination was switched off before this conversion was sent."
	}
	return raw
}
