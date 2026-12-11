package jobs

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// Job is a unit of work executed by the queue.
// The context passed to each job carries a per-job deadline derived from
// the job's own Timeout field (or the queue default if zero).
type Job func(context.Context) error

// Priority controls scheduling order within the queue.
// Lower numeric value = higher priority.
type Priority int

const (
	PriorityHigh   Priority = 0
	PriorityNormal Priority = 1
	PriorityLow    Priority = 2
)

// defaultJobTimeout is used when a job does not specify its own timeout.
const defaultJobTimeout = 5 * time.Second

// drainTimeout is the maximum time the queue will wait for in-flight jobs
// to complete during graceful shutdown before force-exiting.
const drainTimeout = 30 * time.Second

// JobOptions configures per-job behaviour.
type JobOptions struct {
	// Priority controls which queue tier the job is placed in.
	// Defaults to PriorityNormal.
	Priority Priority

	// Timeout overrides the per-job execution deadline.
	// Zero means use the queue default (defaultJobTimeout).
	Timeout time.Duration
}

// jobEnvelope wraps a Job with its scheduling metadata.
type jobEnvelope struct {
	fn      Job
	timeout time.Duration
}

// Queue is a multi-priority, bounded, concurrent job queue with graceful
// shutdown support.
//
// Design decisions:
//   - Three separate channels (high/normal/low) give strict priority ordering
//     without head-of-line blocking: workers always drain high before normal,
//     normal before low.
//   - Per-job timeouts prevent a single slow job from starving the worker pool.
//   - Shutdown follows a two-phase protocol: (1) stop accepting new jobs,
//     (2) drain in-flight work up to drainTimeout, then force-exit.
//   - workerWg tracks worker goroutines; jobWg tracks in-flight job executions.
//     Stop() waits on workerWg so it blocks until all workers have fully drained
//     their channels and returned.
type Queue struct {
	logger  *zap.Logger
	workers int

	// Three priority tiers. Workers poll high -> normal -> low.
	high   chan jobEnvelope
	normal chan jobEnvelope
	low    chan jobEnvelope

	stopCh    chan struct{}
	closeOnce sync.Once
	workerWg  sync.WaitGroup // tracks worker goroutines
	jobWg     sync.WaitGroup // tracks in-flight job executions (for external callers)

	dropped atomic.Uint64
	stopped atomic.Bool
}

// NewQueue creates and starts a new Queue.
//
//   - workers: number of concurrent goroutines (min 1).
//   - capacity: per-priority-tier channel buffer size (min 16).
func NewQueue(logger *zap.Logger, workers, capacity int) *Queue {
	if workers <= 0 {
		workers = 2
	}
	if capacity <= 0 {
		capacity = 256
	}
	q := &Queue{
		logger:  logger,
		workers: workers,
		high:    make(chan jobEnvelope, capacity),
		normal:  make(chan jobEnvelope, capacity),
		low:     make(chan jobEnvelope, capacity),
		stopCh:  make(chan struct{}),
	}
	q.start()
	return q
}

// start launches the worker goroutines.
func (q *Queue) start() {
	for i := 0; i < q.workers; i++ {
		q.workerWg.Add(1)
		go q.workerLoop(i)
	}
}

