package app

import (
	"context"
	"encoding/hex"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/byte-way/trims/server/internal/addelivery"
	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/security"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type Config struct {
	Port                    string
	BaseURL                 string
	FrontendDist            string
	Env                     string
	IPSalt                  string
	AnonymousDailyQuota     int
	AuthenticatedDailyQuota int
	TrustedProxy            bool
	TrustedProxyCIDRs       []net.IPNet
	CORSOrigins             []string
	RedirectDomainBlacklist []string
	RedirectDomainAllowlist []string
	RedirectWhitelistOnly   bool
	ForceHTTPS              bool
	CaptchaSecret           string
	CaptchaVerifyURL        string
	CSRFEnabled             bool
	WhiteLabelEnabled       bool
	AnalyticsIPSalt         string
	EncryptionKey           []byte // 32 bytes for AES-256
	EncryptionKeyID         string
	EncryptionKeyRing       map[string][]byte
	TLSEnabled              bool
	TLSCertFile             string
	TLSKeyFile              string
	TLSPinnedSPKI           map[string]map[string]struct{}
	CORSAllowedMethods      []string
	CORSAllowedHeaders      []string
	CORSAllowCredentials    bool
	StrictOriginCheck       bool
	IPBlacklistCIDRs        []net.IPNet
	EnableBotDetection      bool
	// AttributionClickIDs controls whether the redirect handler mints a click id
	// and appends it to the destination as ?tr_id=.
	//
	// A kill switch on the hottest path in the product. With it off, destinations
	// are byte-identical to before this feature existed and analytics_events.id goes
	// back to being an id nobody outside the database sees, so a problem in the
	// field is one environment variable away from being neutralised, without a
	// rollback or a redeploy.
	AttributionClickIDs   bool
	PasswordHashAlgorithm string
	PasswordPepper        string
	AllowDBDown           bool
	ClickhouseDSN         string
	// EdgeForwardSecret authenticates the frontend edge when it rewrites a
	// short link to this backend instead of redirecting the browser here.
	// Must match EDGE_FORWARD_SECRET on the Cloudflare Pages project, or the
	// edge falls back to the old two-redirect path. See internal/clientip.
	EdgeForwardSecret string

	// Ad-platform OAuth (Google Ads, LinkedIn)
	//
	// These belong to TRIMS, not to a customer, so they are deployment config rather
	// than per-workspace settings. Meta and TikTok need none of this: a business
	// generates its own token in its own Events Manager, which is why those two work
	// with nothing but a paste.
	//
	// GoogleAdsDeveloperToken is the one that needs Google's approval rather than a
	// copy-paste from a console. Until it is set, Google destinations report exactly
	// that instead of failing obscurely at the API boundary.
	GoogleAdsClientID       string
	GoogleAdsClientSecret   string
	GoogleAdsDeveloperToken string
	LinkedInClientID        string
	LinkedInClientSecret    string
	// AdOAuthRedirectBaseURL is the public origin OAuth callbacks return to. Must
	// match the redirect URI registered with each provider byte for byte. Defaults to
	// BaseURL, which is correct for a single-origin deployment.
	AdOAuthRedirectBaseURL string
}

var cfg Config
var logger *zap.Logger

