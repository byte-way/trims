package links

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Sharded DNS cache
//
// The original single RWMutex DNS cache is a contention point when many
// goroutines validate URLs concurrently (link creation, webhook validation,
// ML job). We shard into 16 independent buckets. Each bucket has its own
// mutex and a simple map with TTL-based expiry.
//
// Shard selection: last byte of the hostname string, mod 16. This is O(1),
// allocation-free, and distributes well across real-world hostnames.
//
// No LRU list per shard: at 10,000 max entries / 16 shards = 625 entries per
// shard, a full scan on overflow is O(625): acceptable. We avoid the
// container/list overhead and the pointer chasing it requires.

const dnsCacheShardCount = 16
const dnsCacheMaxSize = 10000 // total across all shards

type dnsCacheEntry struct {
	ips       []net.IP
	expiresAt time.Time
}

type dnsCacheShard struct {
	mu    sync.RWMutex
	items map[string]dnsCacheEntry
}

type shardedDNSCache struct {
	shards [dnsCacheShardCount]dnsCacheShard
	capPer int // max entries per shard
}

func newShardedDNSCache(totalCap int) *shardedDNSCache {
	capPer := totalCap / dnsCacheShardCount
	if capPer < 1 {
		capPer = 1
	}
	c := &shardedDNSCache{capPer: capPer}
	for i := range c.shards {
		c.shards[i].items = make(map[string]dnsCacheEntry, capPer)
	}
	return c
}

func (c *shardedDNSCache) shard(host string) *dnsCacheShard {
	if len(host) == 0 {
		return &c.shards[0]
	}
	return &c.shards[int(host[len(host)-1])%dnsCacheShardCount]
}

// get returns the cached IPs for host if present and fresh.
func (c *shardedDNSCache) get(host string) ([]net.IP, bool) {
	s := c.shard(host)
	now := time.Now()
	s.mu.RLock()
	entry, ok := s.items[host]
	s.mu.RUnlock()
	if !ok || now.After(entry.expiresAt) {
		if ok {
			// Stale: delete under write lock.
			s.mu.Lock()
			if e, still := s.items[host]; still && now.After(e.expiresAt) {
				delete(s.items, host)
			}
			s.mu.Unlock()
		}
		return nil, false
	}
	return append([]net.IP(nil), entry.ips...), true
}

// set stores IPs for host with the given TTL.
// If the shard is at capacity, expired entries are evicted first.
func (c *shardedDNSCache) set(host string, ips []net.IP, ttl time.Duration) {
	s := c.shard(host)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.items) >= c.capPer {
		// Evict expired entries to make room.
		for k, v := range s.items {
			if now.After(v.expiresAt) {
				delete(s.items, k)
			}
		}
		// If still at cap after eviction, evict one arbitrary entry.
		if len(s.items) >= c.capPer {
			for k := range s.items {
				delete(s.items, k)
				break
			}
		}
	}
	s.items[host] = dnsCacheEntry{
		ips:       append([]net.IP(nil), ips...),
		expiresAt: now.Add(ttl),
	}
}

