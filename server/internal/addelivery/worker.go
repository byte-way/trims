package addelivery

import (
	"context"
	"math/rand/v2"
	"time"

	"go.uber.org/zap"
)

// The delivery worker.
//
// A single background loop that claims due deliveries, sends each through its
// platform Sender, and records the outcome. Runs on a ticker rather than reacting
// to enqueues, because a delivery in the durable queue may
// be due minutes or hours after it was enqueued (a retry after an outage), long
// after the enqueuing request is gone.
//
// Safe to run in more than one process: claimDue uses FOR UPDATE SKIP LOCKED, so
// each instance claims a disjoint batch. The interval and batch size are modest:
// conversion volume is orders of magnitude below click volume, and hammering an ad
// platform is how you get rate-limited.

// senders is the registry of platform implementations.
//
// All four are implemented. Meta and TikTok work today with a pasted token. Google
// and LinkedIn are complete but gated on an external approval (a Google-approved
// developer token, LinkedIn-granted conversion scopes) which each sender checks up
// front and reports: see Capability.RequiresExternalApproval.
//
// Everything around them (the durable queue, retries, backoff, dedup, the delivery
// log, health reporting, the test path) is written once here and reused by all of
// them.
var senders = map[string]Sender{
	PlatformMeta:     MetaSender{},
	PlatformTikTok:   TikTokSender{},
	PlatformGoogle:   GoogleSender{},
	PlatformLinkedIn: LinkedInSender{},
}

// Worker owns the delivery loop.
type Worker struct {
	logger    *zap.Logger
	interval  time.Duration
	batchSize int
	stop      chan struct{}
}

// NewWorker builds a worker. A nil logger is tolerated (no-op).
func NewWorker(logger *zap.Logger) *Worker {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Worker{
		logger:    logger,
		interval:  30 * time.Second,
		batchSize: 50,
		stop:      make(chan struct{}),
	}
}

// RunOnce claims and processes one batch, then returns. This is the entry point for
// the app's shared background-worker harness (the `run(name, interval, fn)` loop in
// main), which already provides the ticker, context and error logging, so the
// delivery loop reuses that rather than owning a second goroutine and stop channel.
//
// batchSize is fixed here: conversion volume is far below click volume, and a large
// batch would risk tripping an ad platform's rate limit in one tick.
func RunOnce(ctx context.Context, logger *zap.Logger) error {
	w := NewWorker(logger)
	w.runOnce(ctx)
	return nil
}

// runOnce claims and processes one batch. Isolated so it can be called directly
// from a test without the ticker.
func (w *Worker) runOnce(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	due, err := claimDue(ctx, w.batchSize)
	if err != nil {
		w.logger.Warn("ad delivery: claim", zap.Error(err))
		return
	}
	for _, d := range due {
		w.process(ctx, d)
	}
}

func (w *Worker) process(ctx context.Context, d dueDelivery) {
	// The destination may have been disabled or deleted between enqueue and claim.
	// Skip rather than send: a user who turned a destination off expects it to
	// stop, including for events already queued.
	if !d.dest.Enabled || d.dest.ID == "" {
		markSkipped(ctx, d, "destination disabled or removed")
		return
	}

	sender, ok := senders[d.dest.Platform]
	if !ok {
		// A platform with no implementation yet. Skip, not dead-letter: it becomes
		// deliverable the day its sender is added, and dead-lettering would hide it.
		markSkipped(ctx, d, "no sender for platform "+d.dest.Platform)
		return
	}

	ev, err := buildEvent(ctx, d)
	if err != nil {
		// The underlying conversion row is gone or unreadable. Nothing to send, and
		// no future attempt will find it: dead-letter.
		markFailed(ctx, d, "build event: "+err.Error(), true)
		return
	}

	// Renew an expired OAuth access token before sending (Google, LinkedIn). Done
	// here rather than inside each sender so every platform gets it once, and so a
	// refresh failure is classified by the same permanent/transient rules as a
	// delivery failure: a revoked grant is permanent and asks the user to reconnect,
	// while a token endpoint outage retries.
	if d.dest.NeedsRefresh() {
		if refreshErr := RefreshAccessToken(ctx, &d.dest); refreshErr != nil {
			dead := IsPermanent(refreshErr) || d.attempts+1 >= maxAttempts
			markFailed(ctx, d, "token refresh: "+refreshErr.Error(), dead)
			return
		}
	}

	sendErr := sender.Send(ctx, d.dest, ev)
	if sendErr == nil {
		markDelivered(ctx, d)
		return
	}

	// A permanent error will fail identically forever (bad token, unknown pixel,
	// unmatchable event), so dead-letter immediately instead of burning retries on a
	// call that cannot succeed. A transient error retries until the ceiling.
	//
	// d.attempts is the count of prior failures; this failure makes it d.attempts+1,
	// so the ceiling is reached when d.attempts+1 >= maxAttempts.
	dead := IsPermanent(sendErr) || d.attempts+1 >= maxAttempts
	if dead {
		w.logger.Warn("ad delivery: dead-lettered",
			zap.String("delivery", d.id), zap.String("platform", d.dest.Platform),
			zap.Int("attempts", d.attempts), zap.Error(sendErr))
	}
	markFailed(ctx, d, sendErr.Error(), dead)
}

// jitter returns a random fraction (0..25%) of d, so a mass failure does not retry
// in lockstep when the platform recovers.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(d) / 4))
}
