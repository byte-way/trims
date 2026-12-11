package app

import (
	"context"
	"crypto/tls"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/byte-way/trims/server/ee/dashboards"
	"github.com/byte-way/trims/server/internal/analytics"
	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/auditlog"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/billing"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/email"
	"github.com/byte-way/trims/server/internal/embed"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/folders"
	"github.com/byte-way/trims/server/internal/integrations"
	bitlyimport "github.com/byte-way/trims/server/internal/integrations/bitly"
	hubspotintegration "github.com/byte-way/trims/server/internal/integrations/hubspot"
	mobilepostback "github.com/byte-way/trims/server/internal/integrations/mobile"
	outboundintegrations "github.com/byte-way/trims/server/internal/integrations/outbound"
	shopifyintegration "github.com/byte-way/trims/server/internal/integrations/shopify"
	slackintegration "github.com/byte-way/trims/server/internal/integrations/slack"
	stripeintegration "github.com/byte-way/trims/server/internal/integrations/stripe"
	"github.com/byte-way/trims/server/internal/ipintel"
	"github.com/byte-way/trims/server/internal/jobs"
	"github.com/byte-way/trims/server/internal/migrations"
	"github.com/byte-way/trims/server/internal/notifprefs"
	"github.com/byte-way/trims/server/internal/oauth"
	"github.com/byte-way/trims/server/internal/observability"
	"github.com/byte-way/trims/server/internal/postbacks"
	"github.com/byte-way/trims/server/internal/publicapi"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/byte-way/trims/server/internal/webhooks"
	"github.com/byte-way/trims/server/internal/workflows"
	"github.com/byte-way/trims/server/internal/ws"
	"github.com/joho/godotenv"
	"go.uber.org/zap"
)

var cacheWriteQueue *jobs.Queue
var secureHTTPClient *http.Client
var chConn clickhouse.Conn
var wsHub *ws.Hub

// Run starts the API, the redirect service and the background workers, and
// blocks until the process is told to stop.
func Run() {
	if os.Getenv("GO_ENV") != "production" {
		_ = godotenv.Load()
	}
	if len(os.Getenv("JWT_SECRET")) < 32 {
		log.Fatal("FATAL: JWT_SECRET must be set and at least 32 bytes")
	}

	loadConfig()
	validateConfig()
	initLogger()
	defer logger.Sync()
	secureHTTPClient = security.NewPinnedHTTPClient(3*time.Second, cfg.TLSPinnedSPKI)
	security.InitSafeBrowsing(getEnv("GOOGLE_SAFE_BROWSING_API_KEY", ""))

	logger.Info("Trims URL Shortener v6.0",
		zap.String("env", cfg.Env), zap.String("port", cfg.Port), zap.String("baseURL", cfg.BaseURL))

	ctx := context.Background()
	if err := db.Connect(ctx); err != nil {
		if cfg.Env == "production" || !cfg.AllowDBDown {
			logger.Fatal("Database connection failed", zap.Error(err))
		}
		logger.Warn("Database unavailable; continuing because ALLOW_DB_DOWN is enabled", zap.Error(err))
	} else {
		defer db.Close()
	}
	cache.Connect(ctx)
	defer cache.Close()

	if cfg.ClickhouseDSN != "" {
		initClickHouse(ctx)
	}

	if db.Pool != nil {
		if err := migrations.Run(ctx, "migrations"); err != nil {
			logger.Fatal("Migration failed", zap.Error(err))
		}
	}

	initRateLimiters()
	defer stopRateLimiters()

	// api_logs had no retention at all and stored full response bodies, so it grew
	// in proportion to API usage forever. Prune on a schedule.
	apiquota.StartLogPruner(ctx)
	cacheWriteQueue = jobs.NewQueue(logger, 4, 1024)
	defer cacheWriteQueue.Stop()

	// Initialize email sender (nil-safe when BREVO_API_KEY is not set)
	auth.EmailSender = email.NewSender(logger)

	// Every dispatched workspace event also runs matching workflows, and every
	// lead.created and sale.created event sends the workspace's postbacks.
	events.OnDispatch = workflows.Execute
	events.OnConversion = postbacks.FirePostbacks

	// Initialize WebSocket hub (must be before click queue so the callback can capture it)
	wsHub = ws.NewHub()
	go wsHub.Run()

	var mlJob *analytics.MLJob
	if db.Pool != nil {
		var stopWorkers func()
		mlJob, stopWorkers = startBackgroundWorkers(ctx)
		defer stopWorkers()
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)

	rootHandler := requestIDMiddleware(dispatch(newRouter()))
	srv := &http.Server{
		Addr: listenAddr(cfg.Port), Handler: rootHandler,
		ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 120 * time.Second, ReadHeaderTimeout: 2 * time.Second,
		MaxHeaderBytes: 1 << 14,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS13,
			NextProtos: []string{"h2", "http/1.1"},
		},
	}

	acmeHTTP := listen(srv)

	<-quit
	logger.Info("Shutting down...")

	shutdown(srv, acmeHTTP, mlJob)
}

// startBackgroundWorkers starts the click pipeline, the ML job and the
// maintenance workers, and runs the one-time backfills. stop shuts them down
// in reverse order.
func startBackgroundWorkers(ctx context.Context) (mlJob *analytics.MLJob, stop func()) {
	clickQueue = analytics.NewClickQueue(logger, cfg.AnalyticsIPSalt, 4)

	// Initialise the IP classifier eagerly so the memory-mapped databases are
	// opened (and any misconfiguration is logged) at boot rather than on the
	// first click. Log the effective config: "enabled but no local database"
	// is the difference between real coverage and everything staying unknown.
	logger.Info("ipintel: configuration", ipintel.EnvSummary()...)
	if ic := ipintel.Default(); ic.Enabled() {
		logger.Info("ipintel: click reputation active",
			zap.Bool("local_only", ic.LocalOnly()),
			zap.Any("stats", ic.Stats()))
	} else {
		logger.Warn("ipintel: VPN/proxy detection is DISABLED; " +
			"vpn_status stays 'unknown' and reported coverage will be 0")
	}

	// Wire ClickHouse connection to analytics package
	if chConn != nil {
		analytics.SetClickHouseConn(chConn)
	}

	// Wire WebSocket broadcast into the analytics pipeline.
	// The callback fires for each non-bot click after DB commit.
	clickQueue.OnClickEvent = broadcastClick
	warmRedirectCache(ctx, getEnvInt("REDIRECT_CACHE_WARM_LIMIT", 100))

	// Start ML feature computation job (hourly)
	mlJob = analytics.NewMLJob(logger)
	// Wire spike alert broadcast callback
	mlJob.OnAlertBroadcast = broadcastSpikeAlert
	go mlJob.Start()
	stopMaintenanceWorkers := startMaintenanceWorkers(ctx, logger)

	// Bitly importer worker: drains queued bitly_imports rows.
	bitlyimport.StartImportWorker(ctx)

	// One-time (idempotent) backfill: encrypt any plaintext integration
	// credentials written before encryption-at-rest was enabled.
	go integrations.BackfillCredentialEncryption(ctx)
	go webhooks.BackfillSecretEncryption(ctx)
	go workflows.BackfillActionSecretEncryption(ctx)

	stop = func() {
		stopMaintenanceWorkers()
		mlJob.Stop()
		clickQueue.Stop()
	}
	return mlJob, stop
}

