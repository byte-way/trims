// Package ipintel classifies visitor IP addresses as clean, VPN, proxy, Tor or
// hosting/datacenter traffic.
//
// # Design contract
//
// The redirect path must never wait for this package. Nothing here is called
// while serving a redirect: the redirect enqueues a click and returns, and
// classification happens later on the analytics worker pool.
//
// Even on the worker path, Classify never performs network I/O. It answers from,
// in order: an in-process LRU, local memory-mapped databases, and Redis. A miss
// returns StatusUnknown and schedules a best-effort background lookup on a
// fixed-size pool fed by a bounded, lossy queue. Under a spike the queue fills
// and further scheduling is dropped and counted: it never blocks, never grows
// without limit, and never spawns a goroutine per click.
//
// # Unknown is not clean
//
// StatusUnknown means "not classified", which is categorically different from
// StatusClean ("classified, and not anonymized"). Conflating the two is what
// made the old boolean is_vpn column report a confident 0% for traffic nobody
// had ever looked at. Callers should report rates over classified traffic and
// publish coverage alongside.
package ipintel

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/cache"
)

// Status is the classification outcome.
type Status string

const (
	// StatusUnknown means no source has classified this address yet.
	StatusUnknown Status = "unknown"
	// StatusClean means an authoritative source classified it as not anonymized.
	StatusClean Status = "clean"
	StatusVPN   Status = "vpn"
	StatusProxy Status = "proxy"
	StatusTor   Status = "tor"
	// StatusHosting is datacenter/cloud traffic: non-residential, commonly a VPN
	// exit, but a weaker signal than an explicit proxy flag. Kept distinct so
	// legitimate cloud traffic isn't reported as "VPN".
	StatusHosting Status = "hosting"
)

// Classification sources, recorded so a verdict is explainable.
const (
	SourceLocalAnon = "local_anon_db"
	SourceLocalASN  = "local_asn_db"
	SourceLocalCIDR = "local_cidr_list"
	SourceAPI       = "ip_api"
	SourceCache     = "cache"
)

// Verdict is the classification of a single address.
type Verdict struct {
	Status       Status    `json:"status"`
	Source       string    `json:"source,omitempty"`
	ASN          uint      `json:"asn,omitempty"`
	ASNOrg       string    `json:"asn_org,omitempty"`
	IsProxy      bool      `json:"is_proxy,omitempty"`
	IsHosting    bool      `json:"is_hosting,omitempty"`
	ClassifiedAt time.Time `json:"classified_at,omitempty"`
}

// Classified reports whether any source reached a conclusion.
func (v Verdict) Classified() bool { return v.Status != "" && v.Status != StatusUnknown }

// Anonymized reports whether the address hides its origin. Used for the
// user-facing "VPN/proxy traffic" figure.
func (v Verdict) Anonymized() bool {
	switch v.Status {
	case StatusVPN, StatusProxy, StatusTor, StatusHosting:
		return true
	}
	return false
}

// Reason is a short explanation suitable for storage alongside the event.
func (v Verdict) Reason() string {
	if !v.Classified() {
		return ""
	}
	if v.Source == "" {
		return string(v.Status)
	}
	return string(v.Status) + ":" + v.Source
}

const cachePrefix = "trims:ipintel:"

// Classifier is the layered classifier. Use Default().
type Classifier struct {
	log     *zap.Logger
	enabled bool

	lru       *lruCache
	local     *localDB
	remote    *remoteClient
	useRemote bool

	cacheTTL        time.Duration
	unknownCacheTTL time.Duration
	redisTimeout    time.Duration

	// Warm pool: fixed goroutines, bounded lossy queue, single-flight per IP.
	pending  chan string
	inflight sync.Map
	startOne sync.Once
	stopCh   chan struct{}
	wg       sync.WaitGroup

	// Counters (atomic; exported via Stats).
	statLRUHit    atomic.Uint64
	statLocalHit  atomic.Uint64
	statRedisHit  atomic.Uint64
	statMiss      atomic.Uint64
	statWarmQueue atomic.Uint64
	statWarmDrop  atomic.Uint64
	statWarmOK    atomic.Uint64
	statWarmFail  atomic.Uint64
	statDedup     atomic.Uint64
}

