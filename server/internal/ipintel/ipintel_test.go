package ipintel

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
)

// isPublicIP

// Prefix matches such as "172.2" or "172.3" also match the public ranges
// 172.2.x.x and 172.3.x.x, so these addresses must still classify as public.
func TestIsPublicIP(t *testing.T) {
	cases := []struct {
		ip     string
		public bool
		why    string
	}{
		{"172.2.3.4", true, "172.2.0.0/16 is public"},
		{"172.3.4.5", true, "172.3.0.0/16 is public"},
		{"172.15.255.255", true, "just below the private block"},
		{"172.32.0.1", true, "just above the private block"},
		{"172.217.16.142", true, "public"},

		{"172.16.0.1", false, "start of 172.16/12"},
		{"172.20.10.5", false, "inside 172.16/12"},
		{"172.31.255.255", false, "end of 172.16/12"},

		{"10.0.0.1", false, "RFC1918 /8"},
		{"192.168.1.1", false, "RFC1918 /16"},
		{"127.0.0.1", false, "loopback"},
		{"169.254.10.1", false, "link-local"},
		{"100.64.0.1", false, "CGNAT, missed entirely before"},
		{"100.127.255.255", false, "CGNAT upper bound"},
		{"100.63.255.255", true, "below CGNAT"},
		{"100.128.0.0", true, "above CGNAT"},
		{"0.0.0.0", false, "unspecified"},
		{"224.0.0.1", false, "multicast"},

		{"::1", false, "IPv6 loopback"},
		{"fe80::1", false, "IPv6 link-local"},
		{"fc00::1", false, "IPv6 unique-local"},
		{"2606:4700:4700::1111", true, "public IPv6"},
		{"fe80::1%eth0", false, "link-local with zone"},
		{"[2606:4700:4700::1111]", true, "bracketed public IPv6"},

		{"", false, "empty"},
		{"localhost", false, "hostname"},
		{"not-an-ip", false, "garbage"},
		{"1.2.3.4.5", false, "too many octets"},
		{"999.1.1.1", false, "octet out of range"},
	}
	for _, c := range cases {
		if got := isPublicIP(c.ip); got != c.public {
			t.Errorf("isPublicIP(%q) = %v, want %v (%s)", c.ip, got, c.public, c.why)
		}
	}
}

// provider matching

func TestMatchVPNProvider(t *testing.T) {
	cases := []struct{ isp, org, want string }{
		{"NordVPN", "", "nordvpn"},
		{"", "ExpressVPN Ltd", "expressvpn"},
		{"Acme VPN Services", "", "vpn"},
		{"Private Internet Access LLC", "", "private internet access"},
		{"Tor Exit Node", "", "tor exit"},

		// A bare substring test flagged anything containing the letters "vpn".
		{"Advpnet Communications", "", ""},
		{"Vpnet Telecom", "", ""},
		{"Comcast Cable", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := matchVPNProvider(c.isp, c.org); got != c.want {
			t.Errorf("matchVPNProvider(%q,%q) = %q, want %q", c.isp, c.org, got, c.want)
		}
	}
}

func TestParseASNumber(t *testing.T) {
	cases := map[string]uint{
		"AS15169 Google LLC": 15169,
		"AS13335":            13335,
		"as16509 Amazon":     16509,
		"":                   0,
		"Google LLC":         0,
		"ASXYZ":              0,
	}
	for in, want := range cases {
		if got := parseASNumber(in); got != want {
			t.Errorf("parseASNumber(%q) = %d, want %d", in, got, want)
		}
	}
}

// Verdict semantics

// The status enum exists so that unknown never reads as clean.
func TestVerdictSemantics(t *testing.T) {
	if (Verdict{Status: StatusUnknown}).Classified() {
		t.Error("unknown must not count as classified")
	}
	if (Verdict{}).Classified() {
		t.Error("zero verdict must not count as classified")
	}
	if (Verdict{Status: StatusUnknown}).Anonymized() {
		t.Error("unknown must not count as anonymized")
	}
	if !(Verdict{Status: StatusClean}).Classified() {
		t.Error("clean is a classification")
	}
	if (Verdict{Status: StatusClean}).Anonymized() {
		t.Error("clean is not anonymized")
	}
	for _, s := range []Status{StatusVPN, StatusProxy, StatusTor, StatusHosting} {
		v := Verdict{Status: s}
		if !v.Anonymized() || !v.Classified() {
			t.Errorf("%s should be classified and anonymized", s)
		}
	}
}

// LRU bounds

// Memory must be bounded by construction: the key space is attacker-influenced.
func TestLRUEvictsAndStaysBounded(t *testing.T) {
	c := newLRUCache(100)
	for i := 0; i < 10_000; i++ {
		c.Put(fmt.Sprintf("ip-%d", i), Verdict{Status: StatusClean})
	}
	if got := c.Len(); got != 100 {
		t.Fatalf("cache grew to %d, capacity was 100", got)
	}
	// Oldest evicted, newest retained.
	if _, ok := c.Get("ip-0"); ok {
		t.Error("expected the oldest entry to have been evicted")
	}
	if _, ok := c.Get("ip-9999"); !ok {
		t.Error("expected the newest entry to be present")
	}
}

func TestLRUConcurrentAccess(t *testing.T) {
	c := newLRUCache(256)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				k := fmt.Sprintf("w%d-%d", w, i%500)
				c.Put(k, Verdict{Status: StatusHosting})
				_, _ = c.Get(k)
			}
		}(w)
	}
	wg.Wait()
	if c.Len() > 256 {
		t.Fatalf("cache exceeded capacity under concurrency: %d", c.Len())
	}
}