// broadcastClick sends a recorded click to the live view of its workspace.
func broadcastClick(c analytics.ProcessedClick) {
	ts := c.CreatedAt
	if ts.IsZero() {
		ts = time.Now()
	}
	ws.BroadcastClick(wsHub, c.WorkspaceID, ws.RealtimeEvent{
		Type:      "click",
		ShortCode: c.ShortCode,
		Alias:     realtimeAliasFor(c.ShortCode),
		Timestamp: ts.UTC().Format(time.RFC3339),
		Country:   c.Country,
		City:      c.City,
		Device:    c.Device,
		Referrer:  c.Referrer,
	})
}

// broadcastSpikeAlert sends a click spike alert to the workspace of the link.
func broadcastSpikeAlert(shortCode, alertType string, value float64) {
	if alertType == "spike" && wsHub != nil {
		// Get workspace_id for this link
		var workspaceID string
		dbCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = db.Pool.QueryRow(dbCtx, `SELECT workspace_id FROM links WHERE short_code=$1`, shortCode).Scan(&workspaceID)
		cancel()
		if workspaceID != "" {
			wsHub.BroadcastToWorkspace(workspaceID, map[string]any{
				"type": "spike",
				"payload": map[string]any{
					"short_code": shortCode,
					"count":      value,
					"ts":         time.Now().Unix(),
				},
			})
		}
	}
}

// newRouter registers every API, auth and page route on a new mux. Short-link
// redirects do not go through it: dispatch sends them to redirectHandler.
func newRouter() *http.ServeMux {
	mux := http.NewServeMux()
	registerAuthRoutes(mux)
	registerHealthRoutes(mux)
	registerLinkRoutes(mux)
	registerWorkspaceRoutes(mux)
	registerDomainAndLibraryRoutes(mux)
	registerAnalyticsRoutes(mux)
	registerDashboardRoutes(mux)
	registerSecurityRoutes(mux)
	registerWhiteLabelRoutes(mux)
	registerDeveloperAPIRoutes(mux)
	registerIntegrationRoutes(mux)
	registerProductRoutes(mux)
	registerAttributionRoutes(mux)
	registerPartnerRoutes(mux)
	registerAutomationRoutes(mux)
	registerBillingRoutes(mux)
	registerAdminRoutes(mux)
	registerQRStudioRoutes(mux)
	registerWebSocketRoutes(mux)
	return mux
}

// dispatch sends API paths through the full middleware chain, /internal/ paths
// from trusted callers straight to the mux, and everything else to the
// redirect handler with a lighter chain.
func dispatch(mux *http.ServeMux) http.Handler {
	// Heavy middleware for API/auth/static routes
	apiHandler := mwChain(mux, forceHTTPSMiddleware, ipBlacklistMiddleware, botDetectionMiddleware, requestLogger, corsMiddleware, strictOriginMiddleware, securityHeaders, csrfMiddleware, rateLimitMiddleware(apiLimiter), limitBody)

	// Lightweight middleware for redirect: skip CORS, body limit, request logging
	redirectH := mwChain(http.HandlerFunc(redirectHandler), forceHTTPSMiddleware, ipBlacklistMiddleware, securityHeaders, rateLimitMiddleware(redirectLimiter))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// Internal edge hooks (on-demand-TLS ask) go straight to the mux,
		// bypassing the browser-oriented middleware (HTTPS redirect, bot
		// detection, CORS) that would otherwise reject a plain local call.
		//
		// Because that bypass also skips the IP blacklist, rate limiting and
		// request logging, the prefix is restricted to callers we control: the
		// loopback interface or a configured trusted proxy. Anything else gets a
		// 404 so the prefix isn't even discoverable. Without this, adding any
		// future /internal/ route would publish an unauthenticated,
		// unthrottled, unlogged endpoint.
		if strings.HasPrefix(p, "/internal/") {
			if !isInternalCallerAllowed(r) {
				http.NotFound(w, r)
				return
			}
			mux.ServeHTTP(w, r)
			return
		}
		if usesAPIHandler(p) {
			apiHandler.ServeHTTP(w, r)
			return
		}
		redirectH.ServeHTTP(w, r)
	})
}

// listen starts the server in the background, and the ACME listener on :80
// when autocert is on. It returns that listener, or nil, for shutdown.
func listen(srv *http.Server) (acmeHTTP *http.Server) {
	// Automated Let's Encrypt for custom domains (opt-in via AUTOCERT_ENABLED).
	// In this mode the app owns :80 (acme HTTP-01 + HTTPS redirect) and :443
	// (TLS with on-demand certs for the base host + verified custom domains).
	acmeMgr := newAutocertManager()
	if acmeMgr != nil {
		srv.Addr = ":443"
		srv.TLSConfig = autocertTLSConfig(acmeMgr)
		acmeHTTP = &http.Server{
			Addr:              ":80",
			Handler:           acmeMgr.HTTPHandler(nil), // serves ACME challenges, redirects the rest to HTTPS
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			logger.Info("ACME HTTP listener (challenges + redirect)", zap.String("addr", ":80"))
			if err := acmeHTTP.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				logger.Error("ACME HTTP server error", zap.Error(err))
			}
		}()
	}

	go func() {
		logger.Info("Listening", zap.String("addr", srv.Addr))
		var err error
		if acmeMgr != nil {
			// Certs are provided by the autocert manager via TLSConfig.
			err = srv.ListenAndServeTLS("", "")
		} else if cfg.TLSEnabled {
			err = srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			err = srv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			logger.Fatal("Server failed", zap.Error(err))
		}
	}()
	return acmeHTTP
}

// initClickHouse connects to ClickHouse when CLICKHOUSE_DSN is set.
// CLICKHOUSE_DSN is a URL (http://user:pass@host:port/db) for readability, but
// the clickhouse-go client wants Addr as host:port plus separate auth, so the
// URL is taken apart here.
func initClickHouse(ctx context.Context) {
	chAddr := cfg.ClickhouseDSN
	chUser, chPass, chDB := "default", "", "trims"
	if u, perr := url.Parse(cfg.ClickhouseDSN); perr == nil && u.Host != "" {
		chAddr = u.Host // host:port only
		if u.User != nil {
			chUser = u.User.Username()
			if pw, ok := u.User.Password(); ok {
				chPass = pw
			}
		}
		if d := strings.Trim(u.Path, "/"); d != "" {
			chDB = d
		}
	}
	if v := strings.TrimSpace(getEnv("CLICKHOUSE_DATABASE", "")); v != "" {
		chDB = v
	}
	var err error
	chConn, err = clickhouse.Open(&clickhouse.Options{
		Addr: []string{chAddr},
		Auth: clickhouse.Auth{
			Database: chDB,
			Username: chUser,
			Password: chPass,
		},
		MaxOpenConns: 10,
		MaxIdleConns: 5,
		DialTimeout:  3 * time.Second,
	})
	if err == nil && chConn != nil {
		// Open is lazy; ping so we don't spam batch-write warnings when
		// ClickHouse isn't reachable (it's optional infra).
		pctx, pcancel := context.WithTimeout(ctx, 3*time.Second)
		if perr := chConn.Ping(pctx); perr != nil {
			err = perr
		}
		pcancel()
	}
	if err != nil {
		logger.Warn("ClickHouse unavailable, falling back to PostgreSQL", zap.Error(err))
		chConn = nil
	} else {
		logger.Info("ClickHouse client initialized", zap.String("addr", chAddr), zap.String("database", chDB))
	}
}

