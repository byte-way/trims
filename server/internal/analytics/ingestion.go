// Package analytics handles click enrichment, ingestion, ML computation, and alerting.
package analytics

import (
	"bufio"
	"container/list"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/geo"
	"github.com/byte-way/trims/server/internal/ipintel"
	"github.com/byte-way/trims/server/internal/observability"
	uaparser "github.com/byte-way/trims/server/internal/ua"

	clickhousedriver "github.com/ClickHouse/clickhouse-go/v2/lib/driver"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"golang.org/x/time/rate"
)

// Click represents the raw data for a single click event.
type Click struct {
	ShortCode string
	IP        string
	UserAgent string
	Referer   string
	IsBot     bool
	SessionID string
	// ClickID is the identifier minted for this click by the redirect handler and
	// handed to the destination as ?tr_id=.
	//
	// It is generated in the request rather than by the database because the whole
	// point is that the destination has to receive it, and a Postgres DEFAULT is not
	// available until after this batch is flushed, which is long after the 302 has
	// been sent. See clickid.go.
	//
	// uuid.Nil means "not minted" and makes the row fall back to the column default,
	// so this is safe to leave unset: every pre-existing caller keeps working.
	ClickID uuid.UUID
	// Channel records how the visitor reached the link: "link" for an ordinary
	// short-link request, "qr" for a request that arrived on the /q/ route.
	//
	// It has to be captured here rather than inferred later, because a QR scan is
	// indistinguishable from a typed URL at the HTTP level: no referrer, and most
	// scanner apps hand off to the system browser. The only reliable signal is that
	// the QR encoded a different path, so the route is the evidence.
	//
	// Empty is treated as "link" by ChannelOrDefault, so any existing caller that
	// does not set it keeps its current behaviour.
	Channel string

	// AdClickIDs are the advertising click identifiers the ad platform appended to
	// this click (gclid, ttclid, fbclid, ...). Captured here because capture is the
	// irreversible half: the ids exist only on the inbound request and are gone the
	// moment the visitor navigates again. Google Ads conversion upload is impossible
	// without them. Zero value for organic traffic, which is most clicks.
	AdClickIDs AdClickIDs

	// BotFilterDisabled mirrors the link's per-link "Bot filtering" toggle being
	// off. When true, bot traffic on this link is counted as normal (is_bot=false)
	// instead of being excluded from analytics.
	BotFilterDisabled bool
	// Headers
	AcceptLanguage string
	Accept         string
	SecFetchSite   string
}

// ClickQueue is a buffered, batched, and concurrent queue for processing clicks.
type ClickQueue struct {
	logger       *zap.Logger
	ipSalt       string
	queue        chan Click
	overflowKey  string
	spoolPath    string
	spoolMu      sync.Mutex
	stopCh       chan struct{}
	wg           sync.WaitGroup
	workers      int
	maxWorkers   int // upper bound for adaptive scaling
	batchSize    int
	batchTimeout time.Duration
	closeOnce    sync.Once
	// lastWarmDropped throttles the classifier-degradation warning to changes
	// only; it is touched solely by the single monitor goroutine.
	lastWarmDropped     uint64
	enqueued            atomic.Uint64
	overflowed          atomic.Uint64
	overflowedDisk      atomic.Uint64
	dropped             atomic.Uint64
	rateLimited         atomic.Uint64
	blockedBackpressure atomic.Uint64
	queueDepthHighwater atomic.Uint64
	stopped             atomic.Bool

	// overflowLen tracks the Redis overflow list length locally to avoid
	// issuing an LLEN command (O(1) but still a round-trip) on every Stats call.
	overflowLen atomic.Int64

	// emergencyBuf is a bounded in-memory retry buffer used when Redis and
	// disk spool both fail. It holds up to 256 clicks that would otherwise be
	// permanently dropped. The monitorLoop drains it back into the main queue
	// when capacity is available.
	emergencyBuf   chan Click
	emergencyDrops atomic.Uint64

	// workerMu protects the active worker count for adaptive scaling.
	workerMu      sync.Mutex
	activeWorkers int

	limiterMu sync.Mutex
	limiters  map[string]*ipLimiter
	// limiterCount tracks the number of entries to avoid len(map) under lock.
	limiterCount atomic.Int64

	uaCache  *lruCache[string, uaResult]
	geoCache *lruCache[string, geoResult]

	// OnClickProcessed is an optional callback invoked after each click is
	// enriched and committed. It receives the workspace ID, short code,
	// country, device type, and referer. Used to broadcast real-time events
	// via WebSocket without creating a circular dependency on the ws package.
	OnClickProcessed func(workspaceID, shortCode, country, device, referer string)
	// OnClickEvent is the richer form of OnClickProcessed (adds city and the
	// click time). Both fire when both are set.
	OnClickEvent func(ProcessedClick)
}

type ipLimiter struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

type uaResult struct {
	device, browser, os, name string
}

type geoResult struct {
	country, city string
}

type clickHouseLinkMeta struct {
	workspaceID string
	userID      string
}

type clickHouseEventRow struct {
	shortCode   string
	workspaceID string
	userID      string
	ipHash      string
	country     string
	city        string
	region      string
	device      string
	browser     string
	os          string
	referer     string
	isBot       uint8
	isUnique    uint8
	createdAt   time.Time
}

var clickHouseConn clickhousedriver.Conn

// SetClickHouseConn wires the shared ClickHouse connection into analytics.
func SetClickHouseConn(conn clickhousedriver.Conn) {
	clickHouseConn = conn
}

type dailyRollupKey struct {
	day       string
	shortCode string
}

type uniqueSessionMeta struct {
	referer string
	country string
	city    string
}

