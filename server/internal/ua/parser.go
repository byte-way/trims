// Package ua provides user-agent parsing shared between the API server and
// analytics consumer.
//
// Performance: ParseFull is called once per click in every analytics batch.
// At 100 clicks/batch x 4 workers, that is 400 calls/batch. Each call does
// ~30 strings.Contains checks on the lowercased UA string. To avoid this CPU
// cost on repeated UAs (the same browser version appears in millions of
// requests), ParseFull results are cached in a process-level LRU cache.
//
// Cache design:
//   - 8 192 entries (covers the long tail of UA strings in production traffic)
//   - No TTL: UA strings are immutable, the same string always produces the
//     same result. Entries are evicted only when the cache is full (LRU).
//   - Sharded into 16 buckets to reduce lock contention under concurrent
//     analytics workers.
//   - UA strings are capped at 512 bytes before lookup/storage to prevent
//     memory exhaustion from maliciously long UAs.
package ua

import (
	"container/list"
	"strings"
	"sync"
)

// Result type

// Result holds parsed user-agent components.
type Result struct {
	DeviceType     string
	DeviceName     string
	Browser        string
	BrowserVersion string
	OS             string
	OSVersion      string
	IsBot          bool // true for known crawlers, scrapers, and headless browsers
}

// Process-level sharded LRU cache

const (
	uaCacheShards   = 16
	uaCacheTotalCap = 8192
	uaCachePerShard = uaCacheTotalCap / uaCacheShards // 512 per shard
	uaMaxInputBytes = 512                             // truncate longer UAs before parsing
)

type uaCacheEntry struct {
	key    string
	result Result
}

type uaCacheShard struct {
	mu    sync.Mutex
	items map[string]*list.Element
	order *list.List
}

type shardedUACache struct {
	shards [uaCacheShards]uaCacheShard
}

func newShardedUACache() *shardedUACache {
	c := &shardedUACache{}
	for i := range c.shards {
		c.shards[i].items = make(map[string]*list.Element, uaCachePerShard)
		c.shards[i].order = list.New()
	}
	return c
}

func (c *shardedUACache) shard(key string) *uaCacheShard {
	if len(key) == 0 {
		return &c.shards[0]
	}
	// Use the last byte of the key as the shard selector.
	// UA strings end with version numbers which vary widely, giving good
	// distribution without hashing the entire string.
	return &c.shards[int(key[len(key)-1])%uaCacheShards]
}

func (c *shardedUACache) get(key string) (Result, bool) {
	s := c.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	el, ok := s.items[key]
	if !ok {
		return Result{}, false
	}
	s.order.MoveToFront(el)
	return el.Value.(*uaCacheEntry).result, true
}

func (c *shardedUACache) set(key string, r Result) {
	s := c.shard(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		s.order.MoveToFront(el)
		el.Value.(*uaCacheEntry).result = r
		return
	}
	// Evict LRU entry if at capacity.
	if len(s.items) >= uaCachePerShard {
		back := s.order.Back()
		if back != nil {
			entry := back.Value.(*uaCacheEntry)
			delete(s.items, entry.key)
			s.order.Remove(back)
		}
	}
	el := s.order.PushFront(&uaCacheEntry{key: key, result: r})
	s.items[key] = el
}

// globalUACache is the process-level cache shared by all callers.
var globalUACache = newShardedUACache()

// Parse returns device type, browser, and OS from a user-agent string.
// Results are cached; repeated calls with the same UA string are O(1).
func Parse(uaStr string) (device, browser, osType string) {
	r := ParseFull(uaStr)
	return r.DeviceType, r.Browser, r.OS
}