// registerAuthRoutes serves sign-in, sign-up, password reset, 2FA recovery,
// magic links and email verification.
func registerAuthRoutes(mux *http.ServeMux) {
	mux.Handle("/auth/google", rateLimitMiddleware(oauthLimiter)(http.HandlerFunc(auth.HandleGoogleLogin)))
	mux.Handle("/auth/google/callback", rateLimitMiddleware(oauthLimiter)(auth.HandleGoogleCallbackWrapper()))
	mux.HandleFunc("/auth/logout", auth.HandleLogout)
	mux.HandleFunc("/auth/refresh", auth.HandleRefresh)
	mux.Handle("/auth/me", auth.RequireAuth(http.HandlerFunc(auth.HandleMe)))
	// Password-based authentication.
	//
	// Every credential endpoint below uses strictRateLimitMiddleware(authLimiter):
	// a tight 10/min budget instead of apiLimiter's 30/s, and fail-closed when
	// Redis is unavailable so an outage can't unlock unlimited guessing.
	mux.Handle("/api/auth/register", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleRegister)))
	mux.Handle("/api/auth/login", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleLogin)))
	mux.Handle("/api/auth/forgot-password", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleForgotPassword)))
	mux.Handle("/api/auth/validate-reset-token", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleValidateResetToken)))
	mux.Handle("/api/auth/reset-password", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleResetPassword)))
	// "Lost my authenticator" self-service recovery: email link that disables
	// 2FA on the account. Trust anchor is email possession (same as password
	// reset). Public + rate-limited; endpoints are enumeration-safe.
	mux.Handle("/api/auth/2fa/recover-request", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(twoFARecoveryRequestHandler)))
	mux.Handle("/api/auth/2fa/recover-confirm", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(twoFARecoveryConfirmHandler)))
	mux.Handle("/api/auth/magic-link", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleMagicLink)))
	mux.Handle("/api/auth/verify-2fa", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(totpVerifyLoginHandler)))
	// Email verification for new sign-ups.
	mux.Handle("/api/auth/verify-email", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(auth.HandleVerifyEmail)))
	mux.Handle("/api/auth/resend-verification", strictRateLimitMiddleware(authLimiter)(auth.RequireAuth(http.HandlerFunc(auth.HandleResendVerification))))
	mux.HandleFunc("/auth/magic-link/", auth.HandleMagicLinkVerify)
}

// registerHealthRoutes serves the health and readiness probes, the edge TLS
// check and /metrics.
func registerHealthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/api/health", healthHandler)
	mux.HandleFunc("/ready", readinessHandler)
	mux.HandleFunc("/api/ready", readinessHandler)
	// On-demand-TLS gate for the edge (Caddy). Caddy calls this before issuing a
	// certificate for an incoming SNI, so we only mint certs for domains that are
	// verified in our DB (prevents cert-abuse via random Host headers).
	mux.HandleFunc("/internal/tls-check", tlsCheckHandler)
	// /metrics is internal, only accessible from loopback or with a valid token
	mux.Handle("/metrics", metricsAuthMiddleware(http.HandlerFunc(observability.MetricsHandler)))
}

// registerLinkRoutes serves links, the public shortener, bulk edits and CSV import.
func registerLinkRoutes(mux *http.ServeMux) {
	// Link-password verification is a credential check, so it gets the strict
	// limiter on top of its own per-device lockout/CAPTCHA escalation.
	mux.Handle("/api/verify-password", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(verifyPasswordHandler)))

	mux.Handle("/api/links", auth.OptionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			// GET /api/links lists the authenticated user's links: require auth
			auth.RequireAuth(http.HandlerFunc(listLinksHandler)).ServeHTTP(w, r)
		case http.MethodPost:
			auth.RequireAuth(http.HandlerFunc(createLinkHandler)).ServeHTTP(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
	// /api/shorten is an alias for POST /api/links (used by the homepage shortener)
	mux.Handle("/api/shorten", rateLimitMiddleware(shortenLimiter)(auth.OptionalAuth(http.HandlerFunc(createLinkHandler))))
	// Read-only allowance for the public shortener's "3 of 10 used" counter.
	// OptionalAuth so a signed-in visitor sees their own (plan) ceiling instead of
	// the anonymous one.
	mux.Handle("/api/shorten/quota", rateLimitMiddleware(apiLimiter)(auth.OptionalAuth(http.HandlerFunc(linkQuotaHandler))))
	mux.Handle("/api/links/claim", rateLimitMiddleware(apiLimiter)(auth.RequireAuth(auth.HandleClaimLinksWrapper())))
	mux.Handle("/api/links/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GET /api/links/:id returns the full editable state of one link.
		if r.Method == http.MethodGet {
			getLinkDetailHandler(w, r)
			return
		}
		// Check if this is a PATCH request for /api/links/:id
		if r.Method == http.MethodPatch {
			auth.RequireAuth(http.HandlerFunc(patchLinkHandler)).ServeHTTP(w, r)
			return
		}
		// Check if this is a POST request for /api/links/:id/duplicate
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/duplicate") {
			auth.RequireAuth(http.HandlerFunc(duplicateLinkHandler)).ServeHTTP(w, r)
			return
		}
		// Check if this is a POST request for /api/links/:id/ab-variants
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/ab-variants") {
			abVariantsHandler(w, r)
			return
		}
		// Check if this is a POST request for /api/links/:id/rotation
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/rotation") {
			linkRotationHandler(w, r)
			return
		}
		// Archive/unarchive link
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/archive") {
			archiveLinkHandler(w, r)
			return
		}
		// Transfer link to another workspace
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/transfer") {
			transferLinkHandler(w, r)
			return
		}
		// Otherwise, it's a DELETE request for /api/links/:id
		auth.RequireAuth(http.HandlerFunc(deleteLinkHandler)).ServeHTTP(w, r)
	})))
	mux.Handle("/api/links/bulk", auth.RequireAuth(http.HandlerFunc(bulkLinksHandler)))
	mux.Handle("/api/links/bulk-unarchive", auth.RequireAuth(http.HandlerFunc(bulkUnarchiveHandler)))
	mux.Handle("/api/links/bulk-create", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureBulkShortening, http.HandlerFunc(bulkCreateLinksHandler))))
	mux.Handle("/api/links/import", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureCSVImport, http.HandlerFunc(csvImportHandler))))
}

// registerWorkspaceRoutes serves workspaces, slug and alias checks, favicon
// detection and the dashboard domain status.
func registerWorkspaceRoutes(mux *http.ServeMux) {
	mux.Handle("/api/workspaces", auth.RequireAuth(http.HandlerFunc(workspacesHandler)))
	mux.Handle("/api/workspaces/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trimmed := strings.TrimPrefix(r.URL.Path, "/api/workspaces/")
		parts := strings.SplitN(trimmed, "/", 2)
		if len(parts) == 2 {
			switch parts[1] {
			case "usage":
				workspaceUsageHandler(w, r)
			case "transfer":
				workspaceTransferHandler(w, r, parts[0])
			default:
				workspaceSettingsHandler(w, r)
			}
		} else if parts[0] != "" {
			// Bare /api/workspaces/:id -> PATCH (update/branding/logo) or DELETE.
			workspaceItemHandler(w, r, parts[0])
		} else {
			errorResponse(w, "Not found", 404)
		}
	})))
	// Utility endpoints
	mux.HandleFunc("/api/workspaces/check-slug", checkWorkspaceSlugHandler)
	// Server-side favicon detection for the Brand & White-Label page. Non-tech
	// users don't know how to find a favicon URL; this endpoint takes a domain
	// and returns a best-guess favicon URL after a SSRF-safe fetch.
	mux.Handle("/api/branding/favicon-detect", auth.RequireAuth(http.HandlerFunc(faviconDetectHandler)))
	// Live status + CNAME instructions for a workspace's white-label dashboard domain.
	mux.Handle("/api/branding/domain-status", auth.RequireAuth(http.HandlerFunc(dashboardDomainStatusHandler)))
	mux.Handle("/api/links/check-alias", auth.RequireAuth(http.HandlerFunc(checkLinkAliasHandler)))
}

