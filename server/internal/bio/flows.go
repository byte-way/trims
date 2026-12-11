package bio

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Email flows.
//
// A flow is a trigger plus an ordered list of steps. Somebody subscribes, and over the
// following days they receive the sequence the creator wrote.
//
// The hard part is not sending, it is sending once.
// Everything below is arranged around one property: a given step reaches a given person
// exactly once, or fewer. Not "usually once".
//
// The mechanism is a claim. Before a message is handed to the provider, a row goes into
// bio_email_sends, and a unique index on (enrollment_id, step_index) makes that insert
// exclusive. Two workers racing on the same step: one inserts, the other gets a unique
// violation and skips. The database arbitrates, not the application.
//
// The deliberate consequence is that a crash between "the provider accepted this" and "we
// recorded it" leaves a row marked 'claimed', and that step is never retried. So a crash
// can lose one email. That is the correct direction: double-sending marketing mail is how a
// sending domain gets blocked, and the damage lands on every customer on the platform.
//
// Consent is checked at send time, not at enrolment.
// Somebody can unsubscribe on day two of a five-day sequence, and an
// unsubscribe must take effect. So subscribed is re-read on every step and an
// unsubscribed enrolment is cancelled rather than skipped: skipping would leave it due
// again tomorrow, re-checking forever.
//
// Sending is injected.
// EmailSender is nil until a provider is configured, and with it nil the engine enrols
// people and advances nothing. That is a working state, not a broken one: the subscriber
// list is being built correctly and the sequence starts flowing the day a key is added.

// Trigger types, mirroring the CHECK constraint on bio_email_flows.
const (
	TriggerNewSubscriber     = "new_subscriber"
	TriggerPostPurchase      = "post_purchase"
	TriggerLeadMagnet        = "lead_magnet_download"
	TriggerBookingConfirmed  = "booking_confirmed"
	TriggerAbandonedCheckout = "abandoned_checkout"
	TriggerSpecificDate      = "specific_date"
)

// FlowStep is one message in a sequence.
//
// Stored inside bio_email_flows.steps as JSON, so adding a field does not need a migration.
type FlowStep struct {
	// DelayHours is measured from the previous step, not from enrolment.
	//
	// Relative, because that is how a creator thinks about a sequence ("then two days
	// later") and because it makes inserting a step in the middle not reschedule
	// everything after it.
	DelayHours float64 `json:"delayHours"`
	Subject    string  `json:"subject"`
	BodyHTML   string  `json:"bodyHtml"`
	BodyText   string  `json:"bodyText"`
}

// Flow is a stored sequence.
type Flow struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspaceId"`
	PageID      string     `json:"pageId,omitempty"`
	Name        string     `json:"name"`
	TriggerType string     `json:"triggerType"`
	Status      string     `json:"status"`
	Steps       []FlowStep `json:"steps"`
	SentCount   int        `json:"sentCount"`
	CreatedAt   time.Time  `json:"createdAt"`
}

// The sender seam

// EmailMessage is one message to transmit.
type EmailMessage struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// UnsubscribeURL is a one-click unsubscribe for the List-Unsubscribe header.
	//
	// Not optional in practice. Gmail and Yahoo require a one-click header on bulk mail, and
	// without it deliverability degrades regardless of content. The provider implementation
	// is responsible for setting the header; this carries the URL.
	UnsubscribeURL string
}

// EmailSender transmits one message. Implemented in internal/app against Resend.
//
// Returns a provider message id for the ledger. An error is recorded and the step is not
// retried: see the note at the top of this file about which direction to fail in.
type EmailSender func(ctx context.Context, msg EmailMessage) (messageID string, err error)

var (
	senderMu sync.RWMutex
	sender   EmailSender
)

// SetEmailSender installs the transport. Called at startup when a provider is configured.
func SetEmailSender(fn EmailSender) {
	senderMu.Lock()
	sender = fn
	senderMu.Unlock()
}

func currentSender() EmailSender {
	senderMu.RLock()
	defer senderMu.RUnlock()
	return sender
}

// SendingEnabled reports whether email can be transmitted.
func SendingEnabled() bool { return currentSender() != nil }

// Enrolment

