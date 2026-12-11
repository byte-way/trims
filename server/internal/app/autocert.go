package app

// Automated TLS for custom domains via Let's Encrypt (ACME) using Go's
// autocert. When AUTOCERT_ENABLED=true the app terminates HTTPS itself and
// issues/renews certificates on demand, but only for hosts it recognises:
// the platform's own host(s) plus any custom domain that is verified in the
// database. Everything else is refused, which prevents attackers from making
// the server request certs for arbitrary domains.
//
// Deployment note: in this mode the Go app owns ports 80 (acme HTTP-01 +
// HTTPS redirect) and 443 (TLS). Put nothing else on those ports (i.e. stop
// nginx, or keep nginx only as a stream passthrough). It's off by default so
// the existing nginx-fronted deployment is unaffected until you cut over.

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"go.uber.org/zap"
	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"github.com/byte-way/trims/server/internal/db"
)

func autocertEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("AUTOCERT_ENABLED")))
	return v == "1" || v == "true" || v == "yes"
}

// autocertBaseHosts returns the always-allowed hosts derived from BASE_URL and
// FRONTEND_URL (plus their "www." variants), so the platform's own domains can
// always obtain a certificate even before any custom domain exists.
func autocertBaseHosts() map[string]struct{} {
	hosts := map[string]struct{}{}
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		if !strings.Contains(raw, "://") {
			raw = "https://" + raw
		}
		if u, err := url.Parse(raw); err == nil {
			h := strings.ToLower(u.Hostname())
			if h != "" && h != "localhost" {
				hosts[h] = struct{}{}
				hosts["www."+h] = struct{}{}
			}
		}
	}
	add(cfg.BaseURL)
	add(os.Getenv("FRONTEND_URL"))
	// AUTOCERT_EXTRA_HOSTS: optional comma-separated allowlist of extra hosts.
	for _, extra := range strings.Split(os.Getenv("AUTOCERT_EXTRA_HOSTS"), ",") {
		add(extra)
	}
	return hosts
}

// isPlatformDomain reports whether host belongs to the platform: an IP address,
// or a name equal to, under, or above one of the platform's own hosts
// (autocertBaseHosts) or the custom-domain CNAME target. Such names usually
// resolve to our origin, so "points to us" proves nothing about who controls
// them, and no workspace may claim one as a custom domain.
func isPlatformDomain(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return true
	}
	platform := autocertBaseHosts()
	if t := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(getEnv("CUSTOM_DOMAIN_CNAME_TARGET", "cname.trims.app")), ".")); t != "" {
		platform[t] = struct{}{}
	}
	for p := range platform {
		p = strings.TrimPrefix(p, "www.")
		if host == p || strings.HasSuffix(host, "."+p) || strings.HasSuffix(p, "."+host) {
			return true
		}
	}
	return false
}

// newAutocertManager builds the ACME manager, or returns nil when disabled.
func newAutocertManager() *autocert.Manager {
	if !autocertEnabled() {
		return nil
	}
	cacheDir := strings.TrimSpace(os.Getenv("AUTOCERT_CACHE_DIR"))
	if cacheDir == "" {
		cacheDir = "autocert-cache"
	}
	if err := os.MkdirAll(cacheDir, 0700); err != nil {
		logger.Error("autocert: failed to create cache dir", zap.String("dir", cacheDir), zap.Error(err))
	}
	base := autocertBaseHosts()

	m := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(cacheDir),
		Email:  strings.TrimSpace(os.Getenv("AUTOCERT_EMAIL")),
		HostPolicy: func(ctx context.Context, host string) error {
			host = strings.ToLower(strings.TrimSpace(host))
			if host == "" {
				return fmt.Errorf("acme/autocert: empty host")
			}
			if _, ok := base[host]; ok {
				return nil
			}
			// Allow only custom domains that are verified in the DB.
			if db.Pool != nil {
				var n int
				if err := db.Pool.QueryRow(ctx,
					`SELECT COUNT(*) FROM domains WHERE lower(domain) = $1 AND verified = true AND deleted_at IS NULL`,
					host).Scan(&n); err == nil && n > 0 {
					return nil
				}
			}
			return fmt.Errorf("acme/autocert: host %q is not a verified domain", host)
		},
	}
	logger.Info("autocert enabled", zap.Int("base_hosts", len(base)), zap.String("cache", cacheDir))
	return m
}

// autocertTLSConfig returns a TLS config wired to the manager, retaining the
// acme alpn protocol needed for tls-alpn-01 challenges.
func autocertTLSConfig(m *autocert.Manager) *tls.Config {
	c := m.TLSConfig()
	c.MinVersion = tls.VersionTLS12
	// Ensure both the ACME challenge proto and normal HTTP protos are present.
	c.NextProtos = []string{"h2", "http/1.1", acme.ALPNProto}
	return c
}