// registerDomainAndLibraryRoutes serves custom domains, folders, tags and UTM
// templates.
func registerDomainAndLibraryRoutes(mux *http.ServeMux) {
	// Domain management
	mux.Handle("/api/domains", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			domainsHandler(w, r)
		case http.MethodPost:
			saas.RequireFeature(saas.FeatureCustomDomain, http.HandlerFunc(domainsHandler)).ServeHTTP(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
	mux.Handle("/api/domains/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasSuffix(path, "/verify") {
			domainVerifyHandler(w, r)
			return
		}
		switch r.Method {
		case http.MethodPatch:
			domainPatchHandler(w, r)
		case http.MethodDelete:
			domainDeleteHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
	// Folder management
	mux.Handle("/api/folders", auth.RequireAuth(http.HandlerFunc(foldersHandler)))
	mux.Handle("/api/folders/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			folderPatchHandler(w, r)
		case http.MethodDelete:
			folderDeleteHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
	// Tag management
	mux.Handle("/api/tags", auth.RequireAuth(http.HandlerFunc(tagsHandler)))
	mux.Handle("/api/tags/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			tagPatchHandler(w, r)
		case http.MethodDelete:
			tagDeleteHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
	// UTM templates
	mux.Handle("/api/utm-templates", auth.RequireAuth(http.HandlerFunc(utmTemplatesHandler)))
	mux.Handle("/api/utm-templates/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			utmTemplatePatchHandler(w, r)
		case http.MethodDelete:
			utmTemplateDeleteHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	})))
}

// registerAnalyticsRoutes serves tracking pixels, analytics, exports and share
// links.
func registerAnalyticsRoutes(mux *http.ServeMux) {
	// Pixel management (tracking pixels are a paid analytics feature)
	mux.Handle("/api/pixels", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics, http.HandlerFunc(pixelsHandler))))
	mux.Handle("/api/pixels/events", auth.RequireAuth(http.HandlerFunc(pixelEventsHandler)))
	// The item route carries the same write gate as create, so a workspace
	// downgraded to free cannot repoint a Meta/Google pixel id it could no longer
	// add. DELETE stays ungated so a downgraded workspace can still clean up what
	// it made while paid (same rule as /api/qr-codes/).
	mux.Handle("/api/pixels/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodPatch:
				pixelPatchHandler(w, r)
			case http.MethodDelete:
				pixelDeleteHandler(w, r)
			default:
				errorResponse(w, "Method not allowed", 405)
			}
		}))))

	mux.Handle("/api/analytics/", auth.RequireAuth(saas.RequireAnalyticsFeature("basic", http.HandlerFunc(analyticsRouter))))
	// Workspace-wide CSV/JSON export is an advanced-analytics (paid) capability,
	// mirroring the gated per-link /api/analytics/export route. Without this gate
	// a free user could export full analytics via this standalone endpoint.
	mux.Handle("/api/analytics-export", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics, http.HandlerFunc(analyticsExportHandler))))
	mux.HandleFunc("/api/analytics/share/", sharedAnalyticsHandler)
}

// registerDashboardRoutes serves QR codes, the team, reports, notifications and
// the signed-in user's account.
func registerDashboardRoutes(mux *http.ServeMux) {
	mux.Handle("/api/qr-codes", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureQRCode, http.HandlerFunc(qrCodesHandler))))
	// The item route accepts PUT/PATCH for editing a saved design, so it needs the
	// same write gate as create. GET (PNG render) and DELETE pass through so a
	// downgraded user can view and clean up what they made while paid.
	mux.Handle("/api/qr-codes/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureQRCode, http.HandlerFunc(qrCodeItemHandler))))
	mux.Handle("/api/team", auth.RequireAuth(http.HandlerFunc(teamHandler)))
	mux.Handle("/api/team/members/", auth.RequireAuth(http.HandlerFunc(teamMemberHandler)))
	mux.Handle("/api/team/invites/", auth.RequireAuth(http.HandlerFunc(teamInviteHandler)))
	mux.Handle("/api/team/invitations/accept", auth.RequireAuth(http.HandlerFunc(teamInviteAcceptHandler)))
	mux.Handle("/api/reports", auth.RequireAuth(http.HandlerFunc(reportsHandler)))
	mux.Handle("/api/reports/", auth.RequireAuth(http.HandlerFunc(reportDownloadHandler)))
	// Public one-click unsubscribe from a report email (signed token).
	mux.HandleFunc("/reports/unsubscribe", reportUnsubscribeHandler)
	mux.Handle("/api/notifications/read-all", auth.RequireAuth(http.HandlerFunc(notificationsReadAllHandler)))
	mux.Handle("/api/notifications", auth.RequireAuth(http.HandlerFunc(notificationsHandler)))
	mux.Handle("/api/notifications/", auth.RequireAuth(http.HandlerFunc(notificationDeleteHandler)))
	mux.Handle("/api/activity", auth.RequireAuth(http.HandlerFunc(activityFeedHandler)))
	mux.Handle("/api/users/me", auth.RequireAuth(http.HandlerFunc(userUpdateHandler)))
	mux.Handle("/api/users/me/delete-code", auth.RequireAuth(http.HandlerFunc(accountDeletionCodeHandler)))
	mux.Handle("/api/users/me/leave-workspaces", auth.RequireAuth(http.HandlerFunc(leaveWorkspacesHandler)))
	mux.Handle("/api/user/export", auth.RequireAuth(http.HandlerFunc(userDataExportHandler)))
}

// registerSecurityRoutes serves security settings, API keys, the warning and
// password pages and public link stats.
func registerSecurityRoutes(mux *http.ServeMux) {
	// Security routes
	mux.Handle("/api/security/password", auth.RequireAuth(http.HandlerFunc(changePasswordHandler)))
	mux.Handle("/api/security/2fa/setup", auth.RequireAuth(http.HandlerFunc(totpSetupHandler)))
	mux.Handle("/api/security/2fa/enable", auth.RequireAuth(http.HandlerFunc(totpEnableHandler)))
	mux.Handle("/api/security/2fa/verify", auth.RequireAuth(http.HandlerFunc(totpVerifyHandler)))
	mux.Handle("/api/security/2fa/disable", auth.RequireAuth(http.HandlerFunc(totpDisableHandler)))
	mux.Handle("/api/security/2fa/recovery-codes", auth.RequireAuth(http.HandlerFunc(totpRecoveryCodesHandler)))
	mux.Handle("/api/security/sessions", auth.RequireAuth(http.HandlerFunc(sessionsHandler)))
	mux.Handle("/api/security/sessions/revoke", auth.RequireAuth(http.HandlerFunc(revokeSessionHandler)))
	mux.Handle("/api/security/sessions/revoke-all", auth.RequireAuth(http.HandlerFunc(revokeAllSessionsHandler)))
	mux.Handle("/api/auth/sessions/revoke-others", auth.RequireAuth(http.HandlerFunc(revokeOtherSessionsHandler)))
	mux.Handle("/api/security/alerts", auth.RequireAuth(http.HandlerFunc(securityAlertsHandler)))
	// API keys are part of API access (Pro+). gateFeatureOnWrite gates creation
	// (POST) while letting free/downgraded users list (GET) and revoke (DELETE).
	mux.Handle("/api/keys", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAPIAccess, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			listAPIKeysHandler(w, r)
		case http.MethodPost:
			createAPIKeyHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	}))))
	mux.Handle("/api/keys/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAPIAccess, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			createAPIKeyHandler(w, r)
		case http.MethodDelete:
			revokeAPIKeyHandler(w, r)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	}))))
	mux.HandleFunc("/warning", maliciousWarningPageHandler)
	// Same credential-grade limiter as /api/verify-password: this form posts
	// against the identical secret.
	mux.Handle("/password/", strictRateLimitMiddleware(authLimiter)(http.HandlerFunc(passwordVerifyHandler)))
	mux.HandleFunc("/api/stats/", publicStatsHandler)
}