var (
	defaultOnce sync.Once
	defaultC    *Classifier
)

// Default returns the process-wide classifier, initialising it on first use.
func Default() *Classifier {
	defaultOnce.Do(func() { defaultC = newClassifier(zap.L()) })
	return defaultC
}

func newClassifier(log *zap.Logger) *Classifier {
	if log == nil {
		log = zap.NewNop()
	}
	enabled := boolEnv("ENABLE_VPN_DETECTION", false)

	c := &Classifier{
		log:     log,
		enabled: enabled,
		lru:     newLRUCache(intEnv("IPINTEL_LRU_SIZE", 131072)),
		// Mirrors the GeoIP precedent (GEO_ALLOW_EXTERNAL_FALLBACK): local data is
		// primary, the network is an explicit opt-in fallback.
		useRemote:       boolEnv("IPINTEL_ALLOW_EXTERNAL", true),
		cacheTTL:        time.Duration(intEnv("IPINTEL_CACHE_TTL_HOURS", 24)) * time.Hour,
		unknownCacheTTL: durationEnv("IPINTEL_UNKNOWN_TTL_MS", 10*60*1000*time.Millisecond),
		redisTimeout:    durationEnv("IPINTEL_REDIS_TIMEOUT_MS", 150*time.Millisecond),
		pending:         make(chan string, intEnv("IPINTEL_WARM_QUEUE", 8192)),
		stopCh:          make(chan struct{}),
	}
	if !enabled {
		return c
	}
	c.local = openLocalDB(log)
	if c.useRemote {
		c.remote = newRemoteClient()
	}
	if !c.local.available() && !c.useRemote {
		log.Warn("ipintel: enabled but no local database and no external fallback; " +
			"every address will stay unknown. Set IPINTEL_ASN_MMDB_PATH or IPINTEL_ALLOW_EXTERNAL=true")
	}
	return c
}

// Enabled reports whether classification is switched on.
func (c *Classifier) Enabled() bool { return c != nil && c.enabled }

// LocalOnly reports whether classification runs entirely from local data, i.e.
// with no per-request rate ceiling.
func (c *Classifier) LocalOnly() bool {
	return c != nil && c.local.authoritative() && !c.useRemote
}

// Classify returns the current verdict for an IP without any network I/O.
//
// It is safe to call from the analytics worker on every click. On a miss it
// returns StatusUnknown and schedules a background lookup; it never blocks on an
// external service and never fails.
func (c *Classifier) Classify(ctx context.Context, ip string) Verdict {
	if c == nil || !c.enabled {
		return Verdict{Status: StatusUnknown}
	}
	ip = strings.TrimSpace(ip)
	if !isPublicIP(ip) {
		// Not a classifiable visitor address. Unknown rather than clean:
		// reporting "not a VPN" about an address we cannot assess would be confident
		// nonsense.
		return Verdict{Status: StatusUnknown}
	}

	if v, ok := c.lru.Get(ip); ok {
		c.statLRUHit.Add(1)
		if v.Classified() {
			return v
		}
		// A cached "unknown" is a negative-lookup marker with a short TTL; it
		// exists purely to stop us re-queueing the same doomed IP every click.
		return v
	}

	// Local databases: memory-mapped, microseconds, no rate limit.
	if parsed := net.ParseIP(stripZone(ip)); parsed != nil && c.local.available() {
		if v, ok := c.local.lookup(parsed); ok {
			v.ClassifiedAt = time.Now().UTC()
			c.statLocalHit.Add(1)
			c.lru.Put(ip, v)
			c.storeRedis(ctx, ip, v)
			return v
		}
	}

	// Shared Redis cache: another replica may already know this address.
	if v, ok := c.loadRedis(ctx, ip); ok {
		c.statRedisHit.Add(1)
		c.lru.Put(ip, v)
		if v.Classified() {
			return v
		}
		return v
	}

	c.statMiss.Add(1)
	c.scheduleWarm(ip)
	return Verdict{Status: StatusUnknown}
}