// EnrollCustomer puts a customer into every active flow for a trigger.
//
// Called from the capture path, and safe to call repeatedly: the unique constraint on
// (flow_id, customer_id) makes a second enrolment a no-op rather than a duplicate sequence.
// That matters because a page can carry two capture blocks and a person may fill in both.
//
// Never returns an error to the caller's critical path. A signup that succeeded must not be
// reported as failed because a flow enrolment did not take: the address is captured, which
// is the thing the visitor asked for.
func EnrollCustomer(ctx context.Context, workspaceID, customerID, trigger string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	if !validTrigger(trigger) {
		return errors.New("unknown flow trigger " + trigger)
	}

	// One statement. The first step's delay is read out of the JSON so an enrolment is due
	// at the right moment immediately, rather than being due now and then rescheduled by the
	// worker, which would send step one instantly on a flow whose first step waits a day.
	//
	// ON CONFLICT DO NOTHING is the idempotency: the constraint decides, not a prior SELECT.
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO bio_flow_enrollments (workspace_id, flow_id, customer_id, step_index, next_run_at)
		SELECT f.workspace_id, f.id, $2::uuid, 0,
		       NOW() + make_interval(mins => GREATEST(0,
		           COALESCE((f.steps -> 0 ->> 'delayHours')::float, 0) * 60)::int)
		  FROM bio_email_flows f
		 WHERE f.workspace_id = $1::uuid
		   AND f.trigger_type = $3
		   AND f.status = 'active'
		   AND jsonb_array_length(f.steps) > 0
		ON CONFLICT (flow_id, customer_id) DO NOTHING
	`, workspaceID, customerID, trigger)
	return err
}

func validTrigger(t string) bool {
	switch t {
	case TriggerNewSubscriber, TriggerPostPurchase, TriggerLeadMagnet,
		TriggerBookingConfirmed, TriggerAbandonedCheckout, TriggerSpecificDate:
		return true
	}
	return false
}

// The worker

// flowBatchSize bounds one worker run.
//
// Small on purpose. A run holds no lock across messages, so a large batch does not improve
// throughput: it only lengthens the window in which a crash abandons work, and makes the
// per-workspace rate limiting below coarser.
const flowBatchSize = 100

// FlowRunResult reports what one pass did.
type FlowRunResult struct {
	Considered int
	Sent       int
	Skipped    int
	Failed     int
	Completed  int
}

// RunFlowsOnce sends every step that is due.
//
// Returns without touching the database when no sender is configured. Enrolments keep
// accumulating and start flowing when one appears, which is the right behaviour for a
// deployment that has a subscriber list and no provider yet.
func RunFlowsOnce(ctx context.Context) (*FlowRunResult, error) {
	out := &FlowRunResult{}
	if db.Pool == nil {
		return out, errors.New("database unavailable")
	}
	send := currentSender()
	if send == nil {
		return out, nil
	}

	// Due enrolments, joined to everything needed to send. One query rather than a query per
	// enrolment: this runs on a timer and N+1 here is N+1 per minute forever.
	//
	// FOR UPDATE SKIP LOCKED on the enrolment so two instances running this concurrently
	// take disjoint work instead of contending. The send ledger would catch a double anyway;
	// this stops the wasted effort before it happens.
	rows, err := db.Pool.Query(ctx, `
		SELECT e.id::text, e.workspace_id::text, e.flow_id::text, e.customer_id::text,
		       e.step_index, f.steps, f.name,
		       c.email, c.subscribed, COALESCE(c.unsubscribe_token,'')
		  FROM bio_flow_enrollments e
		  JOIN bio_email_flows f ON f.id = e.flow_id
		  JOIN bio_customers c ON c.id = e.customer_id
		 WHERE e.status = 'active'
		   AND e.next_run_at <= NOW()
		   AND f.status = 'active'
		 ORDER BY e.next_run_at
		 LIMIT $1
		 FOR UPDATE OF e SKIP LOCKED
	`, flowBatchSize)
	if err != nil {
		return out, err
	}

	type due struct {
		enrollID, workspaceID, flowID, customerID string
		stepIndex                                 int
		steps                                     []FlowStep
		flowName, email, unsubToken               string
		subscribed                                bool
	}
	batch := []due{}
	for rows.Next() {
		var d due
		var raw []byte
		if err := rows.Scan(&d.enrollID, &d.workspaceID, &d.flowID, &d.customerID,
			&d.stepIndex, &raw, &d.flowName, &d.email, &d.subscribed, &d.unsubToken); err != nil {
			rows.Close()
			return out, err
		}
		if err := json.Unmarshal(raw, &d.steps); err != nil {
			// A flow whose steps are unreadable cannot be executed, and retrying will not
			// make it readable. Stopped with a reason rather than left cycling.
			d.steps = nil
		}
		batch = append(batch, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	out.Considered = len(batch)

	for _, d := range batch {
		// Reasons to stop rather than send
		switch {
		case len(d.steps) == 0:
			stopEnrollment(ctx, d.enrollID, "failed", "the flow has no readable steps")
			out.Failed++
			continue
		case d.stepIndex >= len(d.steps):
			// The sequence finished, or steps were removed from under it. Either way there
			// is nothing left to send.
			stopEnrollment(ctx, d.enrollID, "completed", "")
			out.Completed++
			continue
		case !d.subscribed:
			// Cancelled, not skipped. Skipping leaves it due again in a minute and this
			// check runs forever; an unsubscribe is meant to end the relationship.
			stopEnrollment(ctx, d.enrollID, "cancelled", "the subscriber opted out")
			out.Skipped++
			continue
		case strings.TrimSpace(d.email) == "":
			// Erased under a GDPR request, most likely.
			stopEnrollment(ctx, d.enrollID, "cancelled", "no address on file")
			out.Skipped++
			continue
		}

		step := d.steps[d.stepIndex]
		if strings.TrimSpace(step.Subject) == "" || strings.TrimSpace(step.BodyHTML) == "" {
			stopEnrollment(ctx, d.enrollID, "failed", "step is missing a subject or a body")
			out.Failed++
			continue
		}

		// Claim, then send
		sendID, claimed := claimFlowSend(ctx, d.workspaceID, d.enrollID, d.stepIndex,
			d.customerID, d.email, step.Subject)
		if !claimed {
			// Somebody else has this step. Advance our own pointer so we do not spin on it.
			advanceEnrollment(ctx, d.enrollID, d.stepIndex+1, d.steps)
			out.Skipped++
			continue
		}

		msgID, sendErr := send(ctx, EmailMessage{
			To:             d.email,
			Subject:        step.Subject,
			HTML:           step.BodyHTML,
			Text:           step.BodyText,
			UnsubscribeURL: UnsubscribeURL(d.unsubToken),
		})
		if sendErr != nil {
			markSend(ctx, sendID, "failed", "", sendErr.Error())
			// The step is not rewound: its ledger row stands, so it will not be attempted
			// again. A provider rejecting one address is not a reason to keep hammering it,
			// and the failure is visible in the ledger.
			advanceEnrollment(ctx, d.enrollID, d.stepIndex+1, d.steps)
			out.Failed++
			continue
		}

		markSend(ctx, sendID, "sent", msgID, "")
		advanceEnrollment(ctx, d.enrollID, d.stepIndex+1, d.steps)
		bumpFlowSentCount(ctx, d.flowID)
		out.Sent++
	}

	return out, nil
}

// claimFlowSend inserts the ledger row that makes this step ours.
//
// Reports false when the row already exists, which is the entire exactly-once mechanism: the
// unique index arbitrates between concurrent workers, so no application-level lock is needed
// and none would be sufficient.
func claimFlowSend(ctx context.Context, workspaceID, enrollID string, stepIndex int,
	customerID, email, subject string) (string, bool) {
	var id string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO bio_email_sends
			(workspace_id, enrollment_id, step_index, customer_id, to_email, subject, status)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, 'claimed')
		ON CONFLICT (enrollment_id, step_index) WHERE enrollment_id IS NOT NULL
		DO NOTHING
		RETURNING id::text
	`, workspaceID, enrollID, stepIndex, customerID, email, truncate(subject, 500)).Scan(&id)
	if err != nil {
		// ErrNoRows means the conflict fired: already claimed.
		return "", false
	}
	return id, true
}

