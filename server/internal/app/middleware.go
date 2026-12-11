package app

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/observability"
	"go.uber.org/zap"
)

// Middleware

func isOriginAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	origin = strings.TrimSpace(origin)
	if !isValidCORSOrigin(origin) {
		return false
	}

	// Check against explicitly configured origins
	for _, allowed := range cfg.CORSOrigins {
		if allowed == origin {
			return true
		}
	}

	// Only allow localhost in development if no CORS origins are explicitly configured
	if cfg.Env == "development" && len(cfg.CORSOrigins) == 0 {
		parsedOrigin, err := url.Parse(origin)
		if err == nil {
			host := parsedOrigin.Hostname()
			if host == "localhost" || host == "127.0.0.1" {
				return true
			}
		}
	}

	return false
}

func ipBlacklistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clientIP := getClientIP(r)
		if isIPInCIDRs(clientIP, cfg.IPBlacklistCIDRs) {
			logger.Warn("blocked blacklisted client IP", zap.String("ip", clientIP), zap.String("path", r.URL.Path))
			errorResponse(w, "Request blocked", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func botDetectionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cfg.EnableBotDetection || r.Method == http.MethodOptions || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		if !analytics.IsBotUA(r.UserAgent()) {
			next.ServeHTTP(w, r)
			return
		}
		if botLimiter != nil {
			redisLimit := int(math.Ceil(float64(botLimiter.r)*60)) + botLimiter.burst
			if ok, retryAfter := distributedAllow("bot", requestRateLimitKey(r), redisLimit, time.Minute); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				errorResponse(w, "Bot-like traffic throttled", http.StatusTooManyRequests)
				return
			}
		}
		if botLimiter != nil && !botLimiter.getLimiter(requestRateLimitKey(r)).Allow() {
			logger.Warn("bot request throttled",
				zap.String("path", r.URL.Path),
				zap.String("ip", getClientIP(r)),
				zap.String("userAgent", r.UserAgent()))
			w.Header().Set("Retry-After", "60")
			errorResponse(w, "Automated traffic throttled", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requestRateLimitKey derives the rate-limit subject for a request.
//
// This must depend only on values the client cannot freely rotate. Mixing in
// requestFingerprint() (User-Agent, Accept-Language, Accept, Sec-Fetch-Site and
// a client-held cookie) would give an attacker a fresh bucket for every varied
// header, defeating per-IP limiting on login, registration, password reset and
// the shortener.
//
// The IP is still hashed so we don't hold raw addresses in limiter keys or
// Redis. requestFingerprint remains in use for anonymous-quota accounting,
// where rotation only costs the attacker their own quota.
func requestRateLimitKey(r *http.Request) string {
	return hashValues(getClientIP(r))
}

// metricsAuthMiddleware restricts /metrics to the local Prometheus scraper or a
// platform operator. A valid JWT alone is not enough: the session must belong
// to an account with a platform_role, or every signed-up user could scrape
// platform-wide traffic, error-rate and rate-limit counters.
func metricsAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A scraper may authenticate with METRICS_TOKEN (constant-time compare).
		if want := strings.TrimSpace(os.Getenv("METRICS_TOKEN")); want != "" {
			got := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			if got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1 {
				next.ServeHTTP(w, r)
				return
			}
		}
		// A scraper on this host may connect directly. "Loopback RemoteAddr" alone is
		// not that test: Caddy proxies every public request from 127.0.0.1, so it
		// would make /metrics public. A direct local call carries no proxy headers
		// and addresses the listener itself.
		if isDirectLocalRequest(r) {
			next.ServeHTTP(w, r)
			return
		}

		// Otherwise require a valid JWT (same check as RequireAuth)
		cookie, err := r.Cookie("auth_token")
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		claims, err := auth.ParseAccessToken(cookie.Value)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// All of RequireAuth's revocation checks, not only token_version, so a
		// signed-out device's token stops reading /metrics at once.
		if live, err := auth.SessionStillValid(r.Context(), claims); err != nil || !live {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Metrics are operator-only. Without a DB we cannot establish the role,
		// so we deny rather than assume.
		if db.Pool == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var rolePtr *string
		var totpOn bool
		if err := db.Pool.QueryRow(r.Context(),
			`SELECT platform_role, COALESCE(totp_enabled,false) FROM users WHERE id = $1`, claims.Subject).Scan(&rolePtr, &totpOn); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// Same bar as the operator console: a role and 2FA.
		if rolePtr == nil || strings.TrimSpace(*rolePtr) == "" || !totpOn {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// isDirectLocalRequest reports whether r came straight from a process on this
// host to the listener, not through the local reverse proxy: loopback peer, a
// loopback Host, and none of the headers a proxy adds.
func isDirectLocalRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return false
	}
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-IP", "Forwarded", "Via", "CF-Connecting-IP", "True-Client-IP"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	reqHost := r.Host
	if h, _, err := net.SplitHostPort(reqHost); err == nil {
		reqHost = h
	}
	reqHost = strings.Trim(strings.ToLower(reqHost), "[]")
	return reqHost == "localhost" || net.ParseIP(reqHost).IsLoopback()
}

// strictOriginMiddleware blocks API requests that come from unauthorized external origins.
// Same-origin requests (no Origin header) are allowed: browsers only send Origin on
// cross-origin requests, so absence of Origin means the request came from the same site.
func strictOriginMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Skip if strict origin checking is disabled
		if !cfg.StrictOriginCheck {
			next.ServeHTTP(w, r)
			return
		}

		// Only enforce on API routes
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}

		// Skip OPTIONS: handled by CORS middleware
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}

		origin := strings.TrimSpace(r.Header.Get("Origin"))

		// No Origin header = same-origin request (browser never sends Origin for same-origin).
		// Allow it through: this covers the password page, dashboard, etc.
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}

		// Cross-origin request: Origin header is present, validate it.
		if !isOriginAllowed(origin) {
			logger.Warn("blocked cross-origin API request from unauthorized origin",
				zap.String("origin", origin),
				zap.String("path", r.URL.Path),
				zap.String("ip", getClientIP(r)))
			errorResponse(w, "Unauthorized origin", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if cfg.TrustedProxy && isTrustedProxySource(r.RemoteAddr) {
		proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
		return proto == "https"
	}
	return false
}

func forceHTTPSMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Internal loopback endpoints (the edge's on-demand-TLS "ask" hook and
		// health/readiness probes) are called over plain HTTP from the same host
		// and must never be redirected to HTTPS.
		if strings.HasPrefix(r.URL.Path, "/internal/") {
			next.ServeHTTP(w, r)
			return
		}
		if !cfg.ForceHTTPS || isHTTPSRequest(r) {
			next.ServeHTTP(w, r)
			return
		}
		// Add CORS header before redirecting so browser doesn't block the redirect
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && isOriginAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
		}
		target := *r.URL
		target.Scheme = "https"
		target.Host = r.Host
		http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
	})
}

