package ipintel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// External fallback
//
// This is the only component that touches the network, and it is
// wrapped in three independent safety devices:
//
//   token bucket, never exceed the provider's documented rate budget.
//   circuit breaker: stop calling a provider that is failing, so a third-party
//                     outage costs us one timeout, not one per unique IP.
//   hard timeout: a dedicated client with redirects disabled.
//
// None of this runs on the redirect path. It runs on a fixed-size warm pool
// behind a bounded, lossy queue (see classifier.Warm).

const (
	apiURLFree = "http://ip-api.com/json/"
	apiURLPro  = "https://pro.ip-api.com/json/"
)

type remoteClient struct {
	http    *http.Client
	apiKey  string
	timeout time.Duration
	// baseURL overrides the provider endpoint (IPINTEL_API_URL). Set it to point
	// at a self-hosted or alternative ip-api-compatible service, or at a stub in
	// tests. Empty means use the ip-api.com endpoint implied by the API key.
	baseURL string

	bucket  *tokenBucket
	breaker *circuitBreaker
}

func newRemoteClient() *remoteClient {
	timeout := durationEnv("IPINTEL_HTTP_TIMEOUT_MS", 2500*time.Millisecond)
	// The free tier documents 45 requests/minute. Default a little under it so a
	// burst never trips the provider's own limiter.
	rate := intEnv("IPINTEL_API_RATE_PER_MIN", 40)
	if strings.TrimSpace(os.Getenv("IPAPI_KEY")) != "" {
		// Paid tier lifts the cap; still bounded so a bug can't spend real money
		// without limit.
		rate = intEnv("IPINTEL_API_RATE_PER_MIN", 6000)
	}
	return &remoteClient{
		http: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		apiKey:  strings.TrimSpace(os.Getenv("IPAPI_KEY")),
		timeout: timeout,
		baseURL: strings.TrimSpace(os.Getenv("IPINTEL_API_URL")),
		bucket:  newTokenBucket(rate, time.Minute),
		breaker: newCircuitBreaker(
			intEnv("IPINTEL_BREAKER_FAILURES", 5),
			durationEnv("IPINTEL_BREAKER_COOLDOWN_MS", 60_000*time.Millisecond),
		),
	}
}

// ready reports whether a call is permitted right now without consuming budget.
func (c *remoteClient) ready() bool {
	return c.breaker.allow() && c.bucket.available() > 0
}

type ipAPIResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Country string `json:"country"`
	City    string `json:"city"`
	ISP     string `json:"isp"`
	Org     string `json:"org"`
	AS      string `json:"as"`
	Proxy   bool   `json:"proxy"`
	Hosting bool   `json:"hosting"`
	Query   string `json:"query"`
}

// lookup performs one classification. An error means "no answer": callers must
// never persist that as a clean verdict.
func (c *remoteClient) lookup(ctx context.Context, ip string) (Verdict, error) {
	v := Verdict{Status: StatusUnknown}

	// The IP is interpolated into the request path, so it must be a real address
	// and nothing else; otherwise a crafted value could retarget the lookup.
	if net.ParseIP(strings.TrimSpace(ip)) == nil {
		return v, fmt.Errorf("refusing to look up malformed IP %q", ip)
	}
	if !c.breaker.allow() {
		return v, errCircuitOpen
	}
	if !c.bucket.take() {
		return v, errRateLimited
	}

	base := c.baseURL
	if base == "" {
		base = apiURLFree
		if c.apiKey != "" {
			base = apiURLPro
		}
	}
	endpoint := base + url.PathEscape(strings.TrimSpace(ip)) +
		"?fields=status,message,country,city,isp,org,as,proxy,hosting,query"
	if c.apiKey != "" {
		endpoint += "&key=" + url.QueryEscape(c.apiKey)
	}

	reqCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return v, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.breaker.fail()
		return v, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		// X-Ttl is seconds until the provider's window resets. Drain our own
		// bucket for that long rather than discovering the limit again.
		wait := time.Minute
		if ttl, e := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Ttl"))); e == nil && ttl > 0 {
			wait = time.Duration(ttl) * time.Second
		}
		c.bucket.drain(wait)
		return v, errRateLimited
	}
	if resp.StatusCode != http.StatusOK {
		c.breaker.fail()
		return v, fmt.Errorf("ip-api returned HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if err != nil {
		c.breaker.fail()
		return v, err
	}
	var r ipAPIResponse
	if err := json.Unmarshal(body, &r); err != nil {
		c.breaker.fail()
		return v, err
	}
	if r.Status != "success" {
		// A well-formed "fail" (e.g. reserved range) is the provider working
		// correctly, so it must not count against the breaker.
		return v, fmt.Errorf("ip-api status %q: %s", r.Status, r.Message)
	}
	c.breaker.success()

	// Nearly out of budget for this window: stop before the provider says no.
	if rl, e := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Rl"))); e == nil && rl <= 1 {
		if ttl, e2 := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Ttl"))); e2 == nil && ttl > 0 {
			c.bucket.drain(time.Duration(ttl) * time.Second)
		}
	}

	v.Source = SourceAPI
	v.IsProxy = r.Proxy
	v.IsHosting = r.Hosting
	v.ASNOrg = strings.TrimSpace(r.Org)
	if v.ASNOrg == "" {
		v.ASNOrg = strings.TrimSpace(r.ISP)
	}
	if n := parseASNumber(r.AS); n != 0 {
		v.ASN = n
	}

	switch {
	case r.Proxy:
		v.Status = StatusProxy
	case matchVPNProvider(r.ISP, r.Org) != "":
		v.Status = StatusVPN
	case r.Hosting:
		v.Status = StatusHosting
	default:
		v.Status = StatusClean
	}
	return v, nil
}

