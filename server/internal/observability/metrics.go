package observability

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Cardinality-capped counter vector.
//
// Dynamic label values (method|route|status) would grow an uncapped map forever
// when an attacker hits arbitrary paths like /api/x1, /api/x2, /api/x3: a
// classic cardinality explosion. So each counterVec has a hard cap (maxKeys).
// When the cap is reached, new keys are dropped and the overflow counter is
// incremented, which bounds memory at O(maxKeys) whatever the traffic.
//
// The cap is generous for legitimate use:
//   - httpRequestsTotal: 512 keys covers ~170 routes x 3 methods x 1 status
//     each. Real apps have far fewer distinct (method, route, status) tuples.
//   - All other vecs: 128 keys is more than enough for stable component names.
//
// Dropped increments are surfaced via the trims_metric_overflow_total counter
// so operators know when the cap is being hit.

const (
	httpCounterCap    = 512
	defaultCounterCap = 128
)

type counterVec struct {
	mu       sync.RWMutex
	m        map[string]*atomic.Uint64
	cap      int
	overflow atomic.Uint64 // counts dropped increments due to cap
}

func newCounterVec() *counterVec {
	return newCounterVecWithCap(defaultCounterCap)
}

func newCounterVecWithCap(cap int) *counterVec {
	return &counterVec{
		m:   make(map[string]*atomic.Uint64, cap),
		cap: cap,
	}
}