// isTrustedCSRFOrigin is the strict variant used to waive CSRF token validation.
//
// It only ever consults the Origin header. The Referer fallback used by
// isTrustedRequestOrigin is unsuitable here: Referer is routinely stripped by
// referrer policies, privacy tooling and proxies, and is far easier for a
// non-browser client to control, so treating it as proof of same-origin would
// widen the CSRF exemption well beyond browsers' actual guarantees. A request
// with no Origin header gets no exemption and must present a valid token.
func isTrustedCSRFOrigin(r *http.Request) bool {
	return originIsOurs(strings.TrimSpace(r.Header.Get("Origin")))
}

func originIsOurs(origin string) bool {
	if origin == "" {
		return false
	}
	if isOriginAllowed(origin) {
		return true
	}
	base, err := url.Parse(cfg.BaseURL)
	if err == nil && base.Scheme != "" && base.Host != "" {
		return origin == base.Scheme+"://"+base.Host
	}
	return false
}

// cookieShouldBeSecure reports whether cookies set on this response must carry
// the Secure attribute. Keying off the actual connection as well as the
// configured policy means a TLS-terminated request never receives a
// non-Secure cookie just because FORCE_HTTPS happens to be off.
func cookieShouldBeSecure(r *http.Request) bool {
	return cfg.ForceHTTPS || cfg.TLSEnabled || isHTTPSRequest(r)
}

func ensureCSRFCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(csrfCookieName); err == nil {
		return
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	http.SetCookie(w, &http.Cookie{
		Name:  csrfCookieName,
		Value: token,
		Path:  "/",
		// Readable by JS: the SPA has to echo it back in the
		// X-CSRF-Token header for the double-submit check.
		MaxAge:   24 * 60 * 60,
		HttpOnly: false,
		Secure:   cookieShouldBeSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !cfg.CSRFEnabled {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := r.Cookie("auth_token"); err == nil {
			ensureCSRFCookie(w, r)
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		default:
			next.ServeHTTP(w, r)
			return
		}
		if _, err := r.Cookie("auth_token"); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if isTrustedCSRFOrigin(r) {
			next.ServeHTTP(w, r)
			return
		}
		headerToken := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
		cookie, err := r.Cookie(csrfCookieName)
		if err == nil && cookie != nil && headerToken != "" && subtle.ConstantTimeCompare([]byte(headerToken), []byte(cookie.Value)) == 1 {
			next.ServeHTTP(w, r)
			return
		}
		errorResponse(w, "CSRF validation failed", http.StatusForbidden)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("X-XSS-Protection", "1; mode=block")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")

		// Default CSP: lock down resources while staying compatible with Vite build output.
		// Note: we keep 'unsafe-inline' for styles because the app uses inline style attributes.
		csp := strings.Join([]string{
			"default-src 'self'",
			"base-uri 'self'",
			"object-src 'none'",
			"frame-ancestors 'none'",
			"img-src 'self' data: https:",
			"font-src 'self' data:",
			"style-src 'self' 'unsafe-inline'",
			"script-src 'self'",
			"connect-src 'self' https:",
		}, "; ")
		// Dev: allow Vite HMR websocket + local API.
		if cfg.Env == "development" {
			csp = strings.Join([]string{
				"default-src 'self'",
				"base-uri 'self'",
				"object-src 'none'",
				"frame-ancestors 'none'",
				"img-src 'self' data: https:",
				"font-src 'self' data:",
				"style-src 'self' 'unsafe-inline'",
				"script-src 'self'",
				"connect-src 'self' https: ws: http://localhost:* http://127.0.0.1:*",
			}, "; ")
		}
		w.Header().Set("Content-Security-Policy", csp)
		if cfg.Env == "production" {
			w.Header().Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains; preload")
		}
		next.ServeHTTP(w, r)
	})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))

		// Public shared-dashboard payloads (/d/:id) are open, credential-free
		// data. They must be fetchable from any origin so white-label custom
		// domains (dashboards.customer.com) can load their analytics. We echo
		// a wildcard and never allow credentials for this path.
		if strings.HasPrefix(r.URL.Path, "/d/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			w.Header().Set("Access-Control-Max-Age", "86400")
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// Embed widgets (/api/embed/...) are the same shape: bearer-token auth,
		// aggregate-only data, embedded on arbitrary customer origins. They need
		// a wildcard so the Authorization header survives preflight, and must
		// never be granted credentials. Without this exemption the preflight for
		// the widget's Authorization header was rejected outright.
		if strings.HasPrefix(r.URL.Path, "/api/embed/") {
			w.Header().Set("Access-Control-Allow-Origin", "*")
			w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "86400")
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// Always set Vary header for proper caching
		w.Header().Add("Vary", "Origin")
		w.Header().Add("Vary", "Access-Control-Request-Method")
		w.Header().Add("Vary", "Access-Control-Request-Headers")

		if isOriginAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", strings.Join(cfg.CORSAllowedMethods, ", "))
			w.Header().Set("Access-Control-Allow-Headers", strings.Join(cfg.CORSAllowedHeaders, ", "))
			if cfg.CORSAllowCredentials {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}
			w.Header().Set("Access-Control-Max-Age", "86400")
			// X-Trims-Truncated lets the dashboard warn when an export hit its row cap.
			w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, X-Trims-Truncated, Content-Disposition")
		}

		if r.Method == http.MethodOptions {
			if origin != "" && !isOriginAllowed(origin) {
				logger.Warn("blocked CORS preflight from untrusted origin", zap.String("origin", origin))
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if reqMethod := strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")); reqMethod != "" && !methodAllowed(reqMethod) {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if reqHeaders := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers")); reqHeaders != "" {
				for _, header := range strings.Split(reqHeaders, ",") {
					if !headerAllowed(strings.TrimSpace(header)) {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				}
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// responseWriterWrapper wraps http.ResponseWriter to capture status and errors
type responseWriterWrapper struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	writeErr    error
}

func (rw *responseWriterWrapper) WriteHeader(code int) {
	if rw.wroteHeader {
		return
	}
	rw.status = code
	rw.wroteHeader = true
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriterWrapper) Write(b []byte) (int, error) {
	if !rw.wroteHeader {
		rw.WriteHeader(http.StatusOK)
	}
	n, err := rw.ResponseWriter.Write(b)
	if err != nil {
		rw.writeErr = err
	}
	return n, err
}

// Hijack lets the underlying connection be taken over (required for WebSocket
// upgrades). Without this passthrough, gorilla/websocket's Upgrade fails because
// the wrapped ResponseWriter doesn't satisfy http.Hijacker.
func (rw *responseWriterWrapper) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, fmt.Errorf("underlying ResponseWriter does not support hijacking")
}