// registerWhiteLabelRoutes serves client dashboards when WHITE_LABEL_ENABLED is set.
func registerWhiteLabelRoutes(mux *http.ServeMux) {
	// White-label client dashboards (server/ee, commercial license). Off unless
	// WHITE_LABEL_ENABLED is set. Building one is a Pro+ feature; the public
	// share view (/d/) needs no account.
	if cfg.WhiteLabelEnabled {
		mux.Handle("/api/dashboards", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics, http.HandlerFunc(dashboards.HandleDashboards))))
		mux.Handle("/api/dashboards/", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics, http.HandlerFunc(dashboards.HandleDashboards))))
		mux.HandleFunc("/d/", dashboards.HandlePublicDashboard)
	}
}

// registerDeveloperAPIRoutes serves audit logs, API tokens, /api/v1, the OpenAPI
// document and JSON 404s for unknown API paths.
func registerDeveloperAPIRoutes(mux *http.ServeMux) {
	// Audit Logs
	// Pro (saas.FeatureAuditLogs = "audit_logs"), matching the pricing table.
	mux.Handle("/api/audit-logs", auth.RequireAuth(saas.RequireFeature(saas.FeatureAuditLogs, http.HandlerFunc(auditlog.HandleList))))

	// Scoped API Tokens (developer API)
	// Developer tokens also authenticate the dashboard-style routes (/api/track/*,
	// /api/customers) that RequireAuth guards, scoped by their dot-form scopes.
	// Legacy api_keys rows are checked first inside RequireAuth, so only api_tokens
	// rows are accepted here.
	auth.APITokenResolver = func(ctx context.Context, raw string) (string, string, []string, bool) {
		info, err := apitokens.Resolve(ctx, raw)
		if err != nil || info == nil {
			return "", "", nil, false
		}
		return info.UserID, info.WorkspaceID, strings.Fields(info.Scopes), true
	}
	mux.Handle("/api/tokens", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAPIAccess, http.HandlerFunc(apitokens.HandleTokens))))
	mux.Handle("/api/tokens/", auth.RequireAuth(http.HandlerFunc(apitokens.HandleTokens)))

	// Public Developer API v1. Metering needs the plan allowances of the key's
	// workspace. The lookup is injected so internal/publicapi and the token screen
	// share one resolver. GetWorkspacePlan is served from the plan cache, so this
	// does not add a query per request.
	//
	// It is the key's workspace, not the creator's best plan anywhere
	// (GetUserPlan): a free workspace's key does not get the allowance of a paid
	// workspace its creator belongs to.
	developerAPILimits := func(ctx context.Context, workspaceID string) apiquota.Limits {
		plan, err := saas.GetWorkspacePlan(ctx, workspaceID)
		if err != nil {
			// Degrade on a plan-lookup error rather than denying: a paying customer
			// should not have their integration cut off because our own lookup
			// failed. The downgrade grace allowance is the right size for this:
			// small enough that inducing lookup errors is not a way to obtain a
			// larger allowance, large enough that a transient blip does not read as
			// an outage to the caller.
			zap.L().Warn("apiquota: plan lookup failed, applying grace allowance",
				zap.String("workspace_id", workspaceID), zap.Error(err))
			grace := saas.FreePlanAPILimits()
			return apiquota.Limits{
				RequestsPerMonth: grace.RequestsPerMonth,
				RatePerMinute:    grace.RatePerMinute,
			}
		}
		return apiquota.Limits{
			RequestsPerMonth: plan.APIRequestsPerMonth,
			RatePerMinute:    plan.APIRatePerMinute,
		}
	}
	publicapi.SetPlanLimits(developerAPILimits)
	// API keys and tokens used on the dashboard /api/* routes draw on the same
	// allowance, so those routes are not a way around the /api/v1 quota.
	auth.APIKeyLimits = developerAPILimits
	// The token screen reports usage against the allowance, so it must resolve the
	// same numbers the enforcer uses. Sharing one resolver is what keeps the
	// displayed quota from drifting away from the enforced one.
	apitokens.SetPlanLimits(developerAPILimits)
	publicapi.Router(mux, linksAPIHandler, tagsAPIHandler, domainsAPIHandler, foldersAPIHandler, analyticsAPIHandler, qrAPIHandler)
	// Campaigns in the public API: the same handlers as the dashboard, under API-key
	// auth.
	publicapi.RegisterCampaigns(mux, publicCampaignsHandler, publicCampaignItemHandler)
	// Canonical machine-discovery endpoint. The versioned path remains available
	// for existing clients; /openapi.json is the conventional location agents probe.
	mux.HandleFunc("/openapi.json", publicapi.HandleOpenAPISpec)
	// ServeMux chooses the longest pattern, so these only handle unknown
	// endpoints and cannot shadow any concrete /api/* or /auth/* route above/below.
	mux.HandleFunc("/api/", apiNotFoundHandler)
	mux.HandleFunc("/auth/", apiNotFoundHandler)
}