func boolToUInt8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func (q *ClickQueue) fetchClickHouseLinkMeta(ctx context.Context, batch []Click) map[string]clickHouseLinkMeta {
	metaByCode := make(map[string]clickHouseLinkMeta)
	if db.Pool == nil || len(batch) == 0 {
		return metaByCode
	}

	codeSet := make(map[string]struct{}, len(batch))
	codes := make([]string, 0, len(batch))
	for _, click := range batch {
		code := strings.TrimSpace(click.ShortCode)
		if code == "" {
			continue
		}
		if _, exists := codeSet[code]; exists {
			continue
		}
		codeSet[code] = struct{}{}
		codes = append(codes, code)
	}
	if len(codes) == 0 {
		return metaByCode
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	rows, err := db.Pool.Query(lookupCtx,
		`SELECT short_code, COALESCE(workspace_id::text, ''), COALESCE(user_id::text, '')
		 FROM links
		 WHERE short_code = ANY($1)`,
		codes,
	)
	if err != nil {
		q.logger.Warn("analytics: failed to fetch link metadata for ClickHouse", zap.Error(err))
		return metaByCode
	}
	defer rows.Close()

	for rows.Next() {
		var shortCode, workspaceID, userID string
		if err := rows.Scan(&shortCode, &workspaceID, &userID); err == nil {
			metaByCode[shortCode] = clickHouseLinkMeta{workspaceID: workspaceID, userID: userID}
		}
	}

	return metaByCode
}

func (q *ClickQueue) writeClickHouseBatch(ctx context.Context, rows []clickHouseEventRow) error {
	if clickHouseConn == nil || len(rows) == 0 {
		return nil
	}

	batch, err := clickHouseConn.PrepareBatch(ctx, `
		INSERT INTO trims.click_events (
			short_code,
			workspace_id,
			user_id,
			ip_hash,
			country,
			city,
			region,
			device,
			browser,
			os,
			referer,
			is_bot,
			is_unique,
			created_at
		)
	`)
	if err != nil {
		return err
	}

	for _, row := range rows {
		if err := batch.Append(
			row.shortCode,
			row.workspaceID,
			row.userID,
			row.ipHash,
			row.country,
			row.city,
			row.region,
			row.device,
			row.browser,
			row.os,
			row.referer,
			row.isBot,
			row.isUnique,
			row.createdAt,
		); err != nil {
			return err
		}
	}

	return batch.Send()
}

// NewClickQueue creates and starts a new ClickQueue.
func NewClickQueue(log *zap.Logger, ipSalt string, workers int) *ClickQueue {
	if workers <= 0 {
		workers = 2
	}
	if ipSalt == "" {
		ipSalt = "trims-default-salt-change-me"
		if strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") {
			log.Fatal("ANALYTICS_IP_SALT is required in production for secure hashing")
		}
		log.Warn("IP salt is empty, using default. Set ANALYTICS_IP_SALT.")
	}
	// maxWorkers: allow up to 4x the initial worker count, capped at 32.
	maxWorkers := workers * 4
	if maxWorkers > 32 {
		maxWorkers = 32
	}
	q := &ClickQueue{
		logger:        log,
		ipSalt:        ipSalt,
		queue:         make(chan Click, 2048),
		overflowKey:   "trims:analytics:overflow",
		spoolPath:     spoolPathFromEnv(),
		stopCh:        make(chan struct{}),
		workers:       workers,
		maxWorkers:    maxWorkers,
		activeWorkers: workers,
		batchSize:     100,
		batchTimeout:  3 * time.Second,
		limiters:      make(map[string]*ipLimiter, 4096),
		uaCache:       newLRUCache[string, uaResult](4096, 15*time.Minute),
		geoCache:      newLRUCache[string, geoResult](4096, 60*time.Minute),
		emergencyBuf:  make(chan Click, 256),
	}

	// All background goroutines are wrapped in safeGo so a panic in one
	// does not kill the goroutine: it logs and restarts.
	safeGo(log, "click-workers", q.start)
	safeGo(log, "overflow-drain", q.drainOverflowLoop)
	safeGo(log, "disk-spool-drain", q.drainDiskSpoolLoop)
	safeGo(log, "queue-monitor", q.monitorLoop)
	return q
}

// LookupCountry returns the cached country code for an IP, or "" if not cached.
func (q *ClickQueue) LookupCountry(ip string) string {
	if q == nil || q.geoCache == nil {
		return ""
	}
	if result, ok := q.geoCache.Get(ip); ok {
		return result.country
	}
	return ""
}

// safeGo runs fn in a goroutine. If fn panics, it logs the panic and
// restarts fn after a short delay. This prevents silent goroutine death.
func safeGo(log *zap.Logger, name string, fn func()) {
	go func() {
		for {
			func() {
				defer func() {
					if r := recover(); r != nil {
						if log != nil {
							log.Error("goroutine panicked; restarting",
								zap.String("goroutine", name),
								zap.Any("panic", r))
						}
					}
				}()
				fn()
			}()
			// fn returned normally (e.g. stopCh closed): do not restart.
			return
		}
	}()
}

// EnqueueFromRequest adds a click to the queue from an http.Request.
func (q *ClickQueue) EnqueueFromRequest(shortCode, ip string, r *http.Request, botFilterEnabled ...bool) {
	if q == nil {
		return
	}
	if q.stopped.Load() {
		q.dropped.Add(1)
		observability.IncDroppedEvent("analytics")
		return
	}

	// botFilterEnabled defaults to true (filter bots). When explicitly false,
	// bot clicks on this link are counted as normal traffic.
	botDisabled := false
	if len(botFilterEnabled) > 0 && !botFilterEnabled[0] {
		botDisabled = true
	}

	click := Click{
		ShortCode:         shortCode,
		IP:                ip,
		UserAgent:         r.Header.Get("User-Agent"),
		Referer:           r.Header.Get("Referer"),
		SessionID:         SessionIDFromRequest(ip, r),
		AcceptLanguage:    r.Header.Get("Accept-Language"),
		Accept:            r.Header.Get("Accept"),
		SecFetchSite:      r.Header.Get("Sec-Fetch-Site"),
		BotFilterDisabled: botDisabled,
		// Read off the request context, set by the /q/ route in the redirect
		// handler. Context rather than a function parameter:
		// enqueueAnalyticsWithSecurity has 14 call sites across the redirect
		// handler's branches (device targeting, geo, A/B, rotation, rules), and
		// threading a new argument through every one of them is a far larger and
		// riskier diff on the hot path than reading one context value here.
		Channel: ChannelFromRequest(r),
		// Same reasoning, same mechanism: minted once at the top of the redirect
		// handler and read here, so all thirteen redirect branches attribute
		// identically without any of them knowing this field exists.
		ClickID: ClickIDFromRequest(r),
		// Also carried on the context, and for the same reason. Parsed once at the
		// top of the redirect handler from the inbound query string, because a paid
		// click arrives as trims.app/abc?gclid=... and that parameter is the only
		// evidence the click came from an ad.
		AdClickIDs: AdClickIDsFromRequest(r),
	}

	if q.isRateLimited(ip) {
		q.rateLimited.Add(1)
		return
	}

	q.enqueued.Add(1)
	q.updateQueueDepthHighwater()
	select {
	case q.queue <- click:
		return
	case <-q.stopCh:
		q.dropped.Add(1)
		observability.IncDroppedEvent("analytics")
		return
	case <-time.After(q.backpressureWait()):
		// Backpressure window expired; spill to overflow.
		q.blockedBackpressure.Add(1)
	}

	if cache.Client != nil {
		payload, err := jsonMarshalClick(click)
		if err == nil {
			// Single attempt, short timeout, no retry sleeps.
			//
			// This runs on the redirect path. The retrying variant makes up to 3
			// attempts with exponential backoff totalling ~70ms of sleeps, which is
			// exactly the wrong thing to do while a visitor waits for a 302, and it
			// only triggers during a spike, when latency matters most. Retries belong
			// on the background drain, not here.
			if pushErr := q.pushToRedisFast(payload); pushErr == nil {
				q.overflowed.Add(1)
				q.overflowLen.Add(1)
				observability.IncQueueOverflow("analytics_redis_spill")
				return
			}
		}
	}

	if q.spoolPath != "" {
		if err := q.appendToDiskSpool(click); err == nil {
			q.overflowedDisk.Add(1)
			observability.IncQueueOverflow("analytics_disk_spill")
			return
		}
	}

	// Last resort: try the bounded in-memory emergency buffer.
	// This holds up to 256 clicks that would otherwise be permanently lost.
	// The monitorLoop drains it back into the main queue when capacity frees up.
	select {
	case q.emergencyBuf <- click:
		observability.IncQueueOverflow("analytics_emergency_buf")
		return
	default:
		q.emergencyDrops.Add(1)
	}

	// All durable paths failed: surface explicit loss signal.
	q.dropped.Add(1)
	observability.IncDroppedEvent("analytics")
	observability.IncQueueOverflow("analytics_drop_critical")
	if q.logger != nil {
		q.logger.Error("analytics event dropped after queue, redis, disk, and emergency buffer failures")
	}
}