func loadConfig() {
	cfg = Config{
		Port:                    getEnv("PORT", "8080"),
		BaseURL:                 getEnv("BASE_URL", "http://localhost:8080"),
		FrontendDist:            getEnv("FRONTEND_DIST", "frontend-only/dist"),
		Env:                     getEnv("APP_ENV", "development"),
		IPSalt:                  getEnv("IP_SALT", ""),
		AnonymousDailyQuota:     getEnvInt("ANON_DAILY_LINK_QUOTA", 10),
		AuthenticatedDailyQuota: getEnvInt("AUTH_DAILY_LINK_QUOTA", 0),
		TrustedProxy:            getEnvBool("TRUSTED_PROXY", false),
		RedirectWhitelistOnly:   getEnvBool("REDIRECT_WHITELIST_ONLY", false),
		CaptchaSecret:           strings.TrimSpace(getEnv("CAPTCHA_SECRET_KEY", "")),
		CaptchaVerifyURL:        getEnv("CAPTCHA_VERIFY_URL", "https://challenges.cloudflare.com/turnstile/v0/siteverify"),
		CSRFEnabled:             getEnvBool("CSRF_ENABLED", true),
		WhiteLabelEnabled:       getEnvBool("WHITE_LABEL_ENABLED", false),
		AnalyticsIPSalt:         strings.TrimSpace(getEnv("ANALYTICS_IP_SALT", "")),
		EncryptionKeyID:         strings.TrimSpace(getEnv("ENCRYPTION_KEY_ID", "primary")),
		CORSAllowedMethods:      parseCommaList(getEnv("CORS_ALLOWED_METHODS", "GET,POST,PUT,PATCH,DELETE,OPTIONS")),
		CORSAllowedHeaders:      parseCommaList(getEnv("CORS_ALLOWED_HEADERS", "Content-Type,Authorization,X-Requested-With,X-CSRF-Token")),
		CORSAllowCredentials:    getEnvBool("CORS_ALLOW_CREDENTIALS", true),
		StrictOriginCheck:       getEnvBool("STRICT_ORIGIN_CHECK", true),
		IPBlacklistCIDRs:        security.ParseCIDRList(getEnv("IP_BLACKLIST", "")),
		EnableBotDetection:      getEnvBool("BOT_DETECTION_ENABLED", true),
		AttributionClickIDs:     getEnvBool("ATTRIBUTION_CLICK_IDS", true),
		PasswordHashAlgorithm:   strings.TrimSpace(getEnv("PASSWORD_HASH_ALGORITHM", "argon2id")),
		PasswordPepper:          strings.TrimSpace(getEnv("PASSWORD_PEPPER", "")),
		AllowDBDown:             getEnvBool("ALLOW_DB_DOWN", false),
		ClickhouseDSN:           getEnv("CLICKHOUSE_DSN", ""),
		EdgeForwardSecret:       strings.TrimSpace(getEnv("EDGE_FORWARD_SECRET", "")),
		GoogleAdsClientID:       strings.TrimSpace(getEnv("GOOGLE_ADS_CLIENT_ID", "")),
		GoogleAdsClientSecret:   strings.TrimSpace(getEnv("GOOGLE_ADS_CLIENT_SECRET", "")),
		GoogleAdsDeveloperToken: strings.TrimSpace(getEnv("GOOGLE_ADS_DEVELOPER_TOKEN", "")),
		LinkedInClientID:        strings.TrimSpace(getEnv("LINKEDIN_CLIENT_ID", "")),
		LinkedInClientSecret:    strings.TrimSpace(getEnv("LINKEDIN_CLIENT_SECRET", "")),
		TLSCertFile:             strings.TrimSpace(getEnv("TLS_CERT_FILE", "")),
		TLSKeyFile:              strings.TrimSpace(getEnv("TLS_KEY_FILE", "")),
		TLSPinnedSPKI:           security.ParsePinnedSPKI(getEnv("TLS_PINNED_SPKI_SHA256", "")),
	}
	// Defaults to BaseURL, which is right for a single-origin deployment and saves
	// operators from setting a variable that would almost always duplicate BASE_URL.
	cfg.AdOAuthRedirectBaseURL = strings.TrimSpace(getEnv("AD_OAUTH_REDIRECT_BASE_URL", cfg.BaseURL))
	cfg.ForceHTTPS = getEnvBool("FORCE_HTTPS", cfg.Env == "production")
	cfg.TLSEnabled = getEnvBool("TLS_ENABLED", cfg.TLSCertFile != "" && cfg.TLSKeyFile != "")
	cfg.CORSOrigins = parseCSVEnvList(getEnv("CORS_ORIGINS", ""))
	cfg.RedirectDomainBlacklist = parseCSVEnvList(getEnv("REDIRECT_DOMAIN_BLACKLIST", ""))
	cfg.RedirectDomainAllowlist = parseCSVEnvList(getEnv("SAFE_REDIRECT_DOMAINS", ""))
	cfg.EncryptionKeyRing = parseEncryptionKeyRing(getEnv("ENCRYPTION_PREVIOUS_KEYS", ""))
	if cfg.EncryptionKeyRing == nil {
		cfg.EncryptionKeyRing = map[string][]byte{}
	}

	// Parse trusted proxy CIDRs
	if trustedCIDRs := getEnv("TRUSTED_PROXY_CIDRS", ""); trustedCIDRs != "" {
		cfg.TrustedProxyCIDRs = security.ParseCIDRList(trustedCIDRs)
		if len(cfg.TrustedProxyCIDRs) == 0 {
			zap.L().Warn("trusted proxy CIDR list is configured but no entries were parsed")
		}
	} else if cfg.TrustedProxy {
		// Default trusted CIDRs for private networks
		defaultCIDRs := []string{
			"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
			"127.0.0.0/8", "::1/128", "fc00::/7",
		}
		for _, cidr := range defaultCIDRs {
			_, ipNet, _ := net.ParseCIDR(cidr)
			cfg.TrustedProxyCIDRs = append(cfg.TrustedProxyCIDRs, *ipNet)
		}
	}

	// Every package that needs the visitor's address resolves it through
	// internal/clientip. The provider reads cfg on each call so config changes
	// (and tests that mutate cfg) take effect without re-registering.
	clientip.SetProvider(func() clientip.Settings {
		return clientip.Settings{
			TrustProxy:   cfg.TrustedProxy,
			TrustedCIDRs: cfg.TrustedProxyCIDRs,
			DevMode:      cfg.Env == "development",
			EdgeSecret:   cfg.EdgeForwardSecret,
		}
	})

	// A short secret is worse than none: it is presented on every redirect, so a
	// weak value is guessable at redirect volume. Refuse to half-enable it.
	if n := len(cfg.EdgeForwardSecret); n > 0 && n < 24 {
		log.Fatal("FATAL: EDGE_FORWARD_SECRET must be at least 24 characters (or unset)")
	}

	// Parse encryption key for webhook secrets
	encKeyHex := strings.TrimSpace(getEnv("ENCRYPTION_KEY", ""))
	if encKeyHex != "" {
		key, err := hex.DecodeString(encKeyHex)
		if err != nil || len(key) != 32 {
			log.Fatal("FATAL: ENCRYPTION_KEY must be 64 hex characters (32 bytes)")
		}
		cfg.EncryptionKey = key
		cfg.EncryptionKeyRing[cfg.EncryptionKeyID] = key
	} else if cfg.Env == "production" {
		log.Fatal("FATAL: ENCRYPTION_KEY is required in production")
	}

	// Share the key ring with internal packages that store secrets at rest
	// (e.g. integration OAuth credentials) but can't import internal/app.
	cryptobox.Init(cfg.EncryptionKeyID, cfg.EncryptionKeyRing)

	// Bio Pages surface.
	//
	// The reserved-word checker is injected rather than duplicated inside the bio
	// package. That list already exists here and is kept in step with the frontend by
	// a test; a third copy is a third thing that can drift, and drift in this exact
	// list is what made /attribution and /connect 404.
	bio.SetReservedAliasChecker(func(s string) bool {
		_, taken := reservedAliases[s]
		return taken
	})
	bio.Configure(bio.Config{
		// AIModel has no fallback on purpose. An unset model disables AI generation
		// with a stated reason instead of substituting one, so nobody has to
		// guess which model produced a given page.
		AIModel: strings.TrimSpace(getEnv("BIO_AI_MODEL", "")),
		// Provider is explicit configuration, but defaults to whichever key is
		// present so a deployment that only has Azure credentials does not report a
		// missing Anthropic key. Set BIO_AI_PROVIDER to override.
		AIProvider:  bioAIProvider(),
		AIAPIKey:    bioAIKey(),
		AIEndpoint:  strings.TrimSpace(getEnv("AZURE_OPENAI_ENDPOINT", "")),
		AIMaxTokens: getEnvInt("BIO_AI_MAX_TOKENS", 8192),
		// Unset by default: not every deployment accepts the field. On a reasoning
		// deployment set it to "none" or "low", because reasoning tokens bill as output
		// and output is where this feature's cost lives.
		AIReasoningEffort: strings.TrimSpace(getEnv("BIO_AI_REASONING_EFFORT", "")),
		AssetsCDNURL:      strings.TrimSpace(getEnv("BIO_CDN_URL", "")),
		// Where published bio pages live. Defaults to the public origin, not BASE_URL.
		//
		// This distinction is not cosmetic. In production BASE_URL is api.trims.app,
		// the backend host, while visitors reach both short links and bio pages on
		// trims.app through the edge. Defaulting to BASE_URL would have printed
		// api.trims.app/<slug> in the dashboard as the creator's public address, and
		// (see ShortLinkOrigin below) would have switched off the collision
		// guard. Still fully overridable, because bio pages are expected to move to
		// their own domain and that move must be configuration, not code.
		PublicOrigin: strings.TrimSpace(getEnv("BIO_PUBLIC_ORIGIN", publicWebOrigin())),
		// Where short links are served to the public. Used only to derive whether the
		// two share a URL namespace, which decides whether the collision guard applies.
		//
		// It has to be the public origin for the same reason: comparing trims.app
		// against api.trims.app would report "different namespace" and disable the
		// guard on the one deployment where bio slugs and link aliases really do
		// collide. Failing open on that check is how two features quietly claim the
		// same path.
		ShortLinkOrigin: publicWebOrigin(),
		Enabled:         getEnvBool("BIO_PAGES_ENABLED", false),
		AIEnabledFlag:   getEnvBool("BIO_AI_ENABLED", false),
	})

	// The short-link fallback that serves bio pages on trims.app/<slug>.
	//
	// Separately flagged from BIO_PAGES_ENABLED because it is the only part of this
	// feature that touches the redirect path: the highest-volume, least-forgiving
	// code in the product. The builder can be live for authors while this stays off,
	// and turning it off again is an env change plus a restart, with no deploy.
	bio.ConfigureFallback(bio.FallbackConfig{
		Enabled: getEnvBool("BIO_REDIRECT_FALLBACK", false),
		// Where the frontend serves the internal render route. The backend owns the
		// URL, the frontend owns the HTML.
		RenderOrigin: strings.TrimSpace(getEnv("BIO_RENDER_ORIGIN", publicWebOrigin())),
		RenderPath:   strings.TrimSpace(getEnv("BIO_RENDER_PATH", "/bio-render")),
	})
	// Publishing a page evicts the redirect negative cache for its slug, otherwise a
	// slug that 404'd before the page existed stays 404 for the cache TTL. Wired as a
	// function so internal/bio never imports the cache implementation.
	// The AI transport. Returns nil without a key, which leaves the AI half absent
	// rather than broken: AIEnabled() already reports the missing variable by name, the
	// dashboard shows that reason, and the generation path refuses before making a call.
	// So a deployment with no key runs the manual builder with no errors anywhere.
	//
	// Which transport is installed follows the same resolution as the Config above, so the
	// reason shown in the dashboard and the transport used can never disagree.
	if bio.AIProviderIsAzure() {
		bio.SetCompleter(bio.NewAzureOpenAICompleter(
			getEnv("AZURE_OPENAI_ENDPOINT", ""), bioAIKey()))
	} else {
		bio.SetCompleter(bio.NewAnthropicCompleter(getEnv("ANTHROPIC_API_KEY", "")))
	}

	// Automatic short links for every destination on a bio page. This is the integration
	// point that makes a bio page instrumented: see bio_links.go.
	bio.SetLinkProvisioner(bioEnsureLink)
	// A welcome-sequence enrolment that fails must not fail the signup that triggered it, so
	// the failure is reported here instead of returned. See bio.CaptureLead.
	bio.SetEnrollWarner(func(_ context.Context, customerID string, err error) {
		if logger != nil {
			logger.Warn("bio flow enrolment failed; the subscriber was still captured",
				zap.String("customer_id", customerID), zap.Error(err))
		}
	})
	bio.SetProvisionWarner(func(_ context.Context, msg string, err error) {
		if logger != nil {
			logger.Warn(msg, zap.Error(err))
		}
	})

	bio.ClearNegativeCacheFor = func(ctx context.Context, slug string) {
		if err := cache.DeleteRedirectAndNegative(ctx, redirectCacheKey("", slug)); err != nil && logger != nil {
			logger.Warn("bio publish cache evict failed", zap.String("slug", slug), zap.Error(err))
		}
	}

	// Ad-platform OAuth credentials (Google Ads, LinkedIn).
	//
	// The state parameter is signed with the encryption key, which is already required
	// in production and rotated with the key ring, so the OAuth connect flow gets
	// CSRF protection without introducing a second secret to manage. When no key is
	// configured (local development without ENCRYPTION_KEY) the OAuth flow reports
	// itself unavailable rather than signing state with an empty key.
	addelivery.ConfigureOAuth(addelivery.OAuthServerConfig{
		GoogleClientID:       cfg.GoogleAdsClientID,
		GoogleClientSecret:   cfg.GoogleAdsClientSecret,
		GoogleDeveloperToken: cfg.GoogleAdsDeveloperToken,
		LinkedInClientID:     cfg.LinkedInClientID,
		LinkedInClientSecret: cfg.LinkedInClientSecret,
		RedirectBaseURL:      cfg.AdOAuthRedirectBaseURL,
		StateSecret:          cfg.EncryptionKey,
	})
}