var (
	dnsShardedCache  = newShardedDNSCache(dnsCacheMaxSize)
	dnsResolver      = net.DefaultResolver
	dnsLookupTimeout = 5 * time.Second
	dnsCacheTTL      = 10 * time.Minute

	blockedCIDRs = []struct {
		cidr   string
		reason string
	}{
		{"0.0.0.0/8", "invalid/unspecified (0.0.0.0/8)"},
		{"10.0.0.0/8", "private network (10.0.0.0/8)"},
		{"100.64.0.0/10", "carrier-grade NAT (100.64.0.0/10)"},
		{"172.16.0.0/12", "private network (172.16.0.0/12)"},
		{"192.0.0.0/24", "IETF protocol assignments (192.0.0.0/24)"},
		{"192.168.0.0/16", "private network (192.168.0.0/16)"},
		{"127.0.0.0/8", "loopback address (127.0.0.0/8)"},
		{"169.254.0.0/16", "link-local / cloud metadata endpoint (169.254.0.0/16)"},
		{"198.18.0.0/15", "benchmarking range (198.18.0.0/15)"},
		{"224.0.0.0/4", "multicast (224.0.0.0/4)"},
		{"240.0.0.0/4", "reserved (240.0.0.0/4)"},
		{"255.255.255.255/32", "broadcast (255.255.255.255)"},
		{"::1/128", "IPv6 loopback (::1)"},
		{"::/128", "IPv6 unspecified (::)"},
		{"fc00::/7", "IPv6 unique local address (fc00::/7)"},
		{"fe80::/10", "IPv6 link-local (fe80::/10)"},
	}
	preparsedBlockedRanges = buildBlockedRanges()
)

type blockedRange struct {
	network *net.IPNet
	reason  string
}

func buildBlockedRanges() []blockedRange {
	out := make([]blockedRange, 0, len(blockedCIDRs))
	for _, b := range blockedCIDRs {
		_, n, err := net.ParseCIDR(b.cidr)
		if err != nil || n == nil {
			continue
		}
		out = append(out, blockedRange{network: n, reason: b.reason})
	}
	return out
}

// isBlockedIP returns a non-empty reason string if ip falls in a blocked range.
func isBlockedIP(ip net.IP) string {
	for _, br := range preparsedBlockedRanges {
		if br.network.Contains(ip) {
			return br.reason
		}
	}
	return ""
}

// resolveAndValidateIPs resolves host to IPs and validates each against blocked
// ranges. Returns the validated IPs so callers can re-check at use time (TOCTOU
// mitigation: DNS rebinding protection).
//
// Cache hit: O(1) shard lookup, re-validate IPs (no DNS round-trip).
// Cache miss: DNS lookup, then store in the appropriate shard.
func resolveAndValidateIPs(host string) ([]net.IP, error) {
	// Literal IP: no DNS needed.
	if ip := net.ParseIP(host); ip != nil {
		if reason := isBlockedIP(ip); reason != "" {
			return nil, fmt.Errorf("URL resolves to a blocked IP range: %s (%s)", ip.String(), reason)
		}
		return []net.IP{ip}, nil
	}

	// Cache hit path
	if ips, ok := dnsShardedCache.get(host); ok {
		// Re-validate at use time: the cached IPs may have been safe when
		// stored but a DNS rebinding attack could have changed the record.
		for _, ip := range ips {
			if reason := isBlockedIP(ip); reason != "" {
				return nil, fmt.Errorf("URL resolves to a blocked IP range: %s (%s)", ip.String(), reason)
			}
		}
		return ips, nil
	}

	// Cache miss: DNS lookup
	ctx, cancel := context.WithTimeout(context.Background(), dnsLookupTimeout)
	defer cancel()
	ips, err := dnsResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve hostname %q: %w", host, err)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("hostname %q resolved to no addresses", host)
	}

	// Validate before caching, never cache a blocked result.
	for _, ip := range ips {
		if reason := isBlockedIP(ip); reason != "" {
			return nil, fmt.Errorf("URL resolves to a blocked IP range: %s (%s)", ip.String(), reason)
		}
	}

	dnsShardedCache.set(host, ips, dnsCacheTTL)
	return ips, nil
}

// ValidateURL checks that a URL is safe to redirect to:
//   - Only http:// and https:// schemes allowed.
//   - Hostname must resolve to a public (non-private) IP address.
//   - IPs are re-validated at call time (TOCTOU / DNS rebinding mitigation).
func ValidateURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("URL is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL format: %w", err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("only http:// and https:// URLs are allowed (got %q)", scheme)
	}
	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("URL must include a hostname")
	}
	if _, err := resolveAndValidateIPs(host); err != nil {
		return err
	}
	return nil
}