// registerIntegrationRoutes serves the OAuth provider, the integrations
// marketplace, partner installs and ad destinations.
func registerIntegrationRoutes(mux *http.ServeMux) {
	// OAuth 2.0 Provider
	// GET shows a consent page; only its POST issues a code (see
	// oauth.HandleAuthorize). RedirectToLogin sends a signed-out browser to the
	// sign-in page instead of a JSON 401.
	//
	// Note: usesAPIHandler does not list /oauth/, so the top-level dispatcher
	// sends these paths to the short-link resolver and they are not reachable
	// today. Leave it that way until the provider is meant to go live.
	mux.Handle("/oauth/authorize", oauth.RedirectToLogin(auth.RequireAuth(http.HandlerFunc(oauth.HandleAuthorize))))
	mux.HandleFunc("/oauth/token", oauth.HandleToken)

	// Integrations Marketplace
	// OptionalAuth so a signed-in member still sees their workspace's private apps;
	// the handler now drops them for anyone who is not a member.
	mux.Handle("/api/integrations", auth.OptionalAuth(http.HandlerFunc(oauth.HandleListIntegrations)))

	// Installed Integrations + install/uninstall lifecycle
	mux.Handle("/api/installed-integrations", auth.RequireAuth(http.HandlerFunc(integrations.HandleListInstalled)))
	mux.Handle("/api/integrations/install", auth.RequireAuth(http.HandlerFunc(integrations.HandleInstall)))
	mux.Handle("/api/integrations/uninstall", auth.RequireAuth(http.HandlerFunc(integrations.HandleUninstall)))
	// Interest is OptionalAuth so logged-out marketplace
	// visitors can still get notified when an integration ships.
	mux.Handle("/api/integrations/interest", auth.OptionalAuth(http.HandlerFunc(integrations.HandleInterest)))

	// Stripe integration: webhook receiver + connect-id wiring
	mux.HandleFunc("/api/integrations/stripe/webhook", stripeintegration.HandleWebhook)
	mux.Handle("/api/integrations/stripe", auth.RequireAuth(http.HandlerFunc(stripeintegration.HandleConnect)))

	// Slack integration: OAuth install + slash command
	mux.Handle("/api/integrations/slack/install", auth.RequireAuth(http.HandlerFunc(slackintegration.HandleInstall)))
	mux.HandleFunc("/api/integrations/slack/callback", slackintegration.HandleCallback)
	// Slash command is signature-verified inside the handler; no auth middleware.
	mux.HandleFunc("/api/integrations/slack/command", slackintegration.HandleSlashCommand)

	// Zapier REST hooks (subscribe / unsubscribe)
	mux.Handle("/api/integrations/zapier/subscribe", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleZapierSubscribe)))
	mux.Handle("/api/integrations/zapier/unsubscribe", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleZapierUnsubscribe)))

	// Make / Discord / Segment user-supplied webhook installs
	mux.Handle("/api/integrations/make/install", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleMakeInstall)))
	mux.Handle("/api/integrations/make/uninstall", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleMakeUninstall)))
	mux.Handle("/api/integrations/discord/install", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleDiscordInstall)))
	mux.Handle("/api/integrations/discord/uninstall", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleDiscordUninstall)))
	mux.Handle("/api/integrations/segment/install", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleSegmentInstall)))
	mux.Handle("/api/integrations/segment/uninstall", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleSegmentUninstall)))
	mux.Handle("/api/integrations/appsflyer/install", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleAppsFlyerInstall)))
	mux.Handle("/api/integrations/appsflyer/uninstall", auth.RequireAuth(http.HandlerFunc(outboundintegrations.HandleAppsFlyerUninstall)))

	// Ad destinations: send conversions to ad platforms
	//
	// Authenticated + workspace-scoped + feature-gated: this is the paid capability
	// the old pixels UI claimed and never had. Writes are gated on advanced
	// analytics; the token is encrypted before storage and never returned by a read.
	mux.Handle("/api/ad-destinations", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(adDestinationsHandler))))
	mux.Handle("/api/ad-destinations/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(adDestinationItemHandler))))
}

// registerProductRoutes serves the product surface and, when enabled, Bio Pages.
func registerProductRoutes(mux *http.ServeMux) {
	// Product surface
	//
	// Which of the two products a user is working in, and what they said they came here to
	// do. Registered unconditionally, unlike the bio routes: the surface resolver answers
	// "links" on a deployment with Bio switched off, so the dashboard shell can ask the same
	// question everywhere instead of branching on a feature flag it should not know about.
	mux.Handle("/api/product-surface", auth.RequireAuth(http.HandlerFunc(productSurfaceHandler)))
	mux.Handle("/api/onboarding-intent", auth.RequireAuth(http.HandlerFunc(onboardingIntentHandler)))

	// Bio Pages
	//
	// Registered only when BIO_PAGES_ENABLED is set, so a deployment without the
	// feature has nothing to discover. See bio_handlers.go.
	registerBioRoutes(mux)
}

// registerAttributionRoutes serves attribution, anomalies, ad platforms and
// campaigns, and first-party tracking.
func registerAttributionRoutes(mux *http.ServeMux) {
	// Multi-touch attribution, cohorts, anomalies
	//
	// Read-only analytical endpoints over the touch ledger. Feature-gated on advanced
	// analytics including reads: unlike link management, this is a paid analytical
	// capability, and the discrete advanced routes have been taken by another door
	// before (see the aggregate-analytics gating note) so the gate is applied here too.
	mux.Handle("/api/attribution", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(attributionHandler))))
	mux.Handle("/api/attribution/", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(attributionHandler))))
	mux.Handle("/api/anomalies", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(anomaliesHandler))))
	mux.Handle("/api/anomalies/", auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(anomaliesHandler))))

	// Platform capability registry: what each ad platform needs and can do, resolved
	// against this deployment's configuration. Drives the connect form, so the UI can
	// never offer a platform the backend has no sender for.
	//
	// Registered as exact patterns so they win over the "/api/ad-destinations/"
	// subtree above: Go's mux prefers an exact match to a longest-prefix one.
	mux.Handle("/api/ad-destinations/platforms", auth.RequireAuth(http.HandlerFunc(adPlatformsHandler)))

	// OAuth connect flow for platforms that issue no pasteable token (Google,
	// LinkedIn). Start is authenticated; the callback is not: see the
	// handler for why the signed state parameter is the stronger check there.
	mux.Handle("/api/ad-destinations/oauth/start", auth.RequireAuth(http.HandlerFunc(adOAuthStartHandler)))
	mux.Handle("/api/ad-destinations/oauth/callback", http.HandlerFunc(adOAuthCallbackHandler))

	// Ad campaign mapping: connect a platform campaign to a TRIMS campaign, so spend
	// attribution does not rely on campaign names matching exactly.
	mux.Handle("/api/ad-campaigns", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(adCampaignsHandler))))
	mux.Handle("/api/ad-campaigns/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics,
		http.HandlerFunc(adCampaignItemHandler))))
}

// registerPartnerRoutes serves Shopify, HubSpot, mobile postbacks and the Bitly
// importer.
func registerPartnerRoutes(mux *http.ServeMux) {
	// Shopify integration: connect + storefront pixel + webhook
	mux.Handle("/api/integrations/shopify", auth.RequireAuth(http.HandlerFunc(shopifyintegration.HandleConnect)))
	mux.HandleFunc("/api/integrations/shopify/pixel", shopifyintegration.HandlePixel)
	mux.HandleFunc("/api/integrations/shopify/webhook", shopifyintegration.HandleWebhook)

	// HubSpot integration: OAuth install + webhook receiver
	mux.Handle("/api/integrations/hubspot/install", auth.RequireAuth(http.HandlerFunc(hubspotintegration.HandleInstall)))
	mux.HandleFunc("/api/integrations/hubspot/callback", hubspotintegration.HandleCallback)
	mux.HandleFunc("/api/integrations/hubspot/webhook", hubspotintegration.HandleWebhook)

	// Mobile attribution postback receivers (AppsFlyer / Singular)
	mux.HandleFunc("/api/integrations/appsflyer/webhook", mobilepostback.HandleAppsFlyer)
	mux.HandleFunc("/api/integrations/singular/webhook", mobilepostback.HandleSingular)

	// Bitly importer: OAuth + group picker + async import job
	mux.Handle("/api/integrations/bitly/install", auth.RequireAuth(http.HandlerFunc(bitlyimport.HandleInstall)))
	mux.HandleFunc("/api/integrations/bitly/callback", bitlyimport.HandleCallback)
	mux.Handle("/api/integrations/bitly/groups", auth.RequireAuth(http.HandlerFunc(bitlyimport.HandleGroups)))
	mux.Handle("/api/integrations/bitly/import", auth.RequireAuth(http.HandlerFunc(bitlyimport.HandleStartImport)))
	mux.Handle("/api/integrations/bitly/imports/", auth.RequireAuth(http.HandlerFunc(bitlyimport.HandleStatus)))
}

