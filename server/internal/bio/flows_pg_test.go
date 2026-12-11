package bio

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The email engine.
//
// One property above all others: a step reaches a person at most once. Double-sending
// marketing mail is how a sending domain gets blocked, and the damage lands on every customer
// on the platform rather than the one whose flow misfired.
//
// So the fake sender below records every recipient, and the tests assert on that record,
// not on whether the code "looks idempotent". A concurrency test runs two workers at once,
// because a single-threaded pass would pass on an implementation with no locking at all.

type fakeSender struct {
	mu   sync.Mutex
	sent []EmailMessage
	// failFor makes the send fail for one address, to exercise the failure path.
	failFor string
	// delay lets a test interleave two workers deterministically.
	delay func()
}

func (f *fakeSender) send(_ context.Context, msg EmailMessage) (string, error) {
	if f.delay != nil {
		f.delay()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failFor != "" && msg.To == f.failFor {
		return "", errors.New("provider rejected the address")
	}
	f.sent = append(f.sent, msg)
	return "msg-" + strconv.Itoa(len(f.sent)), nil
}

func (f *fakeSender) countTo(email string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.sent {
		if m.To == email {
			n++
		}
	}
	return n
}

func (f *fakeSender) subjects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.sent))
	for _, m := range f.sent {
		out = append(out, m.Subject)
	}
	return out
}

func withSender(t *testing.T, s *fakeSender) {
	t.Helper()
	SetEmailSender(s.send)
	t.Cleanup(func() { SetEmailSender(nil) })
}

// Fixtures

func makeFlow(t *testing.T, h *harness, trigger string, steps []FlowStep, status string) string {
	t.Helper()
	id, err := SaveFlow(context.Background(), SaveFlowInput{
		WorkspaceID: h.ws, Name: "Welcome", TriggerType: trigger,
		Status: status, Steps: steps,
	})
	if err != nil {
		t.Fatalf("SaveFlow: %v", err)
	}
	return id
}

// makeSubscriber creates a customer directly, so the test does not depend on a published page.
func makeSubscriber(t *testing.T, h *harness, email string) string {
	t.Helper()
	var id string
	err := h.pool.QueryRow(context.Background(), `
		INSERT INTO bio_customers (workspace_id, email, subscribed, unsubscribe_token)
		VALUES ($1::uuid, $2, TRUE, md5(random()::text))
		RETURNING id::text
	`, h.ws, email).Scan(&id)
	if err != nil {
		t.Fatalf("insert customer: %v", err)
	}
	return id
}

func twoSteps() []FlowStep {
	return []FlowStep{
		{DelayHours: 0, Subject: "Welcome", BodyHTML: "<p>hello</p>"},
		{DelayHours: 48, Subject: "Day three", BodyHTML: "<p>more</p>"},
	}
}

// makeDue forces every active enrolment to be due now, so a test does not have to wait.
func makeDue(t *testing.T, h *harness) {
	t.Helper()
	if _, err := h.pool.Exec(context.Background(),
		`UPDATE bio_flow_enrollments SET next_run_at = NOW() - INTERVAL '1 minute'
		  WHERE status = 'active'`); err != nil {
		t.Fatalf("makeDue: %v", err)
	}
}

// Enrolment

func TestPGEnrollIsIdempotent(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "a@example.com")

	// Three times, as a page with two capture blocks plus a resubscribe would produce.
	for i := 0; i < 3; i++ {
		if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
			t.Fatalf("EnrollCustomer %d: %v", i, err)
		}
	}

	var n int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_flow_enrollments WHERE customer_id = $1::uuid`,
		cust).Scan(&n)
	if n != 1 {
		t.Errorf("%d enrolments after three calls; the unique constraint is what stops a "+
			"subscriber receiving the welcome sequence twice", n)
	}
}

// A draft or paused flow must not enrol anybody. The first draft of a welcome email is not
// what somebody wants delivered to their list.
func TestPGEnrollSkipsInactiveFlows(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "draft")
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "paused")
	cust := makeSubscriber(t, h, "b@example.com")

	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}
	var n int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_flow_enrollments`).Scan(&n)
	if n != 0 {
		t.Errorf("%d enrolments against flows that are not active", n)
	}
}