// parseASNumber pulls 15169 out of "AS15169 Google LLC".
func parseASNumber(as string) uint {
	s := strings.TrimSpace(as)
	if !strings.HasPrefix(strings.ToUpper(s), "AS") {
		return 0
	}
	s = s[2:]
	if i := strings.IndexByte(s, ' '); i >= 0 {
		s = s[:i]
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0
	}
	return uint(n)
}

var (
	errRateLimited = fmt.Errorf("ipintel: local rate budget exhausted")
	errCircuitOpen = fmt.Errorf("ipintel: provider circuit open")
)

// token bucket

type tokenBucket struct {
	mu       sync.Mutex
	capacity int
	tokens   float64
	window   time.Duration
	last     time.Time
	blocked  time.Time
}

func newTokenBucket(capacity int, window time.Duration) *tokenBucket {
	if capacity < 1 {
		capacity = 1
	}
	return &tokenBucket{
		capacity: capacity,
		tokens:   float64(capacity),
		window:   window,
		last:     time.Now(),
	}
}

func (b *tokenBucket) refillLocked(now time.Time) {
	if now.After(b.last) {
		perSec := float64(b.capacity) / b.window.Seconds()
		b.tokens += now.Sub(b.last).Seconds() * perSec
		if b.tokens > float64(b.capacity) {
			b.tokens = float64(b.capacity)
		}
		b.last = now
	}
}

func (b *tokenBucket) take() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if now.Before(b.blocked) {
		return false
	}
	b.refillLocked(now)
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

func (b *tokenBucket) available() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if now.Before(b.blocked) {
		return 0
	}
	b.refillLocked(now)
	return b.tokens
}

// drain blocks all spend for d, used when the provider tells us to back off.
func (b *tokenBucket) drain(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.tokens = 0
	if until := time.Now().Add(d); until.After(b.blocked) {
		b.blocked = until
	}
}

// circuit breaker

type circuitBreaker struct {
	mu           sync.Mutex
	threshold    int
	cooldown     time.Duration
	consecFails  int
	openUntil    time.Time
	halfOpenSent bool
}

func newCircuitBreaker(threshold int, cooldown time.Duration) *circuitBreaker {
	if threshold < 1 {
		threshold = 1
	}
	return &circuitBreaker{threshold: threshold, cooldown: cooldown}
}

// allow permits a call. Once the cooldown lapses a single probe is admitted
// (half-open); if it fails the circuit re-opens for another cooldown.
func (b *circuitBreaker) allow() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.openUntil.IsZero() || time.Now().After(b.openUntil) {
		if !b.openUntil.IsZero() {
			if b.halfOpenSent {
				return false
			}
			b.halfOpenSent = true
		}
		return true
	}
	return false
}

func (b *circuitBreaker) fail() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.consecFails++
	if b.consecFails >= b.threshold {
		b.openUntil = time.Now().Add(b.cooldown)
		b.halfOpenSent = false
	}
}

func (b *circuitBreaker) success() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.consecFails = 0
	b.openUntil = time.Time{}
	b.halfOpenSent = false
}

func (b *circuitBreaker) open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !b.openUntil.IsZero() && time.Now().Before(b.openUntil)
}

// env helpers

func intEnv(key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && v > 0 {
		return v
	}
	return def
}

func durationEnv(key string, def time.Duration) time.Duration {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key))); err == nil && v > 0 {
		return time.Duration(v) * time.Millisecond
	}
	return def
}

func boolEnv(key string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	return def
}