// registerAutomationRoutes serves embeds, workflows, notification preferences,
// folder access, webhooks, postbacks, campaigns and UTM rules.
func registerAutomationRoutes(mux *http.ServeMux) {
	// Embed tokens and widgets.
	//
	// Minting embed tokens needs Pro, as the pricing page lists embeddable
	// analytics widgets as a paid feature. Only the middleware passed here is
	// gated: /api/embed-tokens/verify and /api/embed/analytics are registered
	// unwrapped, so widgets already embedded on a customer's site keep rendering
	// after a downgrade, the same as API tokens.
	embed.RegisterRoutes(mux, func(next http.Handler) http.Handler {
		return auth.RequireAuth(saas.RequireFeature(saas.FeatureAdvancedAnalytics, next))
	})

	// Workflows (event-driven automation)
	mux.Handle("/api/workflows", auth.RequireAuth(http.HandlerFunc(workflows.HandleWorkflows)))
	mux.Handle("/api/workflows/", auth.RequireAuth(http.HandlerFunc(workflows.HandleWorkflowItem)))

	// Notification Preferences
	mux.Handle("/api/notification-preferences", auth.RequireAuth(http.HandlerFunc(notifprefs.HandlePreferences)))

	// Folder Access Control
	mux.Handle("/api/folders/access-requests/", auth.RequireAuth(http.HandlerFunc(folders.HandleAccessRequestAction)))
	mux.Handle("/api/folder-users/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Routes: /api/folder-users/{folderId} -> list/add, /api/folder-users/{folderId}/{userId} -> update/remove
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/folder-users/"), "/")
		if len(parts) >= 2 && parts[1] != "" {
			folders.HandleFolderUserItem(w, r)
		} else {
			folders.HandleFolderUsers(w, r)
		}
	})))
	mux.Handle("/api/folder-access-requests/", auth.RequireAuth(http.HandlerFunc(folders.HandleAccessRequests)))

	// Webhook Management
	mux.Handle("/api/webhooks", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAPIAccess, http.HandlerFunc(webhooks.HandleWebhookConfigs))))
	mux.Handle("/api/webhooks/deliveries", auth.RequireAuth(http.HandlerFunc(webhooks.HandleWebhookDeliveries)))
	mux.Handle("/api/webhooks/", auth.RequireAuth(http.HandlerFunc(webhooks.HandleWebhookConfigItem)))

	// Postback / Server-to-Server Callbacks
	// Server-to-server conversion postbacks are a paid attribution capability
	// (Pro+). Creating/editing configs is gated; reads/deletes pass through.
	mux.Handle("/api/postbacks", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics, http.HandlerFunc(postbacks.HandlePostbackConfigs))))
	mux.Handle("/api/postbacks/events", auth.RequireAuth(http.HandlerFunc(postbacks.HandlePostbackEvents)))
	mux.Handle("/api/postbacks/", auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics, http.HandlerFunc(postbacks.HandlePostbackConfigItem))))

	// Campaign management
	mux.Handle("/api/campaigns", auth.RequireAuth(http.HandlerFunc(campaignsHandler)))
	mux.Handle("/api/campaigns/", auth.RequireAuth(http.HandlerFunc(campaignItemRouter)))
	// Workspace UTM governance: allow-lists, patterns and required fields.
	mux.Handle("/api/utm-rules", auth.RequireAuth(http.HandlerFunc(utmRulesHandler)))
}

// registerBillingRoutes serves billing and the development plan grant.
func registerBillingRoutes(mux *http.ServeMux) {
	// Billing routes (Part 14)
	// Paddle webhook (public: verified by Paddle-Signature, no auth cookie).
	// Registered before the authed /api/billing/ catch-all.
	mux.HandleFunc("/api/billing/paddle/webhook", billing.HandlePaddleWebhook)
	mux.Handle("/api/billing/", auth.RequireAuth(http.HandlerFunc(billingRouter)))
	// Dev-only: grant a workspace a plan without Stripe (guarded by APP_ENV inside).
	mux.Handle("/api/dev/grant-plan", auth.RequireAuth(http.HandlerFunc(devGrantPlanHandler)))
}