func parseCSVEnvList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	seen := make(map[string]struct{}, len(parts))
	for _, part := range parts {
		value := strings.TrimSpace(part)
		if value == "" {
			continue
		}
		lower := strings.ToLower(value)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		result = append(result, value)
	}
	return result
}

func validateConfig() {
	parsedBaseURL, err := url.Parse(cfg.BaseURL)
	if err != nil || parsedBaseURL.Scheme == "" || parsedBaseURL.Host == "" {
		log.Fatal("FATAL: BASE_URL must be a valid absolute URL")
	}
	// Cache the platform's own host so redirect resolution can cheaply tell
	// platform traffic (default alias namespace) apart from custom-domain
	// traffic without a DB round-trip.
	basePlatformHost = strings.ToLower(parsedBaseURL.Hostname())
	if cfg.ForceHTTPS && parsedBaseURL.Scheme != "https" {
		log.Fatal("FATAL: BASE_URL must start with https:// when HTTPS enforcement is enabled")
	}
	if cfg.Env == "production" {
		// Template placeholders pass the length and emptiness checks below, so a
		// copied template would run with a JWT secret published in this repo:
		// anyone could mint a session for any user. Names only, never
		// values, in the message.
		if bad := productionSecretPlaceholders(os.Getenv); len(bad) > 0 {
			log.Fatalf("FATAL: %s still hold a template placeholder or published dev value; generate real secrets before starting in production",
				strings.Join(bad, ", "))
		}
		if strings.TrimSpace(cfg.AnalyticsIPSalt) == "" {
			log.Fatal("FATAL: ANALYTICS_IP_SALT is required in production")
		}
		// IP_SALT feeds hashValues, which produces rate-limit subjects and
		// anonymous fingerprints. Unsalted, those SHA-256 digests are trivially
		// reversible back to a source IP by brute-forcing the (small) input space.
		if strings.TrimSpace(cfg.IPSalt) == "" {
			log.Fatal("FATAL: IP_SALT is required in production")
		}
		if len(cfg.CORSOrigins) == 0 {
			log.Fatal("FATAL: CORS_ORIGINS must be set in production")
		}
		for _, origin := range cfg.CORSOrigins {
			if strings.TrimSpace(origin) == "*" {
				log.Fatal("FATAL: wildcard CORS is not allowed in production")
			}
			if !isValidCORSOrigin(origin) {
				log.Fatalf("FATAL: invalid CORS origin: %s", origin)
			}
		}
		if cfg.PasswordPepper == "" {
			log.Fatal("FATAL: PASSWORD_PEPPER is required in production")
		}
		// These two are the CSRF defence for every cookie-authenticated write,
		// operator console included. A stray "false" in an .env must not quietly
		// remove it in production.
		if !cfg.CSRFEnabled {
			log.Fatal("FATAL: CSRF_ENABLED=false is not allowed in production")
		}
		if !cfg.StrictOriginCheck {
			log.Fatal("FATAL: STRICT_ORIGIN_CHECK=false is not allowed in production")
		}
	}
	if cfg.TLSEnabled && (cfg.TLSCertFile == "" || cfg.TLSKeyFile == "") {
		log.Fatal("FATAL: both TLS_CERT_FILE and TLS_KEY_FILE are required when TLS_ENABLED=true")
	}
	if cfg.ForceHTTPS && cfg.Env == "production" && !cfg.TLSEnabled && !cfg.TrustedProxy {
		log.Fatal("FATAL: FORCE_HTTPS in production requires either TLS_ENABLED=true or TRUSTED_PROXY=true")
	}
	algo := strings.ToLower(strings.TrimSpace(cfg.PasswordHashAlgorithm))
	if algo != "" && algo != "bcrypt" && algo != "argon2" && algo != "argon2id" {
		log.Fatal("FATAL: PASSWORD_HASH_ALGORITHM must be one of: bcrypt, argon2id")
	}
	if len(cfg.CORSAllowedMethods) == 0 {
		cfg.CORSAllowedMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	}
	if len(cfg.CORSAllowedHeaders) == 0 {
		cfg.CORSAllowedHeaders = []string{"Content-Type", "Authorization", "X-Requested-With", "X-CSRF-Token"}
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if v == "" {
		return fallback
	}
	switch v {
	case "1", "true", "t", "yes", "y", "on":
		return true
	case "0", "false", "f", "no", "n", "off":
		return false
	default:
		return fallback
	}
}

func getEnvInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

func initLogger() {
	var c zap.Config
	if cfg.Env == "production" {
		c = zap.NewProductionConfig()
		c.Level = zap.NewAtomicLevelAt(zapcore.InfoLevel)
	} else {
		c = zap.NewDevelopmentConfig()
		c.Level = zap.NewAtomicLevelAt(zapcore.DebugLevel)
	}
	c.OutputPaths = []string{"stdout"}
	c.ErrorOutputPaths = []string{"stderr"}
	var err error
	logger, err = c.Build()
	if err != nil {
		panic("failed to init logger: " + err.Error())
	}
	// Make this logger the package-level default so internal packages
	// (events, workflows, conversions, ...) that call zap.L() log
	// instead of going to a no-op logger.
	zap.ReplaceGlobals(logger)
}

// bioAIProvider resolves which AI provider this deployment uses.
//
// BIO_AI_PROVIDER wins when set. Otherwise the provider is inferred from which key is
// present, so adding Azure credentials is enough to switch: the alternative is a
// deployment that has a working Azure key and still reports "missing ANTHROPIC_API_KEY",
// which reads as a broken feature rather than a missing setting.
func bioAIProvider() string {
	if v := strings.TrimSpace(os.Getenv("BIO_AI_PROVIDER")); v != "" {
		return v
	}
	if strings.TrimSpace(os.Getenv("AZURE_OPENAI_API_KEY")) != "" {
		return "azure"
	}
	return "anthropic"
}

// bioAIKey returns the key for the resolved provider.
//
// Kept beside bioAIProvider because the two must agree. Reading the wrong key for the
// selected provider is a 401 that looks like an invalid credential rather than a
// misconfiguration.
func bioAIKey() string {
	if azureAISelected() {
		return strings.TrimSpace(os.Getenv("AZURE_OPENAI_API_KEY"))
	}
	return strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
}

// azureAISelected mirrors the package-level provider check for use before
// bio.Configure has run.
func azureAISelected() bool {
	switch strings.ToLower(bioAIProvider()) {
	case "azure", "azure-openai", "azure_openai", "azureopenai", "foundry":
		return true
	}
	return false
}