// The first step's delay must be honoured at enrolment. Scheduling it for NOW and letting the
// worker reschedule would fire step one immediately on a flow whose first step waits a day.
func TestPGFirstStepDelayIsHonouredAtEnrolment(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, []FlowStep{
		{DelayHours: 24, Subject: "Tomorrow", BodyHTML: "<p>x</p>"},
	}, "active")
	cust := makeSubscriber(t, h, "c@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	var dueInFuture bool
	h.pool.QueryRow(ctx,
		`SELECT next_run_at > NOW() + INTERVAL '23 hours' FROM bio_flow_enrollments
		  WHERE customer_id = $1::uuid`, cust).Scan(&dueInFuture)
	if !dueInFuture {
		t.Error("a 24-hour first step was scheduled to send immediately")
	}

	// And the worker must not send it yet.
	s := &fakeSender{}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("RunFlowsOnce: %v", err)
	}
	if len(s.sent) != 0 {
		t.Errorf("sent %d messages before the delay elapsed", len(s.sent))
	}
}

// Sending

func TestPGFlowSendsStepsInOrderAndOnce(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "d@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	s := &fakeSender{}
	withSender(t, s)

	// First pass: step one only. Step two is 48 hours out.
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if got := s.subjects(); len(got) != 1 || got[0] != "Welcome" {
		t.Fatalf("first pass sent %v, want just Welcome", got)
	}

	// Running again immediately must send nothing: step two is not due.
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if n := s.countTo("d@example.com"); n != 1 {
		t.Fatalf("%d messages after a second immediate pass, want 1", n)
	}

	// Fast-forward and the second step goes.
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 3: %v", err)
	}
	if got := s.subjects(); len(got) != 2 || got[1] != "Day three" {
		t.Fatalf("after fast-forward sent %v, want Welcome then Day three", got)
	}

	// The sequence is finished, so further passes do nothing forever.
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 4: %v", err)
	}
	if n := s.countTo("d@example.com"); n != 2 {
		t.Errorf("%d messages after the sequence completed, want 2", n)
	}

	var status string
	h.pool.QueryRow(ctx, `SELECT status FROM bio_flow_enrollments WHERE customer_id = $1::uuid`,
		cust).Scan(&status)
	if status != "completed" {
		t.Errorf("enrolment status = %q after the last step, want completed", status)
	}
}

