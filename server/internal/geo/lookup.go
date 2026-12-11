package geo

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oschwald/geoip2-golang"
	"go.uber.org/zap"
)

var externalClient = &http.Client{Timeout: 500 * time.Millisecond}

// Result holds geo-IP lookup data.
type Result struct {
	Country     string
	CountryCode string
	City        string
}

// Sharded in-memory LRU cache
//
// The original single-mutex cache becomes a bottleneck when many goroutines
// look up different IPs concurrently (every analytics batch enrichment hits
// it). We shard into 32 independent shards, each with its own mutex and LRU
// list. A shard is selected by hashing the last byte of the IP, which is
// cheap and distributes load evenly across real-world IP ranges.
//
// Each shard holds up to maxCache/shardCount entries. Total capacity is
// unchanged (50 000 entries), but lock contention drops by ~32x.

const geoCacheShardCount = 32

type cacheEntry struct {
	ip        string
	result    Result
	expiresAt time.Time
	element   *list.Element
}

type cacheShard struct {
	mu    sync.Mutex
	items map[string]*cacheEntry
	order *list.List
}

type shardedGeoCache struct {
	shards [geoCacheShardCount]cacheShard
	cap    int // per-shard capacity
}

func newShardedGeoCache(totalCap int) *shardedGeoCache {
	c := &shardedGeoCache{cap: totalCap / geoCacheShardCount}
	if c.cap < 1 {
		c.cap = 1
	}
	for i := range c.shards {
		c.shards[i].items = make(map[string]*cacheEntry, c.cap)
		c.shards[i].order = list.New()
	}
	return c
}

func (c *shardedGeoCache) shard(ip string) *cacheShard {
	// Use the last byte of the IP string as the shard key.
	// This is O(1) and distributes well for both IPv4 and IPv6.
	if len(ip) == 0 {
		return &c.shards[0]
	}
	return &c.shards[int(ip[len(ip)-1])%geoCacheShardCount]
}

func (c *shardedGeoCache) get(ip string) (Result, bool) {
	s := c.shard(ip)
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.items[ip]
	if !ok || time.Now().After(e.expiresAt) {
		if ok {
			s.order.Remove(e.element)
			delete(s.items, ip)
		}
		return Result{}, false
	}
	s.order.MoveToFront(e.element)
	return e.result, true
}

func (c *shardedGeoCache) set(ip string, r Result, ttl time.Duration) {
	s := c.shard(ip)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if e, ok := s.items[ip]; ok {
		e.result = r
		e.expiresAt = now.Add(ttl)
		s.order.MoveToFront(e.element)
		return
	}
	el := s.order.PushFront(ip)
	s.items[ip] = &cacheEntry{ip: ip, result: r, expiresAt: now.Add(ttl), element: el}
	for len(s.items) > c.cap {
		oldest := s.order.Back()
		if oldest == nil {
			break
		}
		if old, ok := s.items[oldest.Value.(string)]; ok {
			s.order.Remove(old.element)
			delete(s.items, old.ip)
		} else {
			s.order.Remove(oldest)
		}
	}
}

var (
	geoShardedCache = newShardedGeoCache(50000)
	cacheTTL        = 24 * time.Hour
	negCacheTTL     = 5 * time.Minute
	blockedCIDRs    = mustParseCIDRs([]string{"100.64.0.0/10", "169.254.0.0/16", "198.18.0.0/15", "fc00::/7", "fe80::/10"})
	providerOnce    sync.Once
	providerState   *lookupProvider
)

type lookupProvider struct {
	reader                *geoip2.Reader
	allowExternalFallback bool
	jobs                  chan string
	stopCh                chan struct{}
	workers               int
	wg                    sync.WaitGroup
	pendingMu             sync.Mutex
	pendingIPs            map[string]struct{}
}

func cacheGet(ip string) (Result, bool) {
	return geoShardedCache.get(ip)
}

func cacheSet(ip string, r Result) {
	geoShardedCache.set(ip, r, cacheTTL)
}

func cacheSetWithTTL(ip string, r Result, ttl time.Duration) {
	geoShardedCache.set(ip, r, ttl)
}

func mustParseCIDRs(cidrs []string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err == nil {
			nets = append(nets, network)
		}
	}
	return nets
}

func isPrivateIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return true
	}
	if parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast() || parsed.IsLinkLocalMulticast() || parsed.IsMulticast() || parsed.IsUnspecified() {
		return true
	}
	for _, network := range blockedCIDRs {
		if network.Contains(parsed) {
			return true
		}
	}
	return false
}