// ClassifyBatch resolves many addresses with de-duplication, so N clicks from
// one address cost one classification rather than N.
//
// This matters at volume: 100k clicks from 20k unique IPs should perform 20k
// lookups. The previous per-click design fired a warm attempt for every click
// from an unclassified address.
func (c *Classifier) ClassifyBatch(ctx context.Context, ips []string) map[string]Verdict {
	out := make(map[string]Verdict, len(ips))
	if c == nil || !c.enabled {
		return out
	}
	for _, ip := range ips {
		ip = strings.TrimSpace(ip)
		if ip == "" {
			continue
		}
		if _, seen := out[ip]; seen {
			c.statDedup.Add(1)
			continue
		}
		out[ip] = c.Classify(ctx, ip)
	}
	return out
}

func stripZone(ip string) string {
	s := strings.Trim(strings.TrimSpace(ip), "[]")
	if i := strings.Index(s, "%"); i >= 0 {
		s = s[:i]
	}
	return s
}

// Redis shared cache

func (c *Classifier) loadRedis(ctx context.Context, ip string) (Verdict, bool) {
	if cache.Client == nil {
		return Verdict{}, false
	}
	rCtx, cancel := context.WithTimeout(ctx, c.redisTimeout)
	defer cancel()
	val, err := cache.Client.Get(rCtx, cachePrefix+ip).Result()
	if err != nil {
		return Verdict{}, false
	}
	v, err := decodeVerdict(val)
	if err != nil {
		return Verdict{}, false
	}
	if v.Source == "" {
		v.Source = SourceCache
	}
	return v, true
}

func (c *Classifier) storeRedis(ctx context.Context, ip string, v Verdict) {
	if cache.Client == nil {
		return
	}
	ttl := c.cacheTTL
	if !v.Classified() {
		// Short TTL for negatives: it suppresses re-queue storms without pinning
		// an address as unclassifiable for a day.
		ttl = c.unknownCacheTTL
	}
	payload, err := encodeVerdict(v)
	if err != nil {
		return
	}
	rCtx, cancel := context.WithTimeout(ctx, c.redisTimeout)
	defer cancel()
	_ = cache.Client.Set(rCtx, cachePrefix+ip, payload, ttl).Err()
}

// Background warm pool

func (c *Classifier) startWarmPool() {
	c.startOne.Do(func() {
		if c.remote == nil {
			return
		}
		workers := intEnv("IPINTEL_WARM_WORKERS", 4)
		for i := 0; i < workers; i++ {
			c.wg.Add(1)
			go c.warmLoop()
		}
		c.log.Info("ipintel: warm pool started",
			zap.Int("workers", workers), zap.Int("queue", cap(c.pending)))
	})
}

// scheduleWarm queues a background lookup. Never blocks: if the queue is full
// the address is dropped and counted, because delaying the analytics worker to
// make room for a reputation lookup would be the wrong trade.
func (c *Classifier) scheduleWarm(ip string) {
	if c.remote == nil || !c.useRemote {
		return
	}
	// Don't bother if the provider is already refusing us.
	if !c.remote.ready() {
		c.statWarmDrop.Add(1)
		return
	}
	// Single-flight: 500 simultaneous clicks from one new address enqueue once.
	if _, loaded := c.inflight.LoadOrStore(ip, struct{}{}); loaded {
		c.statDedup.Add(1)
		return
	}
	c.startWarmPool()
	select {
	case c.pending <- ip:
		c.statWarmQueue.Add(1)
	default:
		c.inflight.Delete(ip)
		c.statWarmDrop.Add(1)
	}
}

func (c *Classifier) warmLoop() {
	defer c.wg.Done()
	for {
		select {
		case <-c.stopCh:
			return
		case ip, ok := <-c.pending:
			if !ok {
				return
			}
			c.warmOne(ip)
			c.inflight.Delete(ip)
		}
	}
}