func (c *counterVec) inc(key string) {
	c.mu.RLock()
	v := c.m[key]
	c.mu.RUnlock()
	if v != nil {
		v.Add(1)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v = c.m[key]; v != nil {
		v.Add(1)
		return
	}
	// Enforce hard cap: drop new keys once the map is full.
	if len(c.m) >= c.cap {
		c.overflow.Add(1)
		return
	}
	counter := &atomic.Uint64{}
	counter.Add(1)
	c.m[key] = counter
}

func (c *counterVec) add(key string, delta uint64) {
	c.mu.RLock()
	v := c.m[key]
	c.mu.RUnlock()
	if v != nil {
		v.Add(delta)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v = c.m[key]; v != nil {
		v.Add(delta)
		return
	}
	if len(c.m) >= c.cap {
		c.overflow.Add(1)
		return
	}
	counter := &atomic.Uint64{}
	counter.Add(delta)
	c.m[key] = counter
}

func (c *counterVec) snapshot() map[string]uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make(map[string]uint64, len(c.m))
	for k, v := range c.m {
		out[k] = v.Load()
	}
	return out
}

// overflowCount returns the number of increments dropped due to the cap.
func (c *counterVec) overflowCount() uint64 {
	return c.overflow.Load()
}

// Gauge (single atomic value per key). A dedicated gaugeVec stores atomic.Int64
// values directly, so reads and writes are lock-free after the initial key
// registration.

type gaugeVec struct {
	mu  sync.RWMutex
	m   map[string]*atomic.Int64
	cap int
}

func newGaugeVec() *gaugeVec {
	return &gaugeVec{m: make(map[string]*atomic.Int64, 32), cap: defaultCounterCap}
}

func (g *gaugeVec) set(key string, val int64) {
	g.mu.RLock()
	v := g.m[key]
	g.mu.RUnlock()
	if v != nil {
		v.Store(val)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if v = g.m[key]; v != nil {
		v.Store(val)
		return
	}
	if len(g.m) >= g.cap {
		return // drop: gauge keys are always low-cardinality
	}
	gauge := &atomic.Int64{}
	gauge.Store(val)
	g.m[key] = gauge
}

func (g *gaugeVec) snapshot() map[string]int64 {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make(map[string]int64, len(g.m))
	for k, v := range g.m {
		out[k] = v.Load()
	}
	return out
}

// Package-level metric stores

var (
	// httpRequestsTotal uses a larger cap because it has three label dimensions.
	httpRequestsTotal        = newCounterVecWithCap(httpCounterCap)
	rateLimitedTotal         = newCounterVec()
	queueOverflows           = newCounterVec()
	dbSlowQueries            = newCounterVec()
	droppedEvents            = newCounterVec()
	processingLatencySumMs   = newCounterVec()
	processingOps            = newCounterVec()
	processingLatencyBuckets = newCounterVecWithCap(httpCounterCap) // component|bucket
	errorRateTotal           = newCounterVec()
	webhookFailures          atomic.Uint64

	queueDepthGauge = newGaugeVec()
)

var latencyBucketBoundsMs = []int64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// normalizeRoute collapses dynamic path segments to bound cardinality.
// /api/links/abc123/stats -> /api/links (first 2 segments only)
// This is the primary defence against cardinality explosion from short codes
// appearing in paths.
func normalizeRoute(path string) string {
	p := strings.TrimSpace(path)
	if p == "" {
		return "/"
	}
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	// Keep at most 2 segments. Short codes appear at segment 1 (/abc123) or
	// segment 2 (/api/links/abc123): truncating to 2 collapses them.
	if len(parts) > 2 {
		parts = parts[:2]
	}
	return "/" + strings.Join(parts, "/")
}

// Public increment functions

func IncHTTPRequest(method, path string, status int) {
	key := fmt.Sprintf("%s|%s|%d", strings.ToUpper(method), normalizeRoute(path), status)
	httpRequestsTotal.inc(key)
}

func IncRateLimited(scope string) {
	rateLimitedTotal.inc(scope)
}

func IncQueueOverflow(component string) {
	queueOverflows.inc(component)
}

func IncDBSlowQuery(operation string) {
	if strings.TrimSpace(operation) == "" {
		operation = "unknown"
	}
	dbSlowQueries.inc(operation)
}

func IncDroppedEvent(component string) {
	droppedEvents.inc(component)
}

// SetQueueDepth records the current depth of a named queue as a gauge.
// Uses an atomic store: no lock contention on the hot path.
func SetQueueDepth(component string, depth int) {
	if depth < 0 {
		depth = 0
	}
	queueDepthGauge.set(component, int64(depth))
}

func ObserveProcessingLatency(component string, dMs int64) {
	if dMs < 0 {
		dMs = 0
	}
	// Cap individual observations to prevent a single runaway job from
	// skewing the average. Values above 60 s are still bucketed correctly
	// but capped for the sum to keep the average meaningful.
	const maxObservableMs = 60_000
	sumMs := dMs
	if sumMs > maxObservableMs {
		sumMs = maxObservableMs
	}
	processingLatencySumMs.add(component, uint64(sumMs))
	processingOps.inc(component)
	processingLatencyBuckets.inc(component + "|" + latencyBucket(dMs))
}

func latencyBucket(v int64) string {
	for _, b := range latencyBucketBoundsMs {
		if v <= b {
			return fmt.Sprintf("le_%d", b)
		}
	}
	return "gt_5000"
}

// Metrics HTTP handler

func MetricsHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

	httpSnapshot := httpRequestsTotal.snapshot()
	rateSnapshot := rateLimitedTotal.snapshot()
	queueSnapshot := queueOverflows.snapshot()
	dbSlowSnapshot := dbSlowQueries.snapshot()
	droppedSnapshot := droppedEvents.snapshot()
	queueDepthSnapshot := queueDepthGauge.snapshot()
	processingOpsSnapshot := processingOps.snapshot()
	processingLatencySnapshot := processingLatencySumMs.snapshot()
	processingBucketSnapshot := processingLatencyBuckets.snapshot()
	errorRateSnapshot := errorRateTotal.snapshot()

	// Collect total overflow counts across all vecs for the meta-metric.
	totalOverflow := httpRequestsTotal.overflowCount() +
		rateLimitedTotal.overflowCount() +
		queueOverflows.overflowCount() +
		dbSlowQueries.overflowCount() +
		droppedEvents.overflowCount() +
		processingLatencySumMs.overflowCount() +
		processingOps.overflowCount() +
		processingLatencyBuckets.overflowCount() +
		errorRateTotal.overflowCount()

	// Reuse a single key slice to avoid repeated allocations.
	keys := make([]string, 0, 64)

	writeCounter := func(help, name string, snap map[string]uint64, splitN int, labelNames ...string) {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		keys = keys[:0]
		for k := range snap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if splitN == 1 {
				fmt.Fprintf(w, "%s{%s=%q} %d\n", name, labelNames[0], k, snap[k])
			} else {
				parts := strings.SplitN(k, "|", splitN)
				if len(parts) != splitN {
					continue
				}
				switch splitN {
				case 2:
					fmt.Fprintf(w, "%s{%s=%q,%s=%q} %d\n", name, labelNames[0], parts[0], labelNames[1], parts[1], snap[k])
				case 3:
					fmt.Fprintf(w, "%s{%s=%q,%s=%q,%s=%q} %d\n", name, labelNames[0], parts[0], labelNames[1], parts[1], labelNames[2], parts[2], snap[k])
				}
			}
		}
	}

	writeCounter("Total HTTP requests by method, route, and status.", "trims_http_requests_total", httpSnapshot, 3, "method", "route", "status")
	writeCounter("Total rate-limited requests.", "trims_rate_limited_total", rateSnapshot, 1, "scope")
	writeCounter("Total queue overflow events.", "trims_queue_overflow_total", queueSnapshot, 1, "component")
	writeCounter("Total detected slow database queries.", "trims_db_slow_queries_total", dbSlowSnapshot, 1, "operation")
	writeCounter("Total dropped events by component.", "trims_dropped_events_total", droppedSnapshot, 1, "component")
	writeCounter("Application-level errors by component and class.", "trims_error_rate_total", errorRateSnapshot, 2, "component", "error_class")

	fmt.Fprintln(w, "# HELP trims_webhook_failures_total Total webhook failures after retries.")
	fmt.Fprintln(w, "# TYPE trims_webhook_failures_total counter")
	fmt.Fprintf(w, "trims_webhook_failures_total %d\n", webhookFailures.Load())

	// Meta-metric: how many increments were dropped due to cardinality cap.
	// Non-zero values indicate an attacker is probing paths or a label is
	// accidentally high-cardinality.
	fmt.Fprintln(w, "# HELP trims_metric_overflow_total Metric increments dropped due to cardinality cap.")
	fmt.Fprintln(w, "# TYPE trims_metric_overflow_total counter")
	fmt.Fprintf(w, "trims_metric_overflow_total %d\n", totalOverflow)

	// Queue depth gauges.
	fmt.Fprintln(w, "# HELP trims_queue_depth Current in-memory queue depth by component.")
	fmt.Fprintln(w, "# TYPE trims_queue_depth gauge")
	keys = keys[:0]
	for k := range queueDepthSnapshot {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(w, "trims_queue_depth{component=%q} %d\n", k, queueDepthSnapshot[k])
	}

	// Processing latency averages.
	fmt.Fprintln(w, "# HELP trims_processing_latency_ms_avg Average processing latency in milliseconds by component.")
	fmt.Fprintln(w, "# TYPE trims_processing_latency_ms_avg gauge")
	keys = keys[:0]
	for k := range processingOpsSnapshot {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		totalMs := processingLatencySnapshot[k]
		ops := processingOpsSnapshot[k]
		avg := 0.0
		if ops > 0 {
			avg = float64(totalMs) / float64(ops)
		}
		fmt.Fprintf(w, "trims_processing_latency_ms_avg{component=%q} %.2f\n", k, avg)
	}

	// Processing latency buckets.
	writeCounter("Processing latency bucket counts.", "trims_processing_latency_bucket_total", processingBucketSnapshot, 2, "component", "bucket")
}
