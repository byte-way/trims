// Package urlintel decides whether a destination URL is known-malicious, using
// blocklists held on this host.
//
// Configuration (both optional; an unset path means that category is not
// checked):
//
//	URLINTEL_MALWARE_DOMAINS_FILE   malware distribution domains
//	URLINTEL_PHISHING_DOMAINS_FILE  phishing domains
//
// Files are plain text, one host per line, and are refreshed out of band by
// scripts/refresh-urlintel.sh on a timer. Reload() picks up new contents without
// a restart.
package urlintel

import (
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// Category names surfaced to the rest of the app. These end up in
// links.malicious_reason and on the warning interstitial, so they are written to
// be read by a human, not just matched by code.
const (
	CategoryMalware  = "MALWARE_BLOCKLIST"
	CategoryPhishing = "PHISHING_BLOCKLIST"
)

// Verdict is the outcome of a check.
//
// Blocked=false does not mean "safe": it means "not on any list we hold". The
// distinction matters because these lists are reactive, and treating absence as
// proof of safety is how you end up confidently serving a brand-new phishing page.
type Verdict struct {
	Blocked    bool
	Categories []string
	// MatchedHost is the listed host that produced the match, which may be a
	// parent of the URL's host. Recorded so an operator disputing a block can see
	// exactly which entry fired.
	MatchedHost string
}

// Classifier holds the loaded lists. Safe for concurrent use.
type Classifier struct {
	log *zap.Logger

	mu       sync.RWMutex
	malware  *domainSet
	phishing *domainSet
	loadedAt time.Time

	checks atomic.Uint64
	blocks atomic.Uint64
}

var (
	defaultOnce       sync.Once
	defaultClassifier *Classifier
)

// Default returns the process-wide classifier, loading lists on first use.
func Default() *Classifier {
	defaultOnce.Do(func() {
		defaultClassifier = New(zap.L())
	})
	return defaultClassifier
}

// New builds a classifier and loads whatever lists are configured.
func New(log *zap.Logger) *Classifier {
	if log == nil {
		log = zap.NewNop()
	}
	c := &Classifier{log: log}
	c.Reload()
	return c
}

// Reload re-reads the configured files.
//
// A file that fails to load leaves the previous set in place rather than clearing
// it. That is deliberate: a truncated download or a transient read error must
// never turn the blocklist into an empty set, because the failure mode is
// invisible: everything just starts being allowed.
func (c *Classifier) Reload() {
	load := func(env string, current *domainSet, kind string) *domainSet {
		path := strings.TrimSpace(os.Getenv(env))
		if path == "" {
			return current
		}
		set, err := loadDomainSet(path)
		if err != nil {
			c.log.Error("urlintel: failed to load blocklist; keeping previous",
				zap.String("kind", kind), zap.String("path", path),
				zap.Int("previous_entries", current.Len()), zap.Error(err))
			return current
		}
		c.log.Info("urlintel: blocklist loaded",
			zap.String("kind", kind), zap.String("path", path), zap.Int("domains", set.Len()))
		return set
	}

	c.mu.RLock()
	curMalware, curPhishing := c.malware, c.phishing
	c.mu.RUnlock()

	malware := load("URLINTEL_MALWARE_DOMAINS_FILE", curMalware, "malware")
	phishing := load("URLINTEL_PHISHING_DOMAINS_FILE", curPhishing, "phishing")

	c.mu.Lock()
	c.malware, c.phishing, c.loadedAt = malware, phishing, time.Now()
	c.mu.Unlock()
}

// Enabled reports whether any list is loaded. When false, Check always allows,
// and callers should treat the feature as off rather than as "everything is clean".
func (c *Classifier) Enabled() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.malware.loaded() || c.phishing.loaded()
}

// Check classifies a URL against the loaded lists.
//
// Cost is a hash lookup per parent label, so this is safe to call synchronously on
// the redirect path, which is the main practical gain over an API: the per-click
// re-check becomes a real check rather than one that only works when a cache
// happens to be warm.
func (c *Classifier) Check(rawURL string) Verdict {
	if c == nil {
		return Verdict{}
	}
	host := HostOf(rawURL)
	if host == "" {
		return Verdict{}
	}

	c.mu.RLock()
	malware, phishing := c.malware, c.phishing
	c.mu.RUnlock()

	if !malware.loaded() && !phishing.loaded() {
		return Verdict{}
	}
	c.checks.Add(1)

	v := Verdict{}
	if matched, ok := malware.contains(host); ok {
		v.Blocked = true
		v.Categories = append(v.Categories, CategoryMalware)
		v.MatchedHost = matched
	}
	if matched, ok := phishing.contains(host); ok {
		v.Blocked = true
		v.Categories = append(v.Categories, CategoryPhishing)
		if v.MatchedHost == "" {
			v.MatchedHost = matched
		}
	}
	if v.Blocked {
		c.blocks.Add(1)
	}
	return v
}

// Stats exposes counters for the admin diagnostics endpoint. Reporting entry
// counts is what makes "the toggle is on but nothing is loaded" visible, which is
// exactly the state this package was written to end.
func (c *Classifier) Stats() map[string]any {
	if c == nil {
		return map[string]any{"enabled": false}
	}
	c.mu.RLock()
	malware, phishing, loadedAt := c.malware, c.phishing, c.loadedAt
	c.mu.RUnlock()

	out := map[string]any{
		"enabled":          malware.loaded() || phishing.loaded(),
		"malware_domains":  malware.Len(),
		"phishing_domains": phishing.Len(),
		"checks":           c.checks.Load(),
		"blocks":           c.blocks.Load(),
	}
	if !loadedAt.IsZero() {
		out["loaded_at"] = loadedAt.UTC().Format(time.RFC3339)
		out["age_seconds"] = int(time.Since(loadedAt).Seconds())
	}
	return out
}

// HostOf extracts the comparable hostname from a URL.
//
// Tolerates input without a scheme, because destinations reach us from user input
// and a bare "evil.com/path" should still be checked rather than skipped.
func HostOf(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u == nil {
		return ""
	}
	return normalizeHost(u.Hostname())
}

// StartRefresher re-reads the lists on an interval, so a file replaced on disk by
// the download timer takes effect without a restart.
//
// The interval only re-READS local files; it never fetches anything. Downloading is
// the timer's job, which keeps network failure out of the serving process.
func (c *Classifier) StartRefresher(every time.Duration) {
	if c == nil || every <= 0 {
		return
	}
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for range t.C {
			c.Reload()
		}
	}()
}