// ParseFull returns the full parsed result from a user-agent string.
// Results are cached in a process-level LRU cache to avoid repeated string
// scanning on the analytics hot path.
func ParseFull(uaStr string) Result {
	// Cap input length to prevent memory exhaustion from maliciously long UAs.
	if len(uaStr) > uaMaxInputBytes {
		uaStr = uaStr[:uaMaxInputBytes]
	}

	// Cache lookup: O(1) for repeated UAs.
	if r, ok := globalUACache.get(uaStr); ok {
		return r
	}

	r := parseFull(uaStr)
	globalUACache.set(uaStr, r)
	return r
}

// IsBot returns true if the UA string matches known bot/crawler signatures.
// This is a fast path used by the redirect handler before full parsing.
func IsBot(uaStr string) bool {
	if uaStr == "" {
		return true // no UA is treated as bot
	}
	lower := strings.ToLower(uaStr)
	for _, sig := range botSignatures {
		if strings.Contains(lower, sig) {
			return true
		}
	}
	return false
}

// botSignatures is the canonical list of bot UA substrings.
// Kept as a package-level slice so it is allocated once and shared.
var botSignatures = []string{
	"bot", "crawler", "spider", "scraper", "headless", "phantom",
	"python-requests", "python-urllib", "go-http-client", "java/",
	"curl/", "wget/", "libwww", "httpclient", "okhttp",
	"googlebot", "bingbot", "yandexbot", "duckduckbot",
	"facebookexternalhit", "twitterbot", "linkedinbot",
	"slurp", "ia_archiver", "archive.org_bot",
	"semrushbot", "ahrefsbot", "mj12bot", "dotbot",
	"petalbot", "bytespider", "gptbot", "claudebot",
}

// Core parser (no caching)