func markSend(ctx context.Context, sendID, status, messageID, errMsg string) {
	_, _ = db.Pool.Exec(ctx, `
		UPDATE bio_email_sends
		   SET status = $2,
		       provider_message_id = NULLIF($3,''),
		       error = NULLIF($4,''),
		       sent_at = CASE WHEN $2 = 'sent' THEN NOW() ELSE sent_at END
		 WHERE id = $1::uuid
	`, sendID, status, messageID, truncate(errMsg, 1000))
}

// advanceEnrollment moves to the next step, or completes the enrolment.
//
// The next step's delay is measured from NOW rather than from the previous scheduled time, so
// a backlog cleared after an outage does not fire a whole sequence at once. A subscriber who
// was owed three steps gets them spaced as the creator intended, starting from when sending
// resumed.
func advanceEnrollment(ctx context.Context, enrollID string, nextIndex int, steps []FlowStep) {
	if nextIndex >= len(steps) {
		stopEnrollment(ctx, enrollID, "completed", "")
		return
	}
	delay := steps[nextIndex].DelayHours
	if delay < 0 {
		delay = 0
	}
	_, _ = db.Pool.Exec(ctx, `
		UPDATE bio_flow_enrollments
		   SET step_index = $2,
		       next_run_at = NOW() + make_interval(mins => $3),
		       updated_at = NOW()
		 WHERE id = $1::uuid
	`, enrollID, nextIndex, int(delay*60))
}