// token bucket

func TestTokenBucketCapsSpend(t *testing.T) {
	b := newTokenBucket(5, time.Minute)
	for i := 0; i < 5; i++ {
		if !b.take() {
			t.Fatalf("expected token %d to be available", i)
		}
	}
	if b.take() {
		t.Error("bucket should be empty after its capacity is spent")
	}
}

func TestTokenBucketDrainBlocks(t *testing.T) {
	b := newTokenBucket(100, time.Minute)
	b.drain(2 * time.Second)
	if b.take() {
		t.Error("drain must block all spend for its duration")
	}
	if b.available() != 0 {
		t.Error("available must report 0 while drained")
	}
}

// circuit breaker

// A failing provider must cost one timeout, not one per unique address.
func TestCircuitBreakerOpensAndProbes(t *testing.T) {
	b := newCircuitBreaker(3, 50*time.Millisecond)

	if !b.allow() {
		t.Fatal("breaker should start closed")
	}
	b.fail()
	b.fail()
	if b.open() {
		t.Error("breaker should not open before the threshold")
	}
	b.fail()
	if !b.open() {
		t.Fatal("breaker should be open at the threshold")
	}
	if b.allow() {
		t.Error("open breaker must reject calls")
	}

	time.Sleep(70 * time.Millisecond)
	if !b.allow() {
		t.Fatal("breaker should admit one half-open probe after cooldown")
	}
	if b.allow() {
		t.Error("only ONE probe should be admitted while half-open")
	}

	b.success()
	if b.open() || !b.allow() {
		t.Error("a successful probe should close the breaker")
	}
}

// classifier guarantees

func newTestClassifier(t *testing.T) *Classifier {
	t.Helper()
	t.Setenv("ENABLE_VPN_DETECTION", "true")
	t.Setenv("IPINTEL_ALLOW_EXTERNAL", "false") // no network in tests
	t.Setenv("IPINTEL_LRU_SIZE", "1000")
	return newClassifier(zap.NewNop())
}

// Disabled must be inert, and must report unknown rather than clean.
func TestClassifyDisabledIsInert(t *testing.T) {
	t.Setenv("ENABLE_VPN_DETECTION", "false")
	c := newClassifier(zap.NewNop())
	if c.Enabled() {
		t.Fatal("classifier should be disabled")
	}
	v := c.Classify(context.Background(), "8.8.8.8")
	if v.Status != StatusUnknown {
		t.Errorf("disabled classifier returned %q, want unknown", v.Status)
	}
	if v.Classified() {
		t.Error("disabled classifier must not claim a classification")
	}
}