// Flush forwards to the underlying writer when supported (SSE / streaming).
func (rw *responseWriterWrapper) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		wrapped := &responseWriterWrapper{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(wrapped, r)
		duration := time.Since(start)

		fields := []zap.Field{
			zap.String("method", r.Method),
			zap.String("path", r.URL.Path),
			zap.Int("status", wrapped.status),
			zap.Duration("duration", duration),
		}

		if wrapped.writeErr != nil {
			fields = append(fields, zap.Error(wrapped.writeErr))
			logger.Error("request completed with write error", fields...)
		} else {
			logger.Debug("request", fields...)
		}
		observability.IncHTTPRequest(r.Method, r.URL.Path, wrapped.status)
	})
}

func endpointRateScope(r *http.Request) string {
	path := strings.TrimPrefix(strings.TrimSpace(r.URL.Path), "/")
	if path == "" {
		return "root"
	}
	parts := strings.Split(path, "/")
	if len(parts) > 2 {
		parts = parts[:2]
	}
	return strings.Join(parts, "/")
}

// ctxKey is a private type for context keys defined in this package. A bare
// string key risks silent collisions with keys set by other packages and is
// flagged by go vet (SA1029).
type ctxKey string

const (
	requestIDCtxKey ctxKey = "request_id"
)

// requestIDMiddleware adds a unique request ID to each request for tracing.
//
// An inbound X-Request-ID is echoed for trace continuity, but it is sanitised
// first: it lands in response headers and logs, so unbounded caller-controlled
// content risks header injection and log forging.
func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := sanitizeRequestID(r.Header.Get("X-Request-ID"))
		if requestID == "" {
			requestID = fmt.Sprintf("%x", time.Now().UnixNano())[:16]
		}
		ctx := context.WithValue(r.Context(), requestIDCtxKey, requestID)
		w.Header().Set("X-Request-ID", requestID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// sanitizeRequestID keeps only safe identifier characters and caps the length.
func sanitizeRequestID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if len(raw) > 64 {
		raw = raw[:64]
	}
	var b strings.Builder
	for _, c := range raw {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.':
			b.WriteRune(c)
		}
	}
	return b.String()
}

// Request body ceilings. defaultMaxBodyBytes covers JSON APIs; the upload routes
// need more because they receive multipart file data.
const (
	defaultMaxBodyBytes = 1 << 20  // 1 MB
	uploadMaxBodyBytes  = 4 << 20  // 4 MB: workspace logo / favicon / avatar
	csvImportMaxBytes   = 32 << 20 // 32 MB: matches csvImportHandler's parser
)

// csvImportTimeout bounds the bulk-import transaction. db.WithTimeout's short
// per-statement deadline is too short for a multi-thousand-row insert loop.
const csvImportTimeout = 2 * time.Minute

// userExportTimeout and maxExportAnalyticsRows bound the account data export.
const (
	userExportTimeout      = 60 * time.Second
	maxExportAnalyticsRows = 100000
)

// maxBodyBytesForPath returns the body ceiling for a request path.
//
// A single global 1 MB cap contradicted the upload handlers:
// csvImportHandler calls ParseMultipartForm(32 MB) and the logo/avatar handlers
// assume 2 MB, so anything larger than 1 MB died with an opaque "Failed to parse
// form" 400 that looked like a malformed file rather than a size limit.
func maxBodyBytesForPath(p string) int64 {
	switch {
	case p == "/api/links/import":
		return csvImportMaxBytes
	case p == "/api/users/me", strings.HasPrefix(p, "/api/workspaces/"):
		// Multipart avatar / logo / favicon uploads.
		return uploadMaxBodyBytes
	default:
		return defaultMaxBodyBytes
	}
}

func limitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytesForPath(r.URL.Path))
		next.ServeHTTP(w, r)
	})
}

// usesAPIHandler keeps registered HTTP resources out of short-link resolution.
func usesAPIHandler(p string) bool {
	return strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/auth/") ||
		p == "/openapi.json" || strings.HasPrefix(p, "/d/") ||
		strings.HasPrefix(p, "/assets/") || p == "/health" || p == "/ready" ||
		p == "/manifest.json" || p == "/robots.txt" ||
		p == "/sw.js" || p == "/favicon.ico" ||
		p == "/warning" || strings.HasPrefix(p, "/password/") || p == "/metrics" || p == "/ws" ||
		// Report emails link here; without it the path fell through to the
		// short-link resolver and answered "Link not found".
		p == "/reports/unsubscribe"
}

func mwChain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}