// The test that matters most
//
// Two workers running at the same time on the same due step. Without the claim in the send
// ledger both would send, and the subscriber gets the same email twice. A single-threaded
// test would pass on an implementation with no locking at all, which is why this one is
// concurrent.
func TestPGConcurrentWorkersSendEachStepOnce(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, []FlowStep{
		{DelayHours: 0, Subject: "Only once", BodyHTML: "<p>x</p>"},
	}, "active")

	emails := []string{"p1@example.com", "p2@example.com", "p3@example.com"}
	for _, e := range emails {
		cust := makeSubscriber(t, h, e)
		if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
			t.Fatalf("EnrollCustomer: %v", err)
		}
	}
	makeDue(t, h)

	// A barrier inside the sender, so both workers are provably inside their send window at
	// the same time rather than accidentally serialising.
	var gate sync.WaitGroup
	gate.Add(1)
	s := &fakeSender{delay: func() { gate.Wait() }}
	withSender(t, s)

	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = RunFlowsOnce(ctx)
		}()
	}
	gate.Done()
	wg.Wait()

	for _, e := range emails {
		if n := s.countTo(e); n != 1 {
			t.Errorf("%s received %d copies. Two workers both sent the same step, which is "+
				"how a sending domain gets blocked.", e, n)
		}
	}

	// The ledger must agree: one row per step per enrolment, no more.
	var ledger int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_email_sends`).Scan(&ledger)
	if ledger != len(emails) {
		t.Errorf("%d ledger rows for %d recipients", ledger, len(emails))
	}
}

// Unsubscribing mid-sequence must stop it, and must stop it permanently rather than leaving
// the enrolment due again every minute.
func TestPGUnsubscribeMidSequenceCancelsTheEnrolment(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "e@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	s := &fakeSender{}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 1: %v", err)
	}
	if len(s.sent) != 1 {
		t.Fatalf("expected step one to send, got %d", len(s.sent))
	}

	// They opt out before step two.
	if _, err := h.pool.Exec(ctx,
		`UPDATE bio_customers SET subscribed = FALSE, unsubscribed_at = NOW()
		  WHERE id = $1::uuid`, cust); err != nil {
		t.Fatalf("unsubscribe: %v", err)
	}
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	if n := s.countTo("e@example.com"); n != 1 {
		t.Errorf("%d messages after unsubscribing, want 1", n)
	}

	var status, reason string
	h.pool.QueryRow(ctx,
		`SELECT status, COALESCE(stopped_reason,'') FROM bio_flow_enrollments
		  WHERE customer_id = $1::uuid`, cust).Scan(&status, &reason)
	if status != "cancelled" {
		t.Errorf("status = %q, want cancelled. Merely skipping leaves it due again in a "+
			"minute and re-checks forever.", status)
	}
	if reason == "" {
		t.Error("no stopped_reason recorded, so support cannot answer why the mail stopped")
	}
}

// A pause must suspend, not cancel. Resuming continues from where each subscriber was.
func TestPGPausingAFlowSuspendsWithoutLosingPosition(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	flowID := makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "f@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	s := &fakeSender{}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 1: %v", err)
	}

	if err := SetFlowStatus(ctx, h.ws, flowID, "paused"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run while paused: %v", err)
	}
	if n := s.countTo("f@example.com"); n != 1 {
		t.Errorf("%d messages while paused, want 1", n)
	}

	// The enrolment is still active and still at step two.
	var status string
	var step int
	h.pool.QueryRow(ctx,
		`SELECT status, step_index FROM bio_flow_enrollments WHERE customer_id = $1::uuid`,
		cust).Scan(&status, &step)
	if status != "active" || step != 1 {
		t.Errorf("after pausing: status=%q step=%d; want active at step 1 so resuming "+
			"continues rather than restarting", status, step)
	}

	if err := SetFlowStatus(ctx, h.ws, flowID, "active"); err != nil {
		t.Fatalf("resume: %v", err)
	}
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run after resume: %v", err)
	}
	if got := s.subjects(); len(got) != 2 || got[1] != "Day three" {
		t.Errorf("after resuming sent %v; the second step should follow the first, not "+
			"restart the sequence", got)
	}
}

// A provider rejection must be recorded and not retried, and must not stall the sequence.
func TestPGSendFailureIsRecordedAndNotRetried(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "bad@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	s := &fakeSender{failFor: "bad@example.com"}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 1: %v", err)
	}

	var status, errMsg string
	h.pool.QueryRow(ctx,
		`SELECT status, COALESCE(error,'') FROM bio_email_sends WHERE customer_id = $1::uuid`,
		cust).Scan(&status, &errMsg)
	if status != "failed" || errMsg == "" {
		t.Errorf("ledger row: status=%q error=%q; a rejection must be visible", status, errMsg)
	}

	// Step one is not attempted again, its ledger row stands, and the sequence moves on.
	makeDue(t, h)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("run 2: %v", err)
	}
	var rowsForStepOne int
	h.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM bio_email_sends WHERE customer_id = $1::uuid AND step_index = 0`,
		cust).Scan(&rowsForStepOne)
	if rowsForStepOne != 1 {
		t.Errorf("%d ledger rows for step one; a failed step must not be retried", rowsForStepOne)
	}
}

// With no provider configured the engine must be a no-op, not an error. A deployment building
// a subscriber list before it has a sending key is a valid state.
func TestPGRunWithNoSenderIsANoOp(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	SetEmailSender(nil)
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "g@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}
	makeDue(t, h)

	res, err := RunFlowsOnce(ctx)
	if err != nil {
		t.Fatalf("RunFlowsOnce with no sender returned an error: %v", err)
	}
	if res.Sent != 0 {
		t.Errorf("sent %d with no sender configured", res.Sent)
	}
	if SendingEnabled() {
		t.Error("SendingEnabled reported true with no sender")
	}
	// The enrolment must be untouched, so it flows the moment a key appears.
	var status string
	h.pool.QueryRow(ctx, `SELECT status FROM bio_flow_enrollments WHERE customer_id = $1::uuid`,
		cust).Scan(&status)
	if status != "active" {
		t.Errorf("enrolment status = %q; it must survive until sending is possible", status)
	}
}

// Every message must carry an unsubscribe URL. Gmail and Yahoo require a one-click header on
// bulk mail, and without it deliverability degrades regardless of content.
func TestPGSentMessagesCarryAnUnsubscribeURL(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	Configure(Config{Enabled: true, PublicOrigin: "https://trims.app"})
	makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "h@example.com")
	if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer: %v", err)
	}

	s := &fakeSender{}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("RunFlowsOnce: %v", err)
	}
	if len(s.sent) != 1 {
		t.Fatalf("expected one message, got %d", len(s.sent))
	}
	u := s.sent[0].UnsubscribeURL
	if !strings.HasPrefix(u, "https://trims.app/api/v1/public/bio/unsubscribe?token=") {
		t.Errorf("unsubscribe URL = %q", u)
	}
	// The token, not the customer id: a link built from an id lets anybody unsubscribe anybody.
	if strings.Contains(u, cust) {
		t.Error("the unsubscribe URL contains the customer id rather than a random token")
	}
}