func stopEnrollment(ctx context.Context, enrollID, status, reason string) {
	_, _ = db.Pool.Exec(ctx, `
		UPDATE bio_flow_enrollments
		   SET status = $2, stopped_reason = NULLIF($3,''), updated_at = NOW()
		 WHERE id = $1::uuid
	`, enrollID, status, truncate(reason, 200))
}

func bumpFlowSentCount(ctx context.Context, flowID string) {
	_, _ = db.Pool.Exec(ctx,
		`UPDATE bio_email_flows SET sent_count = sent_count + 1, updated_at = NOW()
		  WHERE id = $1::uuid`, flowID)
}

// UnsubscribeURL builds the one-click unsubscribe address for a token.
//
// Built from the configured public origin, never a hardcoded host, for the same reason every
// other absolute bio URL is: the domain is expected to move and that must be configuration.
// Returns "" for an empty token rather than a URL that unsubscribes nobody, so the provider
// implementation can decide to omit the header instead of sending a broken one.
func UnsubscribeURL(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return ""
	}
	origin := PublicOrigin()
	if origin == "" {
		return ""
	}
	return origin + "/api/v1/public/bio/unsubscribe?token=" + t
}

// Flow CRUD

// MaxFlowSteps caps a sequence.
//
// Editorial, not technical. A twelve-message onboarding sequence is already more than almost
// anybody finishes writing, and a flow long enough to need scrolling is one nobody audits
// before switching it on.
const MaxFlowSteps = 12

// ValidateFlowSteps checks a sequence before it is stored.
func ValidateFlowSteps(steps []FlowStep) error {
	if len(steps) == 0 {
		return errors.New("a flow needs at least one message")
	}
	if len(steps) > MaxFlowSteps {
		return errors.New("a flow can have at most " + strconv.Itoa(MaxFlowSteps) + " messages")
	}
	for i, s := range steps {
		at := "step " + strconv.Itoa(i+1)
		if strings.TrimSpace(s.Subject) == "" {
			return errors.New(at + " needs a subject")
		}
		if len(s.Subject) > 200 {
			return errors.New(at + "'s subject is too long")
		}
		if strings.TrimSpace(s.BodyHTML) == "" {
			return errors.New(at + " needs a body")
		}
		if len(s.BodyHTML) > 200_000 {
			return errors.New(at + "'s body is too large")
		}
		// A negative delay would schedule a step in the past and fire the whole sequence at
		// once. An absurd one never sends.
		if s.DelayHours < 0 {
			return errors.New(at + " cannot have a negative delay")
		}
		if s.DelayHours > 24*365 {
			return errors.New(at + "'s delay is more than a year")
		}
	}
	return nil
}