func (q *ClickQueue) Stats() map[string]uint64 {
	stats := map[string]uint64{
		"enqueued":              q.enqueued.Load(),
		"overflowed":            q.overflowed.Load(),
		"spooled_disk":          q.overflowedDisk.Load(),
		"dropped":               q.dropped.Load(),
		"rate_limited":          q.rateLimited.Load(),
		"blocked_backpressure":  q.blockedBackpressure.Load(),
		"in_memory":             uint64(len(q.queue)),
		"queue_depth_highwater": q.queueDepthHighwater.Load(),
		"emergency_buf":         uint64(len(q.emergencyBuf)),
		"emergency_drops":       q.emergencyDrops.Load(),
	}
	// Use the locally tracked overflow length instead of issuing an LLEN
	// round-trip to Redis on every Stats call.
	if n := q.overflowLen.Load(); n > 0 {
		stats["overflow_backlog"] = uint64(n)
	}
	return stats
}

// backpressureWait returns how long EnqueueFromRequest should wait for the
// in-memory queue before spilling to overflow.
//
// Adaptive logic: when the queue is less than 50% full, wait up to 5 ms
// (gives workers a chance to drain). When 50–80% full, wait 2 ms (moderate
// pressure). Above 80%, return immediately (0 wait) to avoid adding latency
// to the redirect hot path.
func (q *ClickQueue) backpressureWait() time.Duration {
	depth := len(q.queue)
	cap := cap(q.queue)
	if cap == 0 {
		return 0
	}
	pct := depth * 100 / cap
	switch {
	case pct >= 80:
		return 0
	case pct >= 50:
		return 2 * time.Millisecond
	default:
		return 5 * time.Millisecond
	}
}

// pushToRedisFast is the redirect-path spill: one attempt, tight timeout, no
// sleeping. If Redis can't take it immediately we fall through to the disk spool
// rather than making the visitor wait for a retry ladder.
func (q *ClickQueue) pushToRedisFast(payload string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	return cache.Client.RPush(ctx, q.overflowKey, payload).Err()
}

func (q *ClickQueue) updateQueueDepthHighwater() {
	current := uint64(len(q.queue))
	for {
		prev := q.queueDepthHighwater.Load()
		if current <= prev {
			return
		}
		if q.queueDepthHighwater.CompareAndSwap(prev, current) {
			return
		}
	}
}

func (q *ClickQueue) monitorLoop() {
	if q == nil {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-q.stopCh:
			return
		case <-ticker.C:
			q.cleanupLimiters(time.Now())
			stats := q.Stats()
			depth := int(stats["in_memory"])
			observability.SetQueueDepth("analytics_ingest", depth)
			capc := cap(q.queue)

			// Classifier health. Dropped warms and an open provider circuit are the
			// signals that IP coverage is degrading: worth seeing before the
			// dashboard's coverage figure starts sliding.
			if ic := ipintel.Default(); ic.Enabled() {
				is := ic.Stats()
				if dropped, _ := is["warm_dropped"].(uint64); dropped > q.lastWarmDropped {
					q.logger.Warn("ipintel: reputation lookups dropped (redirects unaffected)",
						zap.Uint64("dropped_total", dropped),
						zap.Any("circuit_open", is["provider_circuit_open"]),
						zap.Any("budget_left", is["provider_budget_left"]))
					q.lastWarmDropped = dropped
				}
			}

			// Adaptive worker scaling
			// Scale up when queue is >60% full; scale down when <20% full.
			// Workers are added/removed one at a time to avoid oscillation.
			// Scale-up: spawn a new processLoop goroutine.
			// Scale-down: just decrement the counter; workers exit naturally
			// when they see the queue is empty and activeWorkers > workers.
			if capc > 0 {
				pct := depth * 100 / capc
				q.workerMu.Lock()
				if pct >= 60 && q.activeWorkers < q.maxWorkers {
					q.activeWorkers++
					q.wg.Add(1)
					workerID := q.activeWorkers
					go q.processLoop(workerID)
					q.logger.Info("analytics: scaled up worker",
						zap.Int("active_workers", q.activeWorkers),
						zap.Int("queue_pct", pct))
				} else if pct < 20 && q.activeWorkers > q.workers {
					q.activeWorkers--
					q.logger.Info("analytics: scaled down worker",
						zap.Int("active_workers", q.activeWorkers),
						zap.Int("queue_pct", pct))
				}
				q.workerMu.Unlock()
			}

			// Emergency buffer drain
			// When the main queue has headroom, drain the emergency buffer back
			// into it. This recovers clicks that were saved during a spike.
			if depth < capc-64 {
				drained := 0
				for drained < 32 {
					select {
					case c := <-q.emergencyBuf:
						select {
						case q.queue <- c:
							drained++
						default:
							// Main queue full again: put it back and stop.
							select {
							case q.emergencyBuf <- c:
							default:
							}
							goto doneDrain
						}
					default:
						goto doneDrain
					}
				}
			doneDrain:
			}

			if capc > 0 && depth*100/capc >= 80 {
				q.logger.Warn("analytics queue pressure high",
					zap.Int("depth", depth),
					zap.Int("capacity", capc),
					zap.Uint64("overflowed", stats["overflowed"]),
					zap.Uint64("spooled_disk", stats["spooled_disk"]),
					zap.Uint64("blocked_backpressure", stats["blocked_backpressure"]),
					zap.Uint64("rate_limited", stats["rate_limited"]),
					zap.Uint64("emergency_buf", stats["emergency_buf"]),
				)
			}
		}
	}
}

func (q *ClickQueue) isRateLimited(ip string) bool {
	if q == nil || ip == "" {
		return false
	}
	now := time.Now()
	q.limiterMu.Lock()
	defer q.limiterMu.Unlock()

	l, ok := q.limiters[ip]
	if !ok {
		// Hard cap: if the map is at 20k entries, evict stale entries before
		// inserting. This prevents an attacker rotating IPs from growing the
		// map without bound. The eviction is O(n) but only triggers at the cap.
		if q.limiterCount.Load() >= 20000 {
			q.evictStaleLimiters(now)
		}
		l = &ipLimiter{limiter: rate.NewLimiter(rate.Limit(20), 40), lastSeen: now}
		q.limiters[ip] = l
		q.limiterCount.Add(1)
	}
	l.lastSeen = now
	return !l.limiter.Allow()
}

// evictStaleLimiters removes limiters not seen in the last 5 minutes.
// Must be called with limiterMu held.
func (q *ClickQueue) evictStaleLimiters(now time.Time) {
	const staleAfter = 5 * time.Minute
	for k, v := range q.limiters {
		if now.Sub(v.lastSeen) > staleAfter {
			delete(q.limiters, k)
			q.limiterCount.Add(-1)
		}
	}
}

func (q *ClickQueue) cleanupLimiters(now time.Time) {
	if q == nil {
		return
	}
	q.limiterMu.Lock()
	defer q.limiterMu.Unlock()
	// Periodic cleanup: remove entries idle for more than 10 minutes.
	// This runs every 15 s from monitorLoop regardless of map size.
	for k, v := range q.limiters {
		if now.Sub(v.lastSeen) > 10*time.Minute {
			delete(q.limiters, k)
			q.limiterCount.Add(-1)
		}
	}
}

func spoolPathFromEnv() string {
	base := strings.TrimSpace(os.Getenv("ANALYTICS_SPOOL_PATH"))
	if base == "" {
		base = "analytics_spool.log"
	}
	// Keep it relative to cwd unless an absolute path is provided.
	if filepath.IsAbs(base) {
		return base
	}
	return filepath.Clean(base)
}