// A non-public address is unknown, never clean.
func TestClassifyNonPublicIsUnknown(t *testing.T) {
	c := newTestClassifier(t)
	for _, ip := range []string{"", "127.0.0.1", "10.1.2.3", "192.168.0.5", "garbage"} {
		v := c.Classify(context.Background(), ip)
		if v.Status != StatusUnknown {
			t.Errorf("Classify(%q) = %q, want unknown", ip, v.Status)
		}
	}
}

// With no local database and no external leg, everything is unknown,
// and critically, Classify still returns promptly.
func TestClassifyNeverBlocks(t *testing.T) {
	c := newTestClassifier(t)
	start := time.Now()
	for i := 0; i < 5000; i++ {
		ip := fmt.Sprintf("203.0.%d.%d", i/256, i%256)
		if v := c.Classify(context.Background(), ip); v.Classified() {
			t.Fatalf("unexpected classification for %s without any source", ip)
		}
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("5000 classifications took %s; this path must be cheap", elapsed)
	}
}

// N clicks from one address must cost one classification.
func TestClassifyBatchDeduplicates(t *testing.T) {
	c := newTestClassifier(t)
	ips := make([]string, 0, 1000)
	for i := 0; i < 1000; i++ {
		ips = append(ips, "198.51.100.7") // same address, 1000 times
	}
	out := c.ClassifyBatch(context.Background(), ips)
	if len(out) != 1 {
		t.Fatalf("expected 1 unique verdict, got %d", len(out))
	}
	if c.statDedup.Load() < 999 {
		t.Errorf("expected ~999 dedup hits, got %d", c.statDedup.Load())
	}
}

func TestClassifyBatchMixed(t *testing.T) {
	c := newTestClassifier(t)
	ips := []string{"1.1.1.1", "1.1.1.1", "8.8.8.8", "", "127.0.0.1", "8.8.8.8"}
	out := c.ClassifyBatch(context.Background(), ips)
	// "" is skipped; the rest are unique keys.
	if len(out) != 3 {
		t.Fatalf("expected 3 unique verdicts, got %d: %v", len(out), out)
	}
}