// ListFlows returns a workspace's flows.
func ListFlows(ctx context.Context, workspaceID string) ([]Flow, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, workspace_id::text, COALESCE(page_id::text,''), name,
		       trigger_type, status, steps, sent_count, created_at
		  FROM bio_email_flows
		 WHERE workspace_id = $1::uuid
		 ORDER BY created_at DESC
		 LIMIT 100
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Flow{}
	for rows.Next() {
		var f Flow
		var raw []byte
		if err := rows.Scan(&f.ID, &f.WorkspaceID, &f.PageID, &f.Name,
			&f.TriggerType, &f.Status, &raw, &f.SentCount, &f.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &f.Steps); err != nil {
			f.Steps = []FlowStep{}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SaveFlowInput is a create or update.
type SaveFlowInput struct {
	WorkspaceID string
	// FlowID empty creates.
	FlowID      string
	PageID      string
	Name        string
	TriggerType string
	Status      string
	Steps       []FlowStep
}

// SaveFlow creates or updates a flow.
//
// A flow starts paused unless said otherwise.
// Status defaults to 'draft', not 'active'. A sequence that begins mailing the moment it is
// saved leaves no room to read it back, and the first draft of a welcome email is not what
// anybody wants delivered to their whole list.
func SaveFlow(ctx context.Context, in SaveFlowInput) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	if strings.TrimSpace(in.Name) == "" {
		return "", errors.New("a flow needs a name")
	}
	if !validTrigger(in.TriggerType) {
		return "", errors.New("choose what starts this flow")
	}
	if err := ValidateFlowSteps(in.Steps); err != nil {
		return "", err
	}
	status := in.Status
	switch status {
	case "active", "paused", "draft":
	default:
		status = "draft"
	}

	raw, err := json.Marshal(in.Steps)
	if err != nil {
		return "", err
	}

	if in.FlowID == "" {
		var id string
		err := db.Pool.QueryRow(ctx, `
			INSERT INTO bio_email_flows
				(workspace_id, page_id, name, trigger_type, status, steps)
			VALUES ($1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6)
			RETURNING id::text
		`, in.WorkspaceID, in.PageID, truncate(in.Name, 200), in.TriggerType, status, raw).Scan(&id)
		return id, err
	}

	// Workspace-scoped update, so a flow id from another tenant matches nothing rather than
	// relying on the caller to have checked.
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_email_flows
		   SET name = $3, trigger_type = $4, status = $5, steps = $6,
		       page_id = NULLIF($7,'')::uuid, updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid
	`, in.FlowID, in.WorkspaceID, truncate(in.Name, 200), in.TriggerType, status, raw, in.PageID)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		return "", ErrNotFound
	}
	return in.FlowID, nil
}

// SetFlowStatus pauses or resumes a flow.
//
// Pausing leaves enrolments in place and stops the worker selecting them, so resuming
// continues each subscriber from where they were rather than restarting the sequence. That is
// the behaviour a creator expects from a pause, and the alternative, cancelling enrolments,
// would mean pausing a flow for an hour ends it for everybody mid-sequence.
func SetFlowStatus(ctx context.Context, workspaceID, flowID, status string) error {
	switch status {
	case "active", "paused", "draft":
	default:
		return errors.New("status must be active, paused or draft")
	}
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_email_flows SET status = $3, updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid
	`, flowID, workspaceID, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteFlow removes a flow and its enrolments.
//
// The enrolments go with it by cascade, which is correct: they describe a position in a
// sequence that no longer exists. The send ledger also cascades, and that is a real loss:
// the record of what was transmitted disappears with the flow. Deleting is therefore offered
// as the destructive option it is; pausing is what somebody usually means.
func DeleteFlow(ctx context.Context, workspaceID, flowID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx,
		`DELETE FROM bio_email_flows WHERE id = $1::uuid AND workspace_id = $2::uuid`,
		flowID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// FlowStats is the readout for one flow.
type FlowStats struct {
	FlowID    string `json:"flowId"`
	Active    int64  `json:"active"`
	Completed int64  `json:"completed"`
	Cancelled int64  `json:"cancelled"`
	Sent      int64  `json:"sent"`
	Failed    int64  `json:"failed"`
	// Unknown counts sends claimed but never resolved: a worker died mid-send. Surfaced
	// rather than folded into failures, because the outcome is not known and
	// reporting either outcome would be wrong.
	Unknown int64 `json:"unknown"`
}

// FlowStatsFor returns delivery counts for one flow.
func FlowStatsFor(ctx context.Context, workspaceID, flowID string) (*FlowStats, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	out := &FlowStats{FlowID: flowID}
	err := db.Pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE e.status = 'active'),
			COUNT(*) FILTER (WHERE e.status = 'completed'),
			COUNT(*) FILTER (WHERE e.status = 'cancelled')
		  FROM bio_flow_enrollments e
		 WHERE e.flow_id = $1::uuid AND e.workspace_id = $2::uuid
	`, flowID, workspaceID).Scan(&out.Active, &out.Completed, &out.Cancelled)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	err = db.Pool.QueryRow(ctx, `
		SELECT
			COUNT(*) FILTER (WHERE s.status = 'sent'),
			COUNT(*) FILTER (WHERE s.status = 'failed'),
			COUNT(*) FILTER (WHERE s.status = 'claimed')
		  FROM bio_email_sends s
		  JOIN bio_flow_enrollments e ON e.id = s.enrollment_id
		 WHERE e.flow_id = $1::uuid AND s.workspace_id = $2::uuid
	`, flowID, workspaceID).Scan(&out.Sent, &out.Failed, &out.Unknown)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return out, nil
}