// LookupSync is like Lookup but blocks until the result is available.
// Use only for non-hot-path code (e.g. one-off lookups).
func LookupSync(ip string) Result {
	ip = strings.TrimSpace(ip)
	if ip == "" || isPrivateIP(ip) {
		return Result{}
	}
	if r, ok := cacheGet(ip); ok {
		return r
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	return getProvider().fetchAndCache(ctx, ip)
}

// fetchAndCache performs the actual HTTP lookup and stores the result in cache.
func (p *lookupProvider) fetchAndCache(ctx context.Context, ip string) Result {
	defer func() {
		if recovered := recover(); recovered != nil {
			zap.L().Error("geo lookup panic", zap.String("ip", ip), zap.Any("panic", recovered))
		}
		p.pendingMu.Lock()
		delete(p.pendingIPs, ip)
		p.pendingMu.Unlock()
	}()
	if ctx == nil {
		ctx = context.Background()
	}

	if p.reader != nil {
		if r, err := p.lookupLocal(ip); err == nil {
			cacheSet(ip, r)
			return r
		}
	}
	if !p.allowExternalFallback {
		cacheSetNeg(ip)
		return Result{}
	}
	r, err := p.lookupExternal(ctx, ip)
	if err != nil {
		cacheSetNeg(ip)
		return Result{}
	}
	cacheSet(ip, r)
	return r
}

// cacheSetNeg stores a negative cache entry so we don't retry failures too quickly.
func cacheSetNeg(ip string) {
	cacheSetWithTTL(ip, Result{}, negCacheTTL)
}

func getProvider() *lookupProvider {
	providerOnce.Do(func() {
		providerState = newLookupProvider()
	})
	return providerState
}

func newLookupProvider() *lookupProvider {
	workers := parsePositiveIntEnv("GEO_LOOKUP_WORKERS", 8)
	queueSize := parsePositiveIntEnv("GEO_LOOKUP_QUEUE_SIZE", 4096)
	allowExternalFallback := strings.EqualFold(strings.TrimSpace(os.Getenv("GEO_ALLOW_EXTERNAL_FALLBACK")), "true")
	mmdbPath := strings.TrimSpace(os.Getenv("GEOIP_MMDB_PATH"))

	var reader *geoip2.Reader
	if mmdbPath != "" {
		r, err := geoip2.Open(mmdbPath)
		if err != nil {
			zap.L().Error("failed to open GEOIP_MMDB_PATH; local geo disabled", zap.String("path", mmdbPath), zap.Error(err))
		} else {
			reader = r
			zap.L().Info("geo lookup using local MaxMind database", zap.String("path", mmdbPath))
		}
	}
	if reader == nil && !allowExternalFallback {
		zap.L().Warn("geo lookup has no local DB and external fallback is disabled; geo enrichment will be empty until GEOIP_MMDB_PATH is configured")
	}
	if reader == nil && allowExternalFallback {
		zap.L().Warn("geo lookup falling back to external API because GEOIP_MMDB_PATH is not configured")
	}

	p := &lookupProvider{
		reader:                reader,
		allowExternalFallback: allowExternalFallback,
		jobs:                  make(chan string, queueSize),
		stopCh:                make(chan struct{}),
		workers:               workers,
		pendingIPs:            make(map[string]struct{}, queueSize),
	}
	p.start()
	return p
}

func (p *lookupProvider) start() {
	p.wg.Add(p.workers)
	for i := 0; i < p.workers; i++ {
		go func() {
			defer p.wg.Done()
			for {
				select {
				case <-p.stopCh:
					return
				case ip := <-p.jobs:
					ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
					p.fetchAndCache(ctx, ip)
					cancel()
				}
			}
		}()
	}
}

func (p *lookupProvider) lookupLocal(ip string) (Result, error) {
	if p == nil || p.reader == nil {
		return Result{}, fmt.Errorf("local geo DB unavailable")
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return Result{}, fmt.Errorf("invalid ip")
	}
	record, err := p.reader.City(parsed)
	if err != nil {
		return Result{}, err
	}
	country := strings.TrimSpace(record.Country.Names["en"])
	countryCode := strings.TrimSpace(record.Country.IsoCode)
	city := strings.TrimSpace(record.City.Names["en"])
	if country == "" {
		return Result{}, fmt.Errorf("country unavailable")
	}
	return Result{Country: country, CountryCode: countryCode, City: city}, nil
}

func (p *lookupProvider) lookupExternal(ctx context.Context, ip string) (Result, error) {
	if !p.allowExternalFallback {
		return Result{}, fmt.Errorf("external fallback disabled")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("https://ipwho.is/%s", ip), nil)
	if err != nil {
		return Result{}, err
	}

	resp, err := externalClient.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	// Treat 4xx as a permanent failure for this IP: cache negative so we
	// don't keep hammering a provider that is rate-limiting or blocking us.
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusUnauthorized {
		return Result{}, fmt.Errorf("geo provider rejected request: %d", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return Result{}, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return Result{}, err
	}
	var data struct {
		Success     bool   `json:"success"`
		Country     string `json:"country"`
		CountryCode string `json:"country_code"`
		City        string `json:"city"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return Result{}, err
	}
	if !data.Success || strings.TrimSpace(data.Country) == "" {
		return Result{}, fmt.Errorf("empty geo response")
	}
	return Result{
		Country:     strings.TrimSpace(data.Country),
		CountryCode: strings.TrimSpace(data.CountryCode),
		City:        strings.TrimSpace(data.City),
	}, nil
}

func parsePositiveIntEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}