// workerLoop is the main loop for each worker goroutine.
// It polls priority tiers in order: high -> normal -> low.
// When stopCh is closed, it drains all remaining jobs before returning.
//
// Design: we use a single blocking select that covers all three priority
// channels plus the stop signal.  Priority is enforced by checking higher
// tiers first with non-blocking selects before falling through to the
// blocking select.  This avoids head-of-line blocking while still
// respecting priority ordering.
func (q *Queue) workerLoop(workerID int) {
	defer q.workerWg.Done()
	for {
		// Non-blocking priority checks: high -> normal -> low.
		// If a higher-priority job is available, take it immediately.
		select {
		case env, ok := <-q.high:
			if ok {
				q.execute(workerID, env)
				continue
			}
			// Channel closed: fall through to blocking select.
		default:
		}

		select {
		case env, ok := <-q.normal:
			if ok {
				q.execute(workerID, env)
				continue
			}
		default:
		}

		select {
		case env, ok := <-q.low:
			if ok {
				q.execute(workerID, env)
				continue
			}
		default:
		}

		// Nothing immediately available: block until work arrives or stop fires.
		select {
		case <-q.stopCh:
			// Drain all remaining jobs before exiting.
			// Channels are closed by Stop() so range terminates when empty.
			for env := range q.high {
				q.execute(workerID, env)
			}
			for env := range q.normal {
				q.execute(workerID, env)
			}
			for env := range q.low {
				q.execute(workerID, env)
			}
			return
		case env, ok := <-q.high:
			if ok {
				q.execute(workerID, env)
			}
		case env, ok := <-q.normal:
			if ok {
				q.execute(workerID, env)
			}
		case env, ok := <-q.low:
			if ok {
				q.execute(workerID, env)
			}
		}
	}
}

// execute runs a single job with its configured timeout.
func (q *Queue) execute(workerID int, env jobEnvelope) {
	q.jobWg.Add(1)
	defer q.jobWg.Done()

	timeout := env.timeout
	if timeout <= 0 {
		timeout = defaultJobTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := env.fn(ctx); err != nil && q.logger != nil {
		q.logger.Warn("background job failed",
			zap.Int("worker", workerID),
			zap.Error(err))
	}
}

// Enqueue adds a job with default options (PriorityNormal, default timeout).
func (q *Queue) Enqueue(job Job) error {
	return q.EnqueueWithOptions(job, JobOptions{Priority: PriorityNormal})
}

// EnqueueWithOptions adds a job with explicit priority and timeout.
func (q *Queue) EnqueueWithOptions(job Job, opts JobOptions) error {
	if q == nil {
		return fmt.Errorf("queue unavailable")
	}
	if q.stopped.Load() {
		return fmt.Errorf("queue stopped")
	}

	env := jobEnvelope{fn: job, timeout: opts.Timeout}

	var ch chan jobEnvelope
	switch opts.Priority {
	case PriorityHigh:
		ch = q.high
	case PriorityLow:
		ch = q.low
	default:
		ch = q.normal
	}

	select {
	case ch <- env:
		return nil
	default:
		q.dropped.Add(1)
		return fmt.Errorf("queue overloaded (priority=%d)", opts.Priority)
	}
}

// Dropped returns the total number of jobs dropped due to full queues.
func (q *Queue) Dropped() uint64 {
	if q == nil {
		return 0
	}
	return q.dropped.Load()
}

// Stop initiates graceful shutdown.
//
// 1. Mark the queue as stopped so no new jobs are accepted.
// 2. Signal workers to drain remaining jobs.
// 3. Wait up to drainTimeout for all in-flight jobs to complete.
// 4. If drain times out, log a warning and return anyway.
func (q *Queue) Stop() {
	if q == nil {
		return
	}
	q.closeOnce.Do(func() {
		q.stopped.Store(true)
		// Signal workers to stop accepting new work.
		close(q.stopCh)
		// Close channels after signalling stop so workers' drainAll loops
		// can use range-over-channel to drain remaining items.
		// We must close them to unblock any workers blocked in the select.
		close(q.high)
		close(q.normal)
		close(q.low)
	})

	// Wait for all worker goroutines to finish draining and return.
	// Workers drain their channels before calling workerWg.Done(), so this
	// guarantees all enqueued jobs have been executed (or the drain timed out).
	done := make(chan struct{})
	go func() {
		q.workerWg.Wait()
		close(done)
	}()
	select {
	case <-done:
		// Clean shutdown.
	case <-time.After(drainTimeout):
		if q.logger != nil {
			q.logger.Warn("queue drain timed out; some jobs may not have completed",
				zap.Duration("timeout", drainTimeout))
		}
	}
}