func parseFull(uaStr string) Result {
	lower := strings.ToLower(uaStr)
	var r Result

	// Bot detection first, if it's a bot, skip expensive device/browser/OS
	// parsing since that data is not useful for bot traffic.
	for _, sig := range botSignatures {
		if strings.Contains(lower, sig) {
			r.IsBot = true
			r.DeviceType = "bot"
			r.DeviceName = "Bot"
			r.Browser = "Bot"
			r.OS = "Other"
			return r
		}
	}

	// Device type & name
	switch {
	case strings.Contains(lower, "iphone"):
		r.DeviceType = "mobile"
		r.DeviceName = "iPhone"
	case strings.Contains(lower, "ipad"):
		r.DeviceType = "tablet"
		r.DeviceName = "iPad"
	case strings.Contains(lower, "sm-") || strings.Contains(lower, "samsung"):
		r.DeviceType = "mobile"
		r.DeviceName = extractModel(uaStr, "SM-")
		if r.DeviceName == "" {
			r.DeviceName = "Samsung"
		} else {
			r.DeviceName = "Samsung " + r.DeviceName
		}
	case strings.Contains(lower, "pixel"):
		r.DeviceType = "mobile"
		r.DeviceName = extractModel(uaStr, "Pixel")
		if r.DeviceName == "" {
			r.DeviceName = "Google Pixel"
		} else {
			r.DeviceName = "Pixel " + r.DeviceName
		}
	case strings.Contains(lower, "oneplus"):
		r.DeviceType = "mobile"
		r.DeviceName = extractModel(uaStr, "OnePlus")
		if r.DeviceName == "" {
			r.DeviceName = "OnePlus"
		} else {
			r.DeviceName = "OnePlus " + r.DeviceName
		}
	case strings.Contains(lower, "xiaomi") || strings.Contains(lower, "redmi") || strings.Contains(lower, "poco"):
		r.DeviceType = "mobile"
		if strings.Contains(lower, "redmi") {
			r.DeviceName = "Redmi " + extractModel(uaStr, "Redmi")
		} else if strings.Contains(lower, "poco") {
			r.DeviceName = "POCO " + extractModel(uaStr, "POCO")
		} else {
			r.DeviceName = "Xiaomi"
		}
	case strings.Contains(lower, "huawei"):
		r.DeviceType = "mobile"
		r.DeviceName = "Huawei " + extractModel(uaStr, "HUAWEI")
	case strings.Contains(lower, "xperia") || strings.Contains(lower, "sony"):
		r.DeviceType = "mobile"
		r.DeviceName = "Sony Xperia"
	case strings.Contains(lower, "nothing"):
		r.DeviceType = "mobile"
		r.DeviceName = "Nothing Phone"
	case strings.Contains(lower, "oppo"):
		r.DeviceType = "mobile"
		r.DeviceName = "OPPO"
	case strings.Contains(lower, "vivo"):
		r.DeviceType = "mobile"
		r.DeviceName = "Vivo"
	case strings.Contains(lower, "mobile") || strings.Contains(lower, "android"):
		r.DeviceType = "mobile"
		r.DeviceName = extractAndroidDevice(uaStr)
	case strings.Contains(lower, "tablet"):
		r.DeviceType = "tablet"
		r.DeviceName = "Tablet"
	case strings.Contains(lower, "macintosh"):
		r.DeviceType = "desktop"
		r.DeviceName = "Mac"
	case strings.Contains(lower, "windows"):
		r.DeviceType = "desktop"
		r.DeviceName = "Windows PC"
	case strings.Contains(lower, "linux"):
		r.DeviceType = "desktop"
		r.DeviceName = "Linux PC"
	default:
		r.DeviceType = "desktop"
		r.DeviceName = "Unknown"
	}

	// Browser + version
	// Order matters: iOS browsers (CriOS, FxiOS, EdgiOS) must be checked
	// before generic Safari/Chrome since they all include "Safari/" in their UA.
	switch {
	case strings.Contains(lower, "edg/") || strings.Contains(lower, "edga/") || strings.Contains(lower, "edgios/"):
		r.Browser = "Edge"
		r.BrowserVersion = extractVersion(uaStr, "Edg/")
		if r.BrowserVersion == "" {
			r.BrowserVersion = extractVersion(uaStr, "EdgA/")
		}
		if r.BrowserVersion == "" {
			r.BrowserVersion = extractVersion(uaStr, "EdgiOS/")
		}
	case strings.Contains(lower, "crios/"):
		r.Browser = "Chrome"
		r.BrowserVersion = extractVersion(uaStr, "CriOS/")
	case strings.Contains(lower, "fxios/"):
		r.Browser = "Firefox"
		r.BrowserVersion = extractVersion(uaStr, "FxiOS/")
	case strings.Contains(lower, "opr/") || strings.Contains(lower, "opera"):
		r.Browser = "Opera"
		r.BrowserVersion = extractVersion(uaStr, "OPR/")
	case strings.Contains(lower, "samsungbrowser/"):
		r.Browser = "Samsung Internet"
		r.BrowserVersion = extractVersion(uaStr, "SamsungBrowser/")
	case strings.Contains(lower, "duckduckgo/"):
		r.Browser = "DuckDuckGo"
		r.BrowserVersion = extractVersion(uaStr, "DuckDuckGo/")
	case strings.Contains(lower, "vivaldi/"):
		r.Browser = "Vivaldi"
		r.BrowserVersion = extractVersion(uaStr, "Vivaldi/")
	case strings.Contains(lower, "yabrowser/"):
		r.Browser = "Yandex Browser"
		r.BrowserVersion = extractVersion(uaStr, "YaBrowser/")
	case strings.Contains(lower, "brave/"):
		r.Browser = "Brave"
		r.BrowserVersion = extractVersion(uaStr, "Brave/")
	case strings.Contains(lower, "chrome/") && !strings.Contains(lower, "edg"):
		r.Browser = "Chrome"
		r.BrowserVersion = extractVersion(uaStr, "Chrome/")
	case strings.Contains(lower, "firefox/"):
		r.Browser = "Firefox"
		r.BrowserVersion = extractVersion(uaStr, "Firefox/")
	case strings.Contains(lower, "safari/") && !strings.Contains(lower, "chrome"):
		r.Browser = "Safari"
		r.BrowserVersion = extractVersion(uaStr, "Version/")
	default:
		r.Browser = "Other"
	}

	// OS + version
	switch {
	case strings.Contains(lower, "windows nt"):
		r.OS = "Windows"
		ntVer := extractBetween(uaStr, "Windows NT ", ";")
		if ntVer == "" {
			ntVer = extractBetween(uaStr, "Windows NT ", ")")
		}
		switch ntVer {
		case "10.0":
			r.OSVersion = "10/11"
		case "6.3":
			r.OSVersion = "8.1"
		case "6.2":
			r.OSVersion = "8"
		case "6.1":
			r.OSVersion = "7"
		default:
			r.OSVersion = ntVer
		}
	case strings.Contains(lower, "mac os x"):
		r.OS = "macOS"
		v := extractBetween(uaStr, "Mac OS X ", ")")
		if i := strings.IndexByte(v, ';'); i > 0 {
			v = v[:i]
		}
		r.OSVersion = strings.ReplaceAll(v, "_", ".")
	case strings.Contains(lower, "android"):
		r.OS = "Android"
		r.OSVersion = extractVersion(uaStr, "Android ")
		if i := strings.IndexByte(r.OSVersion, ';'); i > 0 {
			r.OSVersion = r.OSVersion[:i]
		}
	case strings.Contains(lower, "iphone os") || strings.Contains(lower, "cpu os"):
		r.OS = "iOS"
		v := extractBetween(uaStr, "OS ", " like")
		r.OSVersion = strings.ReplaceAll(v, "_", ".")
	case strings.Contains(lower, "linux"):
		r.OS = "Linux"
	default:
		r.OS = "Other"
	}

	return r
}