// Flows are workspace-scoped, including the enrolment write.
func TestPGFlowsAreWorkspaceScoped(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	flowID := makeFlow(t, h, TriggerNewSubscriber, twoSteps(), "active")
	cust := makeSubscriber(t, h, "i@example.com")

	// Another workspace's enrolment call must find no flow.
	if err := EnrollCustomer(ctx, h.other, cust, TriggerNewSubscriber); err != nil {
		t.Fatalf("EnrollCustomer(other): %v", err)
	}
	var n int
	h.pool.QueryRow(ctx, `SELECT COUNT(*) FROM bio_flow_enrollments`).Scan(&n)
	if n != 0 {
		t.Errorf("%d enrolments created against another workspace's customer", n)
	}

	if err := SetFlowStatus(ctx, h.other, flowID, "paused"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace paused the flow: %v", err)
	}
	if err := DeleteFlow(ctx, h.other, flowID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another workspace deleted the flow: %v", err)
	}
	// The owner can.
	if err := SetFlowStatus(ctx, h.ws, flowID, "paused"); err != nil {
		t.Fatalf("CONTROL FAILED: the owner could not pause: %v", err)
	}
}

func TestFlowStepValidation(t *testing.T) {
	if err := ValidateFlowSteps(nil); err == nil {
		t.Error("a flow with no steps was accepted")
	}
	long := make([]FlowStep, MaxFlowSteps+1)
	for i := range long {
		long[i] = FlowStep{Subject: "s", BodyHTML: "<p>b</p>"}
	}
	if err := ValidateFlowSteps(long); err == nil {
		t.Error("an over-long flow was accepted")
	}
	bad := map[string][]FlowStep{
		"no subject":    {{BodyHTML: "<p>b</p>"}},
		"no body":       {{Subject: "s"}},
		"blank subject": {{Subject: "   ", BodyHTML: "<p>b</p>"}},
		// A negative delay schedules a step in the past and fires the sequence at once.
		"negative delay": {{Subject: "s", BodyHTML: "<p>b</p>", DelayHours: -1}},
		"absurd delay":   {{Subject: "s", BodyHTML: "<p>b</p>", DelayHours: 24 * 400}},
	}
	for name, steps := range bad {
		if err := ValidateFlowSteps(steps); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Control.
	if err := ValidateFlowSteps(twoSteps()); err != nil {
		t.Fatalf("CONTROL FAILED: a valid flow was rejected: %v", err)
	}
}

// A new flow must default to draft. Saving a sequence must not start mailing a list.
func TestPGNewFlowDefaultsToDraft(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	id, err := SaveFlow(ctx, SaveFlowInput{
		WorkspaceID: h.ws, Name: "Untitled", TriggerType: TriggerNewSubscriber,
		Steps: twoSteps(), Status: "nonsense",
	})
	if err != nil {
		t.Fatalf("SaveFlow: %v", err)
	}
	var status string
	h.pool.QueryRow(ctx, `SELECT status FROM bio_email_flows WHERE id = $1::uuid`, id).Scan(&status)
	if status != "draft" {
		t.Errorf("status = %q for an unrecognised value, want draft. A flow that starts "+
			"sending on save leaves no chance to read it back.", status)
	}
}

func TestPGFlowStats(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	flowID := makeFlow(t, h, TriggerNewSubscriber, []FlowStep{
		{Subject: "One", BodyHTML: "<p>x</p>"},
	}, "active")
	for _, e := range []string{"s1@example.com", "s2@example.com"} {
		cust := makeSubscriber(t, h, e)
		if err := EnrollCustomer(ctx, h.ws, cust, TriggerNewSubscriber); err != nil {
			t.Fatalf("EnrollCustomer: %v", err)
		}
	}
	s := &fakeSender{failFor: "s2@example.com"}
	withSender(t, s)
	if _, err := RunFlowsOnce(ctx); err != nil {
		t.Fatalf("RunFlowsOnce: %v", err)
	}

	stats, err := FlowStatsFor(ctx, h.ws, flowID)
	if err != nil {
		t.Fatalf("FlowStatsFor: %v", err)
	}
	if stats.Sent != 1 || stats.Failed != 1 {
		t.Errorf("sent=%d failed=%d, want 1 and 1", stats.Sent, stats.Failed)
	}
	if stats.Completed != 2 {
		t.Errorf("completed=%d, want 2 — a single-step flow finishes for both, including the "+
			"one whose send failed", stats.Completed)
	}
}