// The warm queue must be lossy rather than blocking: dropping a reputation
// lookup is always better than stalling the analytics worker.
func TestWarmQueueIsBoundedAndLossy(t *testing.T) {
	t.Setenv("ENABLE_VPN_DETECTION", "true")
	t.Setenv("IPINTEL_ALLOW_EXTERNAL", "true")
	t.Setenv("IPINTEL_WARM_QUEUE", "8")
	t.Setenv("IPINTEL_WARM_WORKERS", "1")
	// Point the breaker at a threshold of 1 so the first failure parks it, which
	// keeps this test from making repeated outbound attempts.
	t.Setenv("IPINTEL_BREAKER_FAILURES", "1")
	c := newClassifier(zap.NewNop())
	defer c.Close()

	if cap(c.pending) != 8 {
		t.Fatalf("warm queue capacity = %d, want 8", cap(c.pending))
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20_000; i++ {
			c.scheduleWarm(fmt.Sprintf("203.0.%d.%d", i/256%256, i%256))
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("scheduleWarm blocked; it must never block the caller")
	}

	if len(c.pending) > cap(c.pending) {
		t.Fatalf("queue exceeded capacity: %d > %d", len(c.pending), cap(c.pending))
	}
}

// Single-flight: many schedules for the same address enqueue once.
func TestScheduleWarmSingleFlight(t *testing.T) {
	t.Setenv("ENABLE_VPN_DETECTION", "true")
	t.Setenv("IPINTEL_ALLOW_EXTERNAL", "true")
	t.Setenv("IPINTEL_WARM_QUEUE", "64")
	t.Setenv("IPINTEL_WARM_WORKERS", "0") // nothing drains, so counts are stable
	c := newClassifier(zap.NewNop())
	defer c.Close()

	for i := 0; i < 100; i++ {
		c.scheduleWarm("198.51.100.42")
	}
	if q := c.statWarmQueue.Load(); q != 1 {
		t.Errorf("expected exactly 1 enqueue for a repeated address, got %d", q)
	}
}

func TestStatsShapeAndDisabled(t *testing.T) {
	var nilC *Classifier
	if s := nilC.Stats(); s["enabled"] != false {
		t.Error("nil classifier should report disabled")
	}
	c := newTestClassifier(t)
	s := c.Stats()
	for _, k := range []string{"enabled", "lru_size", "misses", "warm_dropped", "deduplicated"} {
		if _, ok := s[k]; !ok {
			t.Errorf("Stats() missing key %q", k)
		}
	}
}

// A malformed address must be rejected before it can be interpolated into the
// request URL, where it could otherwise retarget the lookup.
func TestRemoteRejectsMalformedIP(t *testing.T) {
	c := newRemoteClient()
	if _, err := c.lookup(context.Background(), "evil.example/x?"); err == nil {
		t.Fatal("expected malformed address to be rejected with no HTTP call")
	}
}

func TestVerdictRoundTrip(t *testing.T) {
	in := Verdict{
		Status: StatusVPN, Source: SourceLocalAnon, ASN: 9009,
		ASNOrg: "M247", IsProxy: true, ClassifiedAt: time.Now().UTC().Truncate(time.Second),
	}
	enc, err := encodeVerdict(in)
	if err != nil {
		t.Fatal(err)
	}
	out, err := decodeVerdict(enc)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != in.Status || out.ASN != in.ASN || out.ASNOrg != in.ASNOrg || out.IsProxy != in.IsProxy {
		t.Errorf("round trip mismatch: %+v vs %+v", out, in)
	}
}

// Spike safety
//
// The product requirement is absolute: classification must never slow, block or
// destabilise the click pipeline, no matter the traffic. These tests assert that
// structurally rather than by hoping.

// A provider that never answers is the worst realistic case: every lookup ties
// up a warm worker for the full timeout. Under a spike of unique addresses the
// process must still not grow goroutines without bound, because the queue is
// bounded and lossy and the pool is fixed-size.
func TestSpikeDoesNotGrowGoroutines(t *testing.T) {
	// A stub that hangs until the test finishes: simulates a wedged provider
	// without touching the real network.
	release := make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	// Teardown order matters: unblock the stub handlers before closing the
	// classifier, otherwise Close waits out its grace period and httptest's
	// Close waits for outstanding handlers.
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer stub.Close()
	defer releaseOnce()

	t.Setenv("ENABLE_VPN_DETECTION", "true")
	t.Setenv("IPINTEL_ALLOW_EXTERNAL", "true")
	t.Setenv("IPINTEL_API_URL", stub.URL+"/json/")
	t.Setenv("IPINTEL_WARM_WORKERS", "4")
	t.Setenv("IPINTEL_WARM_QUEUE", "64")
	t.Setenv("IPINTEL_HTTP_TIMEOUT_MS", "50000") // long: workers stay busy
	t.Setenv("IPINTEL_API_RATE_PER_MIN", "1000000")
	t.Setenv("IPINTEL_LRU_SIZE", "4096")

	c := newClassifier(zap.NewNop())
	defer func() { releaseOnce(); c.Close() }()

	runtime.GC()
	before := runtime.NumGoroutine()

	const (
		workers   = 64
		perWorker = 2000 // 128k classify calls over ~128k unique addresses
	)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				// Unique public addresses: worst case for cache hit rate.
				ip := fmt.Sprintf("203.%d.%d.%d", w%256, (i/256)%256, i%256)
				if v := c.Classify(context.Background(), ip); v.Anonymized() {
					t.Errorf("unclassifiable address reported as anonymized: %s", ip)
				}
			}
		}(w)
	}
	wg.Wait()
	elapsed := time.Since(start)

	runtime.GC()
	after := runtime.NumGoroutine()

	// The only goroutines this may add are the fixed warm pool. Allow generous
	// slack for the test harness and the stub server's own handlers, but this
	// must be a constant, not a function of 128k calls.
	const maxExtra = 80
	if grew := after - before; grew > maxExtra {
		t.Errorf("goroutines grew by %d (before=%d after=%d); pool must be fixed-size",
			grew, before, after)
	}

	// 128k cache/local lookups are memory operations. If this takes seconds,
	// something is doing I/O on the hot path.
	if elapsed > 30*time.Second {
		t.Errorf("128k classifications took %s; classify must not block", elapsed)
	}

	// Memory stays bounded by the LRU ceiling no matter how many unique addresses
	// were seen.
	if n := c.lru.Len(); n > 4096 {
		t.Errorf("LRU holds %d entries, above its 4096 ceiling", n)
	}

	// Most scheduling attempts must have been shed rather than queued: that is the
	// designed behaviour under a spike, and it is why nothing blocked.
	st := c.Stats()
	dropped, _ := st["warm_dropped"].(uint64)
	if dropped == 0 {
		t.Error("expected the bounded warm queue to shed work under a 128k spike")
	}
	if used := len(c.pending); used > cap(c.pending) {
		t.Errorf("warm queue over capacity: %d > %d", used, cap(c.pending))
	}
}

