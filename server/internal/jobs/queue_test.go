package jobs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestEnqueueAfterStopReturnsError(t *testing.T) {
	q := NewQueue(nil, 1, 1)
	q.Stop()
	if err := q.Enqueue(func(context.Context) error { return nil }); err == nil {
		t.Fatalf("expected enqueue on stopped queue to fail")
	}
}

func TestPriorityOrdering(t *testing.T) {
	// Use a single worker and a blocking gate so we can control execution order.
	q := NewQueue(nil, 1, 64)

	gate := make(chan struct{})
	// Block the worker until we've enqueued all jobs.
	if err := q.EnqueueWithOptions(func(ctx context.Context) error {
		<-gate
		return nil
	}, JobOptions{Priority: PriorityHigh}); err != nil {
		t.Fatal(err)
	}

	var order []int
	var mu atomic.Int32

	enqueue := func(p Priority, id int) {
		q.EnqueueWithOptions(func(ctx context.Context) error {
			mu.Add(1)
			order = append(order, id)
			return nil
		}, JobOptions{Priority: p})
	}

	// Enqueue in reverse priority order.
	enqueue(PriorityLow, 3)
	enqueue(PriorityNormal, 2)
	enqueue(PriorityHigh, 1)

	// Release the gate so the worker can proceed.
	close(gate)

	// Wait for all 4 jobs (1 gate + 3 priority) to complete.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if int(mu.Load()) >= 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	q.Stop()

	if len(order) < 3 {
		t.Fatalf("expected 3 ordered jobs, got %d", len(order))
	}
	// High (1) must come before Normal (2), Normal before Low (3).
	if order[0] != 1 {
		t.Errorf("expected first job to be high-priority (1), got %d", order[0])
	}
	if order[1] != 2 {
		t.Errorf("expected second job to be normal-priority (2), got %d", order[1])
	}
	if order[2] != 3 {
		t.Errorf("expected third job to be low-priority (3), got %d", order[2])
	}
}

func TestPerJobTimeout(t *testing.T) {
	q := NewQueue(nil, 1, 8)
	defer q.Stop()

	var ctxDeadlineSet bool
	done := make(chan struct{})
	q.EnqueueWithOptions(func(ctx context.Context) error {
		_, ctxDeadlineSet = ctx.Deadline()
		close(done)
		return nil
	}, JobOptions{Timeout: 50 * time.Millisecond})

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("job did not execute within 1s")
	}
	if !ctxDeadlineSet {
		t.Error("expected context to have a deadline set by per-job timeout")
	}
}

func TestGracefulDrainOnStop(t *testing.T) {
	q := NewQueue(nil, 2, 64)

	var executed atomic.Int32
	for i := 0; i < 20; i++ {
		q.Enqueue(func(ctx context.Context) error {
			executed.Add(1)
			return nil
		})
	}
	q.Stop()

	if int(executed.Load()) != 20 {
		t.Errorf("expected 20 jobs executed after Stop(), got %d", executed.Load())
	}
}

func TestDroppedCounterOnOverload(t *testing.T) {
	// Capacity 1, single worker blocked: overflow immediately.
	q := NewQueue(nil, 1, 1)
	gate := make(chan struct{})
	q.Enqueue(func(ctx context.Context) error { <-gate; return nil })

	var dropped int
	for i := 0; i < 10; i++ {
		if err := q.Enqueue(func(ctx context.Context) error { return nil }); err != nil {
			dropped++
		}
	}
	close(gate)
	q.Stop()

	if dropped == 0 {
		t.Error("expected at least one dropped job when queue is full")
	}
	if q.Dropped() == 0 {
		t.Error("expected Dropped() counter to be non-zero")
	}
}