// String extraction helpers

func extractVersion(uaStr, token string) string {
	i := strings.Index(uaStr, token)
	if i < 0 {
		return ""
	}
	s := uaStr[i+len(token):]
	for j := 0; j < len(s); j++ {
		c := s[j]
		if c != '.' && (c < '0' || c > '9') {
			return s[:j]
		}
	}
	return s
}

func extractBetween(uaStr, start, end string) string {
	i := strings.Index(uaStr, start)
	if i < 0 {
		return ""
	}
	s := uaStr[i+len(start):]
	j := strings.Index(s, end)
	if j < 0 {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(s[:j])
}

func extractModel(uaStr, token string) string {
	i := strings.Index(uaStr, token)
	if i < 0 {
		// The case-insensitive search must run on a string with the same byte
		// offsets as uaStr, because i is used to slice uaStr below.
		// strings.ToLower can change the length (U+023A is two bytes and
		// lower-cases to the three-byte U+2C65), which would push the index past
		// the end of uaStr and panic in the click workers. asciiLower only folds
		// A-Z and keeps every offset; the tokens are ASCII.
		i = strings.Index(asciiLower(uaStr), asciiLower(token))
		if i < 0 {
			return ""
		}
	}
	s := uaStr[i+len(token):]
	s = strings.TrimLeft(s, " ")
	for j := 0; j < len(s); j++ {
		if s[j] == ';' || s[j] == ')' || s[j] == '/' || s[j] == ',' {
			return strings.TrimSpace(s[:j])
		}
	}
	if len(s) > 30 {
		return strings.TrimSpace(s[:30])
	}
	return strings.TrimSpace(s)
}

// asciiLower lower-cases A-Z only, so the result has exactly the byte length and
// offsets of s.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func extractAndroidDevice(uaStr string) string {
	i := strings.Index(uaStr, "; ")
	if i < 0 {
		return "Android Device"
	}
	s := uaStr[i+2:]
	if j := strings.Index(s, "; "); j > 0 && j < 10 {
		s = s[j+2:]
	}
	if j := strings.Index(s, " Build"); j > 0 {
		model := strings.TrimSpace(s[:j])
		if len(model) > 40 {
			model = model[:40]
		}
		return model
	}
	return "Android Device"
}