// Classify must remain fast even while the warm pool is saturated and the
// provider is unresponsive. This is the property the redirect pipeline depends
// on: worst-case latency is a memory lookup, never a network call.
func TestClassifyLatencyUnderSaturation(t *testing.T) {
	release := make(chan struct{})
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	releaseOnce := sync.OnceFunc(func() { close(release) })
	defer stub.Close()
	defer releaseOnce()

	t.Setenv("ENABLE_VPN_DETECTION", "true")
	t.Setenv("IPINTEL_ALLOW_EXTERNAL", "true")
	t.Setenv("IPINTEL_API_URL", stub.URL+"/json/")
	t.Setenv("IPINTEL_WARM_WORKERS", "2")
	t.Setenv("IPINTEL_WARM_QUEUE", "8")
	t.Setenv("IPINTEL_HTTP_TIMEOUT_MS", "50000")
	t.Setenv("IPINTEL_API_RATE_PER_MIN", "1000000")

	c := newClassifier(zap.NewNop())
	defer func() { releaseOnce(); c.Close() }()

	// Saturate the pool and the queue first.
	for i := 0; i < 500; i++ {
		c.Classify(context.Background(), fmt.Sprintf("198.51.%d.%d", i/256, i%256))
	}

	// Now measure individual call latency with everything jammed.
	worst := time.Duration(0)
	for i := 0; i < 2000; i++ {
		ip := fmt.Sprintf("203.0.%d.%d", i/256, i%256)
		t0 := time.Now()
		c.Classify(context.Background(), ip)
		if d := time.Since(t0); d > worst {
			worst = d
		}
	}
	// Redis is absent in unit tests, so this is LRU + local only. A single call
	// straying into the tens of milliseconds would mean it waited on something.
	if worst > 250*time.Millisecond {
		t.Errorf("worst-case Classify latency %s under saturation; must never wait on I/O", worst)
	}
}

// Disabled classification must cost essentially nothing, since that is the
// default posture and it sits in the analytics path for every click.
func BenchmarkClassifyDisabled(b *testing.B) {
	b.Setenv("ENABLE_VPN_DETECTION", "false")
	c := newClassifier(zap.NewNop())
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Classify(context.Background(), "8.8.8.8")
	}
}

// The steady state in production: the address is already known.
func BenchmarkClassifyLRUHit(b *testing.B) {
	b.Setenv("ENABLE_VPN_DETECTION", "true")
	b.Setenv("IPINTEL_ALLOW_EXTERNAL", "false")
	c := newClassifier(zap.NewNop())
	c.lru.Put("8.8.8.8", Verdict{Status: StatusHosting, Source: SourceLocalASN})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Classify(context.Background(), "8.8.8.8")
	}
}