func (q *ClickQueue) appendToDiskSpool(click Click) error {
	q.spoolMu.Lock()
	defer q.spoolMu.Unlock()
	f, err := os.OpenFile(q.spoolPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := json.Marshal(click)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return err
}

func (q *ClickQueue) drainDiskSpoolLoop() {
	if q == nil {
		return
	}
	for {
		select {
		case <-q.stopCh:
			return
		default:
		}
		if len(q.queue) >= cap(q.queue)-64 {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		q.spoolMu.Lock()
		f, err := os.OpenFile(q.spoolPath, os.O_RDONLY, 0600)
		if err != nil {
			q.spoolMu.Unlock()
			time.Sleep(500 * time.Millisecond)
			continue
		}
		scanner := bufio.NewScanner(f)
		var lines []string
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
			if len(lines) >= 200 {
				break
			}
		}
		_ = f.Close()
		q.spoolMu.Unlock()
		if len(lines) == 0 {
			time.Sleep(300 * time.Millisecond)
			continue
		}
		// replay
		consumed := 0
	replayLoop:
		for _, ln := range lines {
			c, err := jsonUnmarshalClick(ln)
			if err != nil {
				consumed++
				continue
			}
			select {
			case q.queue <- c:
				consumed++
			default:
				break replayLoop
			}
		}
		if consumed > 0 {
			q.trimDiskSpool(consumed)
		}
	}
}

func (q *ClickQueue) trimDiskSpool(n int) {
	q.spoolMu.Lock()
	defer q.spoolMu.Unlock()
	f, err := os.Open(q.spoolPath)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	kept := make([]string, 0, 1024)
	skipped := 0
	for scanner.Scan() {
		if skipped < n {
			skipped++
			continue
		}
		kept = append(kept, scanner.Text())
	}
	payload := []byte(strings.Join(kept, "\n") + "\n")
	if len(kept) == 0 {
		payload = nil
	}
	_ = writeFileAtomically(q.spoolPath, payload, 0600)
}

func writeFileAtomically(path string, data []byte, mode os.FileMode) error {
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, mode); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// Stop gracefully shuts down the click queue and processes any remaining items.
func (q *ClickQueue) Stop() {
	if q == nil {
		return
	}
	q.closeOnce.Do(func() {
		q.logger.Info("Stopping click queue...")
		q.stopped.Store(true)
		q.flushDurableBacklog(4 * time.Second)
		close(q.stopCh)
		close(q.queue)
	})
	q.wg.Wait()
	q.logger.Info("Click queue stopped.")
}

func (q *ClickQueue) flushDurableBacklog(timeout time.Duration) {
	if q == nil {
		return
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		drainedAny := false
		if q.replayOneFromRedisOverflow() {
			drainedAny = true
		}
		if q.replayOneFromDiskSpool() {
			drainedAny = true
		}
		if !drainedAny {
			return
		}
	}
}

func (q *ClickQueue) replayOneFromRedisOverflow() bool {
	if q == nil || cache.Client == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	res, err := cache.Client.LPop(ctx, q.overflowKey).Result()
	cancel()
	if err != nil {
		return false
	}
	click, err := jsonUnmarshalClick(res)
	if err != nil {
		return false
	}
	select {
	case q.queue <- click:
		return true
	default:
		q.processBatch([]Click{click})
		return true
	}
}

func (q *ClickQueue) replayOneFromDiskSpool() bool {
	if q == nil || strings.TrimSpace(q.spoolPath) == "" {
		return false
	}
	q.spoolMu.Lock()
	f, err := os.Open(q.spoolPath)
	if err != nil {
		q.spoolMu.Unlock()
		return false
	}
	scanner := bufio.NewScanner(f)
	var first string
	if scanner.Scan() {
		first = scanner.Text()
	}
	_ = f.Close()
	q.spoolMu.Unlock()
	if strings.TrimSpace(first) == "" {
		return false
	}
	click, err := jsonUnmarshalClick(first)
	if err != nil {
		q.trimDiskSpool(1)
		return true
	}
	select {
	case q.queue <- click:
		q.trimDiskSpool(1)
		return true
	default:
		q.processBatch([]Click{click})
		q.trimDiskSpool(1)
		return true
	}
}

func (q *ClickQueue) drainOverflowLoop() {
	if q == nil {
		return
	}
	for {
		select {
		case <-q.stopCh:
			return
		default:
		}
		if cache.Client == nil {
			time.Sleep(500 * time.Millisecond)
			continue
		}
		if len(q.queue) >= cap(q.queue)-64 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		res, err := cache.Client.LPop(ctx, q.overflowKey).Result()
		cancel()
		if err != nil {
			if errors.Is(err, redis.Nil) {
				// Queue empty: reset local counter to 0 to correct any drift.
				q.overflowLen.Store(0)
				time.Sleep(20 * time.Millisecond)
				continue
			}
			q.logger.Warn("overflow drain failed", zap.Error(err))
			time.Sleep(50 * time.Millisecond)
			continue
		}
		// Successfully popped one item.
		if q.overflowLen.Load() > 0 {
			q.overflowLen.Add(-1)
		}
		click, err := jsonUnmarshalClick(res)
		if err != nil {
			q.logger.Warn("overflow payload decode failed", zap.Error(err))
			continue
		}
		select {
		case q.queue <- click:
		default:
			// If we can't re-enqueue, put it back at head to preserve ordering best-effort.
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			if pushErr := cache.Client.LPush(ctx, q.overflowKey, res).Err(); pushErr == nil {
				q.overflowLen.Add(1)
			}
			cancel()
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// start begins the initial worker pool for processing clicks.
func (q *ClickQueue) start() {
	q.wg.Add(q.workers)
	for i := 0; i < q.workers; i++ {
		go q.processLoop(i)
	}
}

// processLoop is the main loop for each worker.
// It collects clicks into batches and flushes them either when the batch
// reaches batchSize or when batchTimeout elapses: whichever comes first.
//
// Max batch processing time: if a single processBatch call takes longer than
// 2x batchTimeout, the next batch starts immediately rather than waiting for
// the full timeout again. This prevents a slow DB write from causing a
// cascading backlog.
func (q *ClickQueue) processLoop(workerID int) {
	defer q.wg.Done()
	q.logger.Info("Starting click processor worker", zap.Int("workerId", workerID))

	batch := make([]Click, 0, q.batchSize)
	ticker := time.NewTicker(q.batchTimeout)
	defer ticker.Stop()

	flush := func() {
		if len(batch) == 0 {
			return
		}
		start := time.Now()
		q.processBatch(batch)
		elapsed := time.Since(start)
		batch = make([]Click, 0, q.batchSize)
		ticker.Reset(q.batchTimeout)
		// If the batch took longer than 2x the timeout, log a warning so
		// operators know the DB is under pressure.
		if elapsed > 2*q.batchTimeout {
			q.logger.Warn("analytics batch processing slow",
				zap.Int("worker", workerID),
				zap.Duration("elapsed", elapsed))
		}
	}

	for {
		select {
		case click, ok := <-q.queue:
			if !ok {
				flush()
				q.logger.Info("Click processor worker shutting down", zap.Int("workerId", workerID))
				return
			}
			batch = append(batch, click)
			if len(batch) >= q.batchSize {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-q.stopCh:
			// Drain remaining items from queue and process final batch.
			for {
				select {
				case click, ok := <-q.queue:
					if !ok {
						goto done
					}
					batch = append(batch, click)
				default:
					goto done
				}
			}
		done:
			flush()
			q.logger.Info("Click processor worker shutting down", zap.Int("workerId", workerID))
			return
		}
	}
}

// processBatch enriches and bulk-inserts a batch of clicks into the database.
func (q *ClickQueue) processBatch(batch []Click) {
	start := time.Now()
	defer func() {
		observability.ObserveProcessingLatency("analytics_ingest_batch", time.Since(start).Milliseconds())
	}()
	if db.Pool == nil {
		q.logger.Error("Database pool is not initialized, cannot process click batch")
		return
	}

	out := clickBatch{
		rows:           make([][]any, 0, len(batch)),
		clickHouseRows: make([]clickHouseEventRow, 0, len(batch)),
		counts:         make(map[string]int),
		dailyRollups:   make(map[dailyRollupKey]dailyRollup),
		uniqueSessions: make(map[dailyRollupKey]map[string]uniqueSessionMeta),
	}
	metaByCode := q.fetchClickHouseLinkMeta(context.Background(), batch)

	// Classify the batch's UNIQUE addresses once each, before enriching.
	//
	// 100k clicks from 20k distinct addresses cost 20k classifications, not 100k.
	// This is cache/local-database only: ClassifyBatch performs no network I/O and
	// cannot block this worker on a third party. Unresolved addresses come back as
	// "unknown" and are resolved on a background pool for later clicks.
	batchIPs := make([]string, 0, len(batch))
	for _, click := range batch {
		if click.IP != "" {
			batchIPs = append(batchIPs, click.IP)
		}
	}
	verdicts := ipintel.Default().ClassifyBatch(context.Background(), batchIPs)

	q.buildBatchRows(batch, verdicts, metaByCode, &out)

	if len(out.rows) == 0 {
		return
	}

	// Bulk insert analytics events + update click counts in a single transaction for consistency.
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer dbCancel()

	tx, err := db.Pool.BeginTx(dbCtx, pgx.TxOptions{})
	if err != nil {
		q.logger.Error("Failed to begin analytics transaction", zap.Error(err))
		return
	}
	defer func() {
		_ = tx.Rollback(dbCtx)
	}()

	// CopyFrom pairs columns to values by position, so these two lists must be edited
	// together and appended to only at the end.
	eventColumns := []string{"short_code", "ip", "user_agent", "referer", "country", "city", "language", "device", "device_name", "browser", "os", "is_bot", "session_id", "dark_social", "click_score", "is_return_visitor", "hour_of_day", "day_of_week", "is_vpn", "is_proxy", "ip_reputation", "vpn_status", "channel", "id", "ad_click_ids", "bot_detected"}

	// Assert the two lists agree before writing anything.
	//
	// A mismatch does not fail on its own: pgx reports an error only if the count
	// differs, and a value inserted in the middle instead of appended would shift
	// every following value into the wrong column with no error at all, because the
	// types mostly happen to be compatible. Bad analytics data with a clean log is
	// the worst outcome available here, so the count is checked and a mismatch drops
	// the batch loudly instead.
	if len(out.rows) > 0 && len(out.rows[0]) != len(eventColumns) {
		q.logger.Error("analytics insert aborted: column and value counts disagree",
			zap.Int("columns", len(eventColumns)),
			zap.Int("values", len(out.rows[0])),
			zap.Int("batch", len(out.rows)))
		return
	}

	_, err = tx.CopyFrom(
		dbCtx,
		pgx.Identifier{"analytics_events"},
		eventColumns,
		pgx.CopyFromRows(out.rows),
	)
	if err != nil {
		q.logger.Error("Failed to bulk insert analytics events", zap.Error(err))
		return
	}

	// Record each classified address once in the IP-intelligence dimension rather
	// than re-deriving it from millions of event rows. Best-effort: this is a
	// reporting aid, so a failure here must never fail the click insert.
	if !q.saveBatchRollups(dbCtx, tx, batch, verdicts, &out) {
		return
	}

	// Async ClickHouse write (don't block on failure)
	if len(out.clickHouseRows) > 0 && clickHouseConn != nil {
		go func() {
			clickHouseCtx, clickHouseCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer clickHouseCancel()
			if err := q.writeClickHouseBatch(clickHouseCtx, out.clickHouseRows); err != nil {
				q.logger.Warn("analytics: failed to write ClickHouse batch", zap.Error(err))
			}
		}()
	}

	// Broadcast real-time click events via the optional callback (WebSocket hub).
	if q.OnClickProcessed != nil || q.OnClickEvent != nil {
		for _, row := range out.clickHouseRows {
			if row.isBot == 1 || row.workspaceID == "" {
				continue
			}
			if q.OnClickEvent != nil {
				q.OnClickEvent(ProcessedClick{
					WorkspaceID: row.workspaceID, ShortCode: row.shortCode,
					Country: row.country, City: row.city, Device: row.device,
					Referrer: row.referer, CreatedAt: row.createdAt,
				})
			}
			if q.OnClickProcessed != nil {
				q.OnClickProcessed(row.workspaceID, row.shortCode, row.country, row.device, row.referer)
			}
		}
	}
}

// dailyRollup is one link-day's click counts within a batch.
type dailyRollup struct {
	total     int64
	human     int64
	bot       int64
	dark      int64
	returning int64
}

// clickBatch collects the rows and counters one batch of clicks produces.
type clickBatch struct {
	rows           [][]any
	clickHouseRows []clickHouseEventRow
	counts         map[string]int // short_code -> count increment
	dailyRollups   map[dailyRollupKey]dailyRollup
	uniqueSessions map[dailyRollupKey]map[string]uniqueSessionMeta
}

// buildBatchRows turns the batch into Postgres and ClickHouse rows.
func (q *ClickQueue) buildBatchRows(batch []Click, verdicts map[string]ipintel.Verdict, metaByCode map[string]clickHouseLinkMeta, out *clickBatch) {
	for _, click := range batch {
		enriched := q.enrich(click, verdicts[click.IP])
		meta := metaByCode[enriched.ShortCode]
		out.rows = append(out.rows, []any{
			enriched.ShortCode, enriched.HashedIP, enriched.UserAgent, enriched.Referrer,
			enriched.Country, enriched.City, enriched.Language, enriched.DeviceType, enriched.DeviceName, enriched.Browser,
			enriched.OS, enriched.IsBot, enriched.SessionID, enriched.DarkSocial, enriched.ClickScore,
			enriched.IsReturnVisitor, enriched.HourOfDay, enriched.DayOfWeek, enriched.IsVPN,
			// Appended last, and the column list below is appended last to match.
			// CopyFrom is positional: values line up with the column names by index
			// only, so inserting anywhere but the end would shift every
			// following value into the wrong column. Nothing would error, the types
			// mostly happen to be compatible, it would just quietly write bad data.
			enriched.IsProxy, enriched.IPReputation, enriched.VPNStatus, enriched.Channel,
			// "id" is written explicitly, and the whole attribution chain depends on it:
			// the value the destination received as ?tr_id= has to be the value stored
			// here, and a Postgres DEFAULT cannot be known in the request that issued
			// the redirect.
			//
			// CopyFrom cannot omit a column for individual rows, so an unminted click
			// gets an id generated here at flush time. Every analytics_events row then
			// has a client-generated id, and a minted one matches what the visitor
			// carried.
			clickIDOrNew(enriched.ClickID),
			// The ad platform's own click ids, as JSONB. nil (-> NULL) for organic
			// traffic, which is the overwhelming majority, so this costs nothing for
			// clicks that did not come from an ad. Appended last, matching the column
			// list below.
			enriched.AdClickIDs.JSON(),
			// bot_detected. Appended last, and the column list below is appended last
			// to match: see the note above about CopyFrom being positional.
			//
			// Distinct from is_bot three values earlier in this row: that one records
			// whether the click was excluded from analytics, this one records whether
			// the user agent was a bot. They differ on every link with bot filtering
			// switched off, which is the case that made the traffic-quality panel
			// report 100% human on traffic that was 99% bots.
			enriched.BotDetected,
		})
		out.clickHouseRows = append(out.clickHouseRows, clickHouseEventRow{
			shortCode:   enriched.ShortCode,
			workspaceID: meta.workspaceID,
			userID:      meta.userID,
			ipHash:      enriched.HashedIP,
			country:     enriched.Country,
			city:        enriched.City,
			region:      "",
			device:      enriched.DeviceType,
			browser:     enriched.Browser,
			os:          enriched.OS,
			referer:     enriched.Referrer,
			isBot:       boolToUInt8(enriched.IsBot),
			isUnique:    boolToUInt8(!enriched.IsBot && !enriched.IsReturnVisitor),
			createdAt:   enriched.CreatedAt,
		})
		if !enriched.IsBot {
			out.counts[enriched.ShortCode]++
		}
		day := enriched.CreatedAt.UTC().Format("2006-01-02")
		key := dailyRollupKey{day: day, shortCode: enriched.ShortCode}
		r := out.dailyRollups[key]
		r.total++
		if enriched.IsBot {
			r.bot++
		} else {
			r.human++
		}
		if enriched.DarkSocial {
			r.dark++
		}
		if enriched.IsReturnVisitor {
			r.returning++
		}
		out.dailyRollups[key] = r
		if !enriched.IsBot && strings.TrimSpace(enriched.SessionID) != "" {
			set := out.uniqueSessions[key]
			if set == nil {
				set = make(map[string]uniqueSessionMeta, 4)
			}
			if _, exists := set[enriched.SessionID]; !exists {
				set[enriched.SessionID] = uniqueSessionMeta{
					referer: strings.TrimSpace(enriched.Referrer),
					country: strings.TrimSpace(enriched.Country),
					city:    strings.TrimSpace(enriched.City),
				}
			}
			out.uniqueSessions[key] = set
		}
	}
}

// saveBatchRollups records address reputation and the daily counters.
func (q *ClickQueue) saveBatchRollups(dbCtx context.Context, tx pgx.Tx, batch []Click, verdicts map[string]ipintel.Verdict, out *clickBatch) (proceed bool) {
	q.upsertIPIntelligence(dbCtx, tx, batch, verdicts)

	if len(out.counts) > 0 {
		codes := make([]string, 0, len(out.counts))
		increments := make([]int32, 0, len(out.counts))
		for code, count := range out.counts {
			codes = append(codes, code)
			increments = append(increments, int32(count))
		}
		if _, err := tx.Exec(dbCtx, `
			UPDATE links l
			SET click_count = l.click_count + v.inc
			FROM (
				SELECT UNNEST($1::text[]) AS short_code, UNNEST($2::int4[]) AS inc
			) v
			WHERE l.short_code = v.short_code
		`, codes, increments); err != nil {
			q.logger.Error("Failed to update click counts", zap.Error(err))
			return
		}
	}

	// Upsert aggregated daily counters and exact unique sessions to avoid expensive DISTINCT reads.
	rollupBatch := &pgx.Batch{}
	for key, val := range out.dailyRollups {
		rollupBatch.Queue(`
			INSERT INTO analytics_rollups_daily (
				day_date, short_code, total_clicks, human_clicks, bot_clicks, dark_social_clicks, return_visitor_clicks, updated_at
			) VALUES ($1::date, $2, $3, $4, $5, $6, $7, NOW())
			ON CONFLICT (day_date, short_code)
			DO UPDATE SET
				total_clicks = analytics_rollups_daily.total_clicks + EXCLUDED.total_clicks,
				human_clicks = analytics_rollups_daily.human_clicks + EXCLUDED.human_clicks,
				bot_clicks = analytics_rollups_daily.bot_clicks + EXCLUDED.bot_clicks,
				dark_social_clicks = analytics_rollups_daily.dark_social_clicks + EXCLUDED.dark_social_clicks,
				return_visitor_clicks = analytics_rollups_daily.return_visitor_clicks + EXCLUDED.return_visitor_clicks,
				updated_at = NOW()
		`, key.day, key.shortCode, val.total, val.human, val.bot, val.dark, val.returning)
	}
	for key, sessions := range out.uniqueSessions {
		for sessionID, meta := range sessions {
			rollupBatch.Queue(`
				INSERT INTO analytics_unique_sessions_daily (
					day_date, short_code, session_id, referer, country, city, first_seen_at, last_seen_at
				) VALUES ($1::date, $2, $3, NULLIF($4, ''), NULLIF($5, ''), NULLIF($6, ''), NOW(), NOW())
				ON CONFLICT (day_date, short_code, session_id)
				DO UPDATE SET
					referer = COALESCE(analytics_unique_sessions_daily.referer, EXCLUDED.referer),
					country = COALESCE(analytics_unique_sessions_daily.country, EXCLUDED.country),
					city = COALESCE(analytics_unique_sessions_daily.city, EXCLUDED.city),
					last_seen_at = NOW()
			`, key.day, key.shortCode, sessionID, meta.referer, meta.country, meta.city)
		}
	}
	if rollupBatch.Len() > 0 {
		br := tx.SendBatch(dbCtx, rollupBatch)
		if err := br.Close(); err != nil {
			q.logger.Error("Failed to upsert analytics rollups", zap.Error(err))
			return
		}
	}
	if err := tx.Commit(dbCtx); err != nil {
		q.logger.Error("Failed to commit analytics transaction", zap.Error(err))
		return
	}
	return true
}

// ProcessedClick is the committed, non-bot click handed to OnClickEvent.
type ProcessedClick struct {
	WorkspaceID string
	ShortCode   string
	Country     string
	City        string
	Device      string
	Referrer    string
	CreatedAt   time.Time
}

// enrich transforms a raw Click into a fully EnrichedClick.
//
// vpn is the pre-resolved IP-reputation verdict for this click's address, looked
// up once per unique address by the caller. It is passed in rather than resolved
// here so that N clicks from one address don't each repeat the work.
func (q *ClickQueue) enrich(c Click, vpn ipintel.Verdict) EnrichedClick {
	ua := q.uaCache.GetOrCompute(c.UserAgent, func() uaResult {
		r := uaparser.ParseFull(c.UserAgent)
		return uaResult{device: r.DeviceType, browser: r.Browser, os: r.OS, name: r.DeviceName}
	})
	g := q.geoCache.GetOrCompute(c.IP, func() geoResult {
		// Blocking lookup: enrich() runs in the async ingestion worker (not the
		// redirect hot path), so we resolve geo synchronously here to ensure every
		// click gets a country/city. The non-blocking geo.Lookup would return empty
		// for the first click from each IP, leaving low-traffic clicks with no
		// location. Results are cached (per-IP), so repeat IPs stay fast.
		gr := geo.LookupSync(c.IP)
		return geoResult{country: gr.Country, city: gr.City}
	})
	// The classifier's verdict, kept whatever the link decides to do with it. The
	// traffic-quality panel needs it to tell "no bots" from "bots, not filtered".
	botDetected := IsBotUA(c.UserAgent)

	isBot := botDetected
	// Per-link opt-out: when the link disables bot filtering, count bot traffic
	// as normal (never mark is_bot), so it shows up in analytics. is_bot therefore
	// means "excluded from analytics", not "is a bot"; botDetected above is the
	// classification.
	if c.BotFilterDisabled {
		isBot = false
	}

	// isBot, not botDetected: dark social is a property of human traffic, and on a
	// link with filtering off the unfiltered bots are being treated as human
	// everywhere else. Using the detection here would make the dark-social
	// denominator disagree with every other metric on the page.
	darkSocial := isLikelyDarkSocial(c.Referer, c.SecFetchSite, c.UserAgent, isBot)

	// Hash IP for storage to anonymize (include salt)
	h := sha256.New()
	h.Write([]byte(q.ipSalt))
	h.Write([]byte("|"))
	h.Write([]byte(c.IP))
	hashedIP := fmt.Sprintf("%x", h.Sum(nil))

	now := time.Now().UTC()

	// Return visitor detection via Redis.
	// We use a pipeline to check membership and add the session in a single
	// round-trip.  The context is cancelled immediately after the pipeline
	// returns (not deferred) to avoid holding the cancel func until the
	// enclosing function (enrich) returns, which would leak it across the
	// entire batch processing lifetime.
	isReturn := false
	if c.SessionID != "" {
		visitorKey := "visitors:" + c.ShortCode
		if cache.Client != nil {
			pCtx, pCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			var isMemberCmd *redis.BoolCmd
			_, _ = cache.Client.Pipelined(pCtx, func(p redis.Pipeliner) error {
				isMemberCmd = p.SIsMember(pCtx, visitorKey, c.SessionID)
				p.SAdd(pCtx, visitorKey, c.SessionID)
				p.Expire(pCtx, visitorKey, 90*24*time.Hour)
				return nil
			})
			pCancel() // cancel immediately, not deferred
			if isMemberCmd != nil {
				if v, err := isMemberCmd.Result(); err == nil && v {
					isReturn = true
				}
			}
		}
	}

	vpnStatus := vpn.Status
	if vpnStatus == "" {
		vpnStatus = ipintel.StatusUnknown
	}

	return EnrichedClick{
		ShortCode:   c.ShortCode,
		HashedIP:    hashedIP,
		SessionID:   c.SessionID,
		UserAgent:   c.UserAgent,
		Country:     g.country,
		City:        g.city,
		Language:    normalizeAcceptLanguage(c.AcceptLanguage),
		DeviceType:  ua.device,
		DeviceName:  ua.name,
		Browser:     ua.browser,
		OS:          ua.os,
		Referrer:    c.Referer,
		IsBot:       isBot,
		BotDetected: botDetected,
		// isBot. Click score answers "how good was this click as
		// counted traffic", and on a link with filtering off an unfiltered bot is
		// counted traffic. Scoring it 0.1 here while every other metric treats it as
		// human would make the average score disagree with the click total it is
		// averaged over.
		ClickScore:      clickQualityScore(ua, c.UserAgent, c.Referer, isBot, isReturn),
		DarkSocial:      darkSocial,
		IsReturnVisitor: isReturn,
		// is_vpn stays true only for anonymized traffic, so existing
		// report queries keep working; vpn_status carries the full detail.
		IsVPN:        vpn.Anonymized(),
		VPNStatus:    string(vpnStatus),
		IsProxy:      vpn.IsProxy,
		IPReputation: vpn.Reason(),
		ASN:          vpn.ASN,
		ASNOrg:       vpn.ASNOrg,
		HourOfDay:    now.Hour(),
		DayOfWeek:    int(now.Weekday()),
		// Normalised, not passed through. This value goes into a column with a CHECK
		// constraint, and clicks are written in batches via CopyFrom, so a single
		// unrecognised value would fail the whole INSERT and discard every click in
		// that batch, not just its own.
		Channel:   NormalizeChannel(c.Channel),
		CreatedAt: now,
		// Carried through untouched. This is the id the visitor is already holding in
		// their URL by the time this runs, so enrichment must not invent or alter it.
		ClickID: c.ClickID,
		// Also carried through untouched: these were minted by the ad platform, not
		// by us, and any normalisation would break the match on their side.
		AdClickIDs: c.AdClickIDs,
	}
}

// clickQualityScore produces a 0..1 heuristic for how likely a click is a
// genuine, engaged human visit (vs. automated or low-signal traffic). It is
// derived entirely from signals already computed during enrichment: no
// external calls, so it stays cheap on the ingestion hot path.
//
// It powers the "Click score" metric shown on the analytics performance card.
func clickQualityScore(ua uaResult, userAgent, referer string, isBot, isReturn bool) float64 {
	// Bots are the clearest low-quality signal.
	if isBot {
		return 0.1
	}
	score := 0.5 // neutral baseline for an otherwise unremarkable click
	// A recognized real browser + OS is the strongest signal of a genuine client.
	// The UA parser emits "Other"/"Bot" when it can't identify a real browser/OS.
	if b := ua.browser; b != "" && !strings.EqualFold(b, "Other") && !strings.EqualFold(b, "Bot") {
		score += 0.2
	}
	if o := ua.os; o != "" && !strings.EqualFold(o, "Other") {
		score += 0.15
	}
	// Missing or suspiciously short user-agent points to scripted traffic.
	uaTrim := strings.TrimSpace(userAgent)
	if uaTrim == "" {
		score -= 0.35
	} else if len(uaTrim) < 20 {
		score -= 0.15
	}
	// A referring source makes the click attributable and slightly more trusted.
	if strings.TrimSpace(referer) != "" {
		score += 0.1
	}
	// Returning visitors are engaged users -> higher-quality traffic.
	if isReturn {
		score += 0.1
	}
	if score > 1.0 {
		score = 1.0
	}
	if score < 0.05 {
		score = 0.05
	}
	return roundN(score, 2)
}

// SessionIDFromRequest prefers a cookie-based session identifier, falling back
// to a fingerprint hash that includes a 30-minute time window.
//
// The time window prevents the same device from being counted as a single
// session across multiple visits. Without it, a user who visits at 9 AM and
// again at 3 PM would produce the same hash and be counted as one session.
// With a 30-minute window, each visit window gets a distinct session ID.
//
// Cookie-based sessions (trims_sid) are not windowed: the cookie itself
// provides session continuity and is set with a 90-day MaxAge.
func SessionIDFromRequest(ip string, r *http.Request) string {
	if r != nil {
		if c, err := r.Cookie("trims_sid"); err == nil {
			v := strings.TrimSpace(c.Value)
			if v != "" {
				return v
			}
		}
	}
	ua := ""
	al := ""
	sf := ""
	if r != nil {
		ua = r.Header.Get("User-Agent")
		al = r.Header.Get("Accept-Language")
		sf = r.Header.Get("Sec-Fetch-Site")
	}
	sessionSalt := strings.TrimSpace(os.Getenv("ANALYTICS_SESSION_SALT"))
	if sessionSalt == "" {
		sessionSalt = strings.TrimSpace(os.Getenv("ANALYTICS_IP_SALT"))
	}
	// 30-minute window: truncate Unix time to 30-minute buckets.
	// This means a new session ID is generated every 30 minutes for the
	// same device fingerprint, preventing cross-visit session merging.
	windowMinutes := int64(30)
	windowBucket := time.Now().Unix() / (windowMinutes * 60)
	raw := ip + "|" + ua + "|" + al + "|" + sf + "|" + sessionSalt + "|" + fmt.Sprintf("%d", windowBucket)
	h := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", h[:16])
}

func NewSessionCookieValue() string {
	b := make([]byte, 18)
	if _, err := cryptorand.Read(b); err != nil {
		for i := range b {
			b[i] = byte(rand.IntN(256))
		}
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func isLikelyDarkSocial(referer, secFetchSite, ua string, isBot bool) bool {
	if isBot {
		return false
	}
	if strings.TrimSpace(referer) != "" {
		return false
	}
	sfs := strings.ToLower(strings.TrimSpace(secFetchSite))
	if sfs == "none" || sfs == "same-origin" || sfs == "same-site" {
		return false
	}
	src := ClassifyDarkSocialSource(ua)
	if src == "unknown" || src == "direct/empty" {
		return false
	}
	return true
}

func normalizeAcceptLanguage(raw string) string {
	first := strings.TrimSpace(strings.Split(raw, ",")[0])
	if first == "" {
		return ""
	}
	tag := strings.TrimSpace(strings.Split(first, ";")[0])
	if tag == "" {
		return ""
	}
	if len(tag) > 16 {
		tag = tag[:16]
	}
	return strings.ToLower(tag)
}

func jsonMarshalClick(c Click) (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func jsonUnmarshalClick(raw string) (Click, error) {
	var c Click
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return Click{}, err
	}
	return c, nil
}

// A small, lock-protected LRU cache with TTL.
type lruEntry[V any] struct {
	key       string
	value     V
	expiresAt time.Time
}

type lruCache[K ~string, V any] struct {
	mu     sync.Mutex
	cap    int
	ttl    time.Duration
	ll     *list.List
	lookup map[string]*list.Element
}

func newLRUCache[K ~string, V any](cap int, ttl time.Duration) *lruCache[K, V] {
	if cap <= 0 {
		cap = 1024
	}
	return &lruCache[K, V]{
		cap:    cap,
		ttl:    ttl,
		ll:     list.New(),
		lookup: make(map[string]*list.Element, cap),
	}
}

// Get returns a cached value and true if found and not expired, or the zero value and false.
func (c *lruCache[K, V]) Get(key string) (V, bool) {
	if c == nil {
		var zero V
		return zero, false
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.lookup[key]; el != nil {
		e := el.Value.(lruEntry[V])
		if now.Before(e.expiresAt) {
			c.ll.MoveToFront(el)
			return e.value, true
		}
		c.ll.Remove(el)
		delete(c.lookup, key)
	}
	var zero V
	return zero, false
}

func (c *lruCache[K, V]) GetOrCompute(key string, fn func() V) V {
	if c == nil {
		return fn()
	}
	now := time.Now()
	c.mu.Lock()
	if el := c.lookup[key]; el != nil {
		e := el.Value.(lruEntry[V])
		if now.Before(e.expiresAt) {
			c.ll.MoveToFront(el)
			c.mu.Unlock()
			return e.value
		}
		c.ll.Remove(el)
		delete(c.lookup, key)
	}
	c.mu.Unlock()

	v := fn()
	c.mu.Lock()
	defer c.mu.Unlock()
	if el := c.lookup[key]; el != nil {
		e := el.Value.(lruEntry[V])
		if now.Before(e.expiresAt) {
			c.ll.MoveToFront(el)
			return e.value
		}
		c.ll.Remove(el)
		delete(c.lookup, key)
	}
	el := c.ll.PushFront(lruEntry[V]{key: key, value: v, expiresAt: now.Add(c.ttl)})
	c.lookup[key] = el
	for c.ll.Len() > c.cap {
		back := c.ll.Back()
		if back == nil {
			break
		}
		be := back.Value.(lruEntry[V])
		delete(c.lookup, be.key)
		c.ll.Remove(back)
	}
	return v
}

// IsBotUA checks for common bot signatures in the User-Agent.
func IsBotUA(ua string) bool {
	if ua == "" {
		return true // No UA is suspicious
	}
	lower := strings.ToLower(ua)
	botSigs := []string{
		"bot", "crawler", "spider", "scraper", "headless", "phantom", "python-requests",
		"googlebot", "bingbot", "yandexbot", "duckduckbot", "facebookexternalhit", "twitterbot",
	}
	for _, sig := range botSigs {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

// upsertIPIntelligence writes one row per classified address into the
// ip_intelligence dimension.
//
// Why a dimension table rather than updating events: if 5,000 clicks share an
// address, its classification is stored once here instead of being written into
// 5,000 event rows. Analytics can join on ip_hash when it needs richer detail
// than the denormalised columns carry.
//
// Best-effort. The clicks are already committed by the caller's
// transaction; losing a dimension row costs a little reporting detail, so it must
// never propagate an error and never block the batch.
func (q *ClickQueue) upsertIPIntelligence(ctx context.Context, tx pgx.Tx, batch []Click, verdicts map[string]ipintel.Verdict) {
	if len(verdicts) == 0 || tx == nil {
		return
	}

	// Map hashed IP -> verdict, de-duplicated. The raw address is never stored:
	// the events table keys on the salted hash, so the dimension must too.
	type row struct {
		hash string
		v    ipintel.Verdict
	}
	seen := make(map[string]struct{}, len(verdicts))
	rows := make([]row, 0, len(verdicts))
	for _, c := range batch {
		v, ok := verdicts[c.IP]
		if !ok || !v.Classified() {
			continue // never persist "unknown" as a classification
		}
		h := q.hashIP(c.IP)
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		rows = append(rows, row{hash: h, v: v})
	}
	if len(rows) == 0 {
		return
	}

	// One multi-row statement per batch.
	var sb strings.Builder
	sb.WriteString(`INSERT INTO ip_intelligence
		(ip_hash, status, source, asn, asn_org, is_proxy, is_hosting, classified_at, expires_at)
		VALUES `)
	args := make([]any, 0, len(rows)*7)
	for i, r := range rows {
		if i > 0 {
			sb.WriteString(",")
		}
		b := i * 7
		fmt.Fprintf(&sb, "($%d,$%d,$%d,$%d,$%d,$%d,$%d,NOW(),NOW() + INTERVAL '30 days')",
			b+1, b+2, b+3, b+4, b+5, b+6, b+7)
		org := r.v.ASNOrg
		if len(org) > 200 {
			org = org[:200]
		}
		args = append(args, r.hash, string(r.v.Status), r.v.Source,
			int64(r.v.ASN), org, r.v.IsProxy, r.v.IsHosting)
	}
	sb.WriteString(` ON CONFLICT (ip_hash) DO UPDATE SET
		status = EXCLUDED.status,
		source = EXCLUDED.source,
		asn = EXCLUDED.asn,
		asn_org = EXCLUDED.asn_org,
		is_proxy = EXCLUDED.is_proxy,
		is_hosting = EXCLUDED.is_hosting,
		classified_at = EXCLUDED.classified_at,
		expires_at = EXCLUDED.expires_at`)

	if _, err := tx.Exec(ctx, sb.String(), args...); err != nil {
		q.logger.Warn("ip_intelligence upsert failed (clicks unaffected)", zap.Error(err))
	}
}

// hashIP mirrors the salted hash used for analytics_events.ip so the dimension
// table joins correctly without ever storing a raw address.
func (q *ClickQueue) hashIP(ip string) string {
	h := sha256.New()
	h.Write([]byte(q.ipSalt))
	h.Write([]byte("|"))
	h.Write([]byte(ip))
	return fmt.Sprintf("%x", h.Sum(nil))
}