// registerAdminRoutes serves the operator console, promo codes, the status
// banner and step-up checks.
func registerAdminRoutes(mux *http.ServeMux) {
	// Platform operator ("super admin") console
	// Every handler re-verifies platform_role and 404s for non-operators.
	mux.Handle("/api/admin/overview", auth.RequireAuth(http.HandlerFunc(adminOverviewHandler)))
	mux.Handle("/api/admin/users", auth.RequireAuth(http.HandlerFunc(adminUsersHandler)))
	mux.Handle("/api/admin/user", auth.RequireAuth(http.HandlerFunc(adminUserDetailHandler)))
	mux.Handle("/api/admin/workspaces", auth.RequireAuth(http.HandlerFunc(adminWorkspacesHandler)))
	mux.Handle("/api/admin/impersonate", auth.RequireAuth(http.HandlerFunc(adminImpersonateHandler)))
	mux.Handle("/api/admin/impersonate-workspace", auth.RequireAuth(http.HandlerFunc(adminImpersonateWorkspaceHandler)))
	mux.Handle("/api/admin/ban", auth.RequireAuth(http.HandlerFunc(adminBanUserHandler)))
	mux.Handle("/api/admin/unban", auth.RequireAuth(http.HandlerFunc(adminUnbanHandler)))
	mux.Handle("/api/admin/grant-plan", auth.RequireAuth(http.HandlerFunc(adminGrantPlanHandler)))
	mux.Handle("/api/admin/links/takedown", auth.RequireAuth(http.HandlerFunc(adminLinkTakedownHandler)))
	mux.Handle("/api/admin/domains/verify", auth.RequireAuth(http.HandlerFunc(adminDomainVerifyHandler)))
	mux.Handle("/api/admin/reset-login-attempts", auth.RequireAuth(http.HandlerFunc(adminResetLoginAttemptsHandler)))
	mux.Handle("/api/admin/audit", auth.RequireAuth(http.HandlerFunc(adminAuditLogHandler)))

	// Operator surfaces from admin_ops_handlers.go: revenue, platform-wide link
	// lookup, takedown reversal, silent-failure health, and the two account
	// unblock actions (2FA reset, forced email verification).
	mux.Handle("/api/admin/revenue", auth.RequireAuth(http.HandlerFunc(adminRevenueHandler)))
	mux.Handle("/api/admin/links", auth.RequireAuth(http.HandlerFunc(adminLinksHandler)))
	mux.Handle("/api/admin/links/restore", auth.RequireAuth(http.HandlerFunc(adminLinkRestoreHandler)))
	mux.Handle("/api/admin/health", auth.RequireAuth(http.HandlerFunc(adminHealthHandler)))
	mux.Handle("/api/admin/users/reset-2fa", auth.RequireAuth(http.HandlerFunc(adminResetUser2FAHandler)))
	mux.Handle("/api/admin/users/verify-email", auth.RequireAuth(http.HandlerFunc(adminVerifyUserEmailHandler)))
	// Operator message to one customer: email, website notification, or both.
	mux.Handle("/api/admin/users/message", auth.RequireAuth(http.HandlerFunc(adminMessageUserHandler)))
	// Operator message to every user (the console's Messages page).
	mux.Handle("/api/admin/broadcasts", auth.RequireAuth(http.HandlerFunc(adminBroadcastsHandler)))
	mux.Handle("/api/admin/broadcasts/stop", auth.RequireAuth(http.HandlerFunc(adminBroadcastStopHandler)))

	// admin_ops2_handlers.go: kill switches, operator role management, session
	// inspection / force sign-out, and growth analytics.
	mux.Handle("/api/admin/controls", auth.RequireAuth(http.HandlerFunc(adminControlsHandler)))
	mux.Handle("/api/admin/operators", auth.RequireAuth(http.HandlerFunc(adminOperatorsHandler)))
	mux.Handle("/api/admin/user/sessions", auth.RequireAuth(http.HandlerFunc(adminUserSessionsHandler)))
	mux.Handle("/api/admin/users/revoke-sessions", auth.RequireAuth(http.HandlerFunc(adminRevokeUserSessionsHandler)))
	mux.Handle("/api/admin/growth", auth.RequireAuth(http.HandlerFunc(adminGrowthHandler)))
	mux.Handle("/api/admin/promos", auth.RequireAuth(http.HandlerFunc(adminPromosHandler)))

	// Promo redemption. On the strict credential limiter, not the general one: a
	// promo code is a short secret, so an unthrottled endpoint is a guessing
	// oracle. The handler also returns one indistinguishable message for
	// invalid / withdrawn / expired / full, so a guesser learns nothing from a
	// response either.
	mux.Handle("/api/promo/redeem", strictRateLimitMiddleware(authLimiter)(auth.RequireAuth(http.HandlerFunc(promoRedeemHandler))))
	// Public availability count so launch copy can say "31 of 50 left". Aggregate
	// only, and an unknown code reports unavailable rather than "not found".
	// "available: true" still marks a live code, so guessing is held to the auth
	// limiter's 10/min per IP instead of the general 30/s.
	mux.Handle("/api/promo/status", rateLimitMiddleware(authLimiter)(http.HandlerFunc(promoStatusHandler)))

	// Public: the operator status banner. Unauthenticated on purpose so it can
	// render on the login page, which is where it matters during an incident. It
	// returns the banner and nothing else: exposing kill-switch state here would
	// tell an attacker whether their flood had tripped a pause.
	mux.Handle("/api/platform/notice", rateLimitMiddleware(apiLimiter)(http.HandlerFunc(platformNoticeHandler)))
	// Step-up verifies a TOTP code and is the only control between a hijacked
	// operator session and impersonate/ban/plan-override. On the shared apiLimiter
	// (30 req/s) it was brute-forceable in about two hours, because VerifyTOTP
	// accepts ±2 time steps so five codes are valid at any instant. It gets the
	// strict credential limiter here, plus a per-operator attempt lockout inside
	// the handler.
	mux.Handle("/api/admin/step-up", strictRateLimitMiddleware(authLimiter)(auth.RequireAuth(http.HandlerFunc(adminStepUpHandler))))
	// Read-only diagnostics for the click-reputation pipeline (warm-queue drops,
	// provider circuit state, stored classification coverage).
	mux.Handle("/api/admin/ipintel", auth.RequireAuth(http.HandlerFunc(adminIPIntelHandler)))
	// Dev-only: bootstrap a platform operator without DB access (guarded by APP_ENV).
	mux.Handle("/api/dev/grant-platform-role", auth.RequireAuth(http.HandlerFunc(devGrantPlatformRoleHandler)))
}

// registerQRStudioRoutes serves QR Studio and the /api/urls alias.
func registerQRStudioRoutes(mux *http.ServeMux) {
	// QR Studio (qr_studio.go). OptionalAuth: the image GET and preset catalogue
	// are public and embeddable; every other route checks the caller itself.
	mux.Handle("/api/qr/", auth.OptionalAuth(http.HandlerFunc(qrStudioRouter)))

	mux.Handle("/api/urls/", auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/qr") {
			qrCodeHandler(w, r)
			return
		}
		errorResponse(w, "Not found", 404)
	})))
}

// registerWebSocketRoutes serves the live dashboard socket.
func registerWebSocketRoutes(mux *http.ServeMux) {
	// WebSocket endpoint
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		// A browser sends its cookies on a WebSocket upgrade from any page, so the
		// Origin has to be checked here: CORS does not apply to WebSockets. A
		// request with no Origin is not from a browser and carries no ambient
		// cookie risk.
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" && !isOriginAllowed(origin) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		// Validate auth via cookie or Bearer token (reuse same JWT logic)
		var tokenStr string
		if authHeader := r.Header.Get("Authorization"); len(authHeader) > 7 && strings.EqualFold(authHeader[:7], "Bearer ") {
			tokenStr = strings.TrimSpace(authHeader[7:])
		} else {
			cookie, err := r.Cookie("auth_token")
			if err != nil {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			tokenStr = cookie.Value
		}
		claims, err := auth.ParseAccessToken(tokenStr)
		if err != nil {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		// Same revocation checks as RequireAuth: a signed-out, password-changed or
		// revoked session must not keep receiving live clicks.
		live, liveErr := auth.SessionStillValid(r.Context(), claims)
		if liveErr != nil {
			http.Error(w, "Authentication temporarily unavailable, please retry", http.StatusServiceUnavailable)
			return
		}
		if !live {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		userID := claims.Subject

		workspaceID := r.URL.Query().Get("workspace")
		if workspaceID == "" {
			http.Error(w, "workspace parameter required", http.StatusBadRequest)
			return
		}

		// Verify user is a member of the workspace
		authorized, authErr := workspaceAuthorized(r.Context(), workspaceID, userID)
		if authErr != nil || !authorized {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}

		ws.ServeWS(wsHub, w, r, userID, workspaceID)
	})

	mux.Handle("/assets/", staticFileHandler())
	mux.Handle("/manifest.json", staticFileHandler())
	mux.Handle("/robots.txt", staticFileHandler())
	mux.Handle("/sw.js", staticFileHandler())
	mux.Handle("/favicon.ico", staticFileHandler())
}

// shutdown stops the server and the background workers in order.
func shutdown(srv *http.Server, acmeHTTP *http.Server, mlJob *analytics.MLJob) {
	// Stop accepting new HTTP requests.
	sctx, sc := context.WithTimeout(context.Background(), 10*time.Second)
	defer sc()
	if err := srv.Shutdown(sctx); err != nil {
		logger.Error("HTTP server shutdown error", zap.Error(err))
	}
	if acmeHTTP != nil {
		if err := acmeHTTP.Shutdown(sctx); err != nil {
			logger.Error("ACME HTTP server shutdown error", zap.Error(err))
		}
	}

	// Stop the ML job (signals its goroutine to exit).
	if mlJob != nil {
		mlJob.Stop()
	}

	// Drain the analytics click queue (flushes in-flight batches).
	// clickQueue.Stop() is already deferred above; calling it here explicitly
	// ensures it runs before the DB connection closes.
	if clickQueue != nil {
		clickQueue.Stop()
	}

	// Drain the cache write queue.
	if cacheWriteQueue != nil {
		cacheWriteQueue.Stop()
	}

	// Stop IP-reputation warm workers and release the memory-mapped
	// databases. This comes after the click queue drains, because the final
	// batches still classify from local data and cache.
	ipintel.Default().Close()

	logger.Info("Stopped")
}