func (c *Classifier) warmOne(ip string) {
	// A panic on a detached goroutine is not recovered by net/http and would take
	// the process down with it.
	defer func() {
		if r := recover(); r != nil {
			c.log.Error("ipintel: recovered panic in warm worker", zap.Any("panic", r))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), c.remote.timeout+time.Second)
	defer cancel()

	v, err := c.remote.lookup(ctx, ip)
	if err != nil {
		c.statWarmFail.Add(1)
		// Cache a SHORT-lived unknown so a provider outage doesn't turn into a
		// re-queue storm. Never cache a failure as clean.
		c.lru.Put(ip, Verdict{Status: StatusUnknown})
		c.storeRedis(ctx, ip, Verdict{Status: StatusUnknown})
		return
	}
	v.ClassifiedAt = time.Now().UTC()
	c.statWarmOK.Add(1)
	c.lru.Put(ip, v)
	c.storeRedis(ctx, ip, v)
}

// Close stops the warm pool and releases the local databases. Safe to call more
// than once.
//
// The wait for in-flight workers is bounded. A warm worker can be parked inside
// a provider call for up to the HTTP timeout, so an unresponsive third party
// would otherwise hold up process shutdown. An abandoned reputation lookup costs
// nothing (the address stays unknown) so shutdown is never worth
// delaying for it.
func (c *Classifier) Close() {
	if c == nil {
		return
	}
	select {
	case <-c.stopCh:
	default:
		close(c.stopCh)
	}

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(closeGrace):
		c.log.Warn("ipintel: warm workers still busy at shutdown; abandoning in-flight lookups")
	}

	c.local.close()
}

// closeGrace bounds how long Close waits for warm workers to finish.
const closeGrace = 2 * time.Second

// Stats exposes counters for /metrics and debugging.
func (c *Classifier) Stats() map[string]any {
	if c == nil {
		return map[string]any{"enabled": false}
	}
	s := map[string]any{
		"enabled":         c.enabled,
		"local_asn_db":    c.local != nil && c.local.asn != nil,
		"local_anon_db":   c.local != nil && c.local.anon != nil,
		"local_datasets":  c.local.datasetSummary(),
		"local_only":      c.LocalOnly(),
		"external_leg":    c.useRemote && c.remote != nil,
		"lru_size":        c.lru.Len(),
		"lru_hits":        c.statLRUHit.Load(),
		"local_hits":      c.statLocalHit.Load(),
		"redis_hits":      c.statRedisHit.Load(),
		"misses":          c.statMiss.Load(),
		"warm_queued":     c.statWarmQueue.Load(),
		"warm_dropped":    c.statWarmDrop.Load(),
		"warm_ok":         c.statWarmOK.Load(),
		"warm_failed":     c.statWarmFail.Load(),
		"deduplicated":    c.statDedup.Load(),
		"warm_queue_cap":  cap(c.pending),
		"warm_queue_used": len(c.pending),
	}
	if c.remote != nil {
		s["provider_circuit_open"] = c.remote.breaker.open()
		s["provider_budget_left"] = int(c.remote.bucket.available())
	}
	return s
}

// serialization

func encodeVerdict(v Verdict) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func decodeVerdict(s string) (Verdict, error) {
	var v Verdict
	err := json.Unmarshal([]byte(s), &v)
	return v, err
}

// EnvSummary describes the effective configuration, for startup logging.
func EnvSummary() []zap.Field {
	return []zap.Field{
		zap.Bool("enabled", boolEnv("ENABLE_VPN_DETECTION", false)),
		zap.Bool("external_allowed", boolEnv("IPINTEL_ALLOW_EXTERNAL", true)),
		zap.String("asn_db", os.Getenv("IPINTEL_ASN_MMDB_PATH")),
		zap.String("anon_db", os.Getenv("IPINTEL_ANON_MMDB_PATH")),
	}
}
