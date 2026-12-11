// Package bio implements Bio Pages, the link-in-bio and AI landing page builder.
//
// Bio Pages is an upcoming feature: it is not released on trims.app, the web app
// has no screens for it yet, and its routes are registered only when
// BIO_PAGES_ENABLED=true. Expect its API and tables to change.
//
// Its tables are prefixed bio_ and its routes live under /api/v1/bio/. Its one
// link to link management is that every link on a bio page is created as a TRIMS
// short link. The source of truth is bio_page_versions.schema_json; versions are
// immutable, so a revert moves a pointer.
package bio

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Config is the deployment-level configuration for the bio surface.
type Config struct {
	// AIModel is the model id used for page generation and editing. It has no
	// default, so an unset model disables AI generation with a clear reason (see
	// AIEnabled). On Azure OpenAI it is the deployment name, which no default could
	// guess.
	AIModel string
	// AIProvider selects the transport. "azure" for Azure OpenAI, anything else
	// (including empty) for Anthropic, which keeps existing deployments unchanged.
	AIProvider string
	// AIAPIKey is the provider key. Absent disables AI generation.
	AIAPIKey string
	// AIEndpoint is the Azure OpenAI resource endpoint. Unused by Anthropic, which has
	// one fixed origin; required by Azure, where every resource has its own host.
	AIEndpoint string
	// AIMaxTokens bounds a generation response. A page schema is a few thousand
	// tokens; a large ceiling only buys a larger bill on a runaway response.
	AIMaxTokens int
	// AIReasoningEffort is the reasoning budget: "none", "minimal", "low", "medium"
	// or "high". It is a cost control: reasoning tokens bill as output, which already
	// dominates the cost of generating a whole page schema. Empty sends nothing,
	// because not every deployment accepts the field.
	AIReasoningEffort string

	// AssetsCDNURL is the public origin uploaded assets are served from.
	AssetsCDNURL string

	// PublicOrigin is where published bio pages are served from. Every absolute bio
	// URL is built from it, and slugs are stored bare, so moving pages to their own
	// domain is a configuration change.
	PublicOrigin string

	// ShortLinkOrigin is where short links are served from. Used only to derive
	// SharedNamespace; nothing else should read it.
	ShortLinkOrigin string

	// Enabled is the master feature flag for the whole surface.
	Enabled bool
	// AIEnabledFlag gates AI generation separately, so the builder can ship with
	// manual editing while the AI half is still being validated.
	AIEnabledFlag bool
}

var (
	cfgMu sync.RWMutex
	cfg   Config

	// reservedAliasChecker is injected by internal/app at startup, so the reserved
	// words live only in internal/app (reservedAliasSegments), where a test keeps
	// them in step with the frontend.
	reservedAliasChecker func(string) bool
)

// Configure installs the deployment configuration. Called once at startup.
func Configure(c Config) {
	cfgMu.Lock()
	cfg = c
	cfgMu.Unlock()
}

// SetReservedAliasChecker wires in the platform's reserved-word test.
func SetReservedAliasChecker(fn func(string) bool) {
	cfgMu.Lock()
	reservedAliasChecker = fn
	cfgMu.Unlock()
}

func current() Config {
	cfgMu.RLock()
	defer cfgMu.RUnlock()
	return cfg
}

// Enabled reports whether the bio surface is switched on for this deployment.
func Enabled() bool { return current().Enabled }

// AIModel returns the configured model id, or "".
func AIModel() string { return strings.TrimSpace(current().AIModel) }

// AIReasoningEffort returns the configured reasoning budget, or "" to send none.
func AIReasoningEffort() string { return strings.TrimSpace(current().AIReasoningEffort) }

// AIEnabled reports whether AI generation can run, and if not, names the missing
// variable for the operator.
func AIEnabled() (bool, string) {
	c := current()
	if !c.Enabled {
		return false, "Bio Pages is disabled on this deployment (BIO_PAGES_ENABLED)"
	}
	if !c.AIEnabledFlag {
		return false, "the AI builder is disabled on this deployment (BIO_AI_ENABLED)"
	}
	// The reason has to name the variable for the configured provider. Reporting a
	// missing ANTHROPIC_API_KEY on an Azure deployment sends the operator to set a
	// variable that deployment does not read.
	if azureProvider(c.AIProvider) {
		if strings.TrimSpace(c.AIAPIKey) == "" {
			return false, "server is missing AZURE_OPENAI_API_KEY"
		}
		if strings.TrimSpace(c.AIEndpoint) == "" {
			return false, "server is missing AZURE_OPENAI_ENDPOINT"
		}
		if _, err := AzureChatURL(c.AIEndpoint); err != nil {
			return false, "AZURE_OPENAI_ENDPOINT is not usable: " + err.Error()
		}
	} else if strings.TrimSpace(c.AIAPIKey) == "" {
		return false, "server is missing ANTHROPIC_API_KEY"
	}
	if strings.TrimSpace(c.AIModel) == "" {
		// Explicitly not defaulted. See Config.AIModel.
		return false, "server has no AI model configured (BIO_AI_MODEL)"
	}
	return true, ""
}

// azureProvider reports whether the configured provider is Azure OpenAI. It
// accepts the common spellings, since a typo would select the other
// provider.
func azureProvider(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "azure", "azure-openai", "azure_openai", "azureopenai", "foundry":
		return true
	}
	return false
}

// AIProviderIsAzure reports whether this deployment is configured for Azure OpenAI.
func AIProviderIsAzure() bool { return azureProvider(current().AIProvider) }

// PublicOrigin returns the configured origin for published pages, without a
// trailing slash. It is empty when unconfigured, and callers must not substitute
// a default.
func PublicOrigin() string {
	return strings.TrimRight(strings.TrimSpace(current().PublicOrigin), "/")
}

// PublicHost returns just the hostname of the public origin, for display.
func PublicHost() string {
	o := PublicOrigin()
	o = strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://")
	if i := strings.IndexAny(o, "/:"); i >= 0 {
		o = o[:i]
	}
	return o
}

// PublicURL builds the public address of a page from its slug. It is the only
// place a bio page's absolute URL is built.
func PublicURL(slug string) string {
	origin := PublicOrigin()
	if origin == "" {
		// Returns a relative path rather than inventing a host, so a missing origin shows
		// up as a visibly wrong link instead of a hardcoded domain.
		return "/" + slug
	}
	return origin + "/" + slug
}

// SharedNamespace reports whether bio slugs and short-link aliases share a URL
// namespace, that is, whether both are served from the same origin. It is derived
// from the two origins so it cannot disagree with them. With the short-link
// origin unknown it returns true: an unneeded rejection is visible, a missed
// collision is not.
func SharedNamespace() bool {
	c := current()
	bioHost := hostOf(c.PublicOrigin)
	linkHost := hostOf(c.ShortLinkOrigin)
	if bioHost == "" || linkHost == "" {
		return true
	}
	return strings.EqualFold(bioHost, linkHost)
}

func hostOf(origin string) string {
	o := strings.TrimSpace(origin)
	o = strings.TrimPrefix(strings.TrimPrefix(o, "https://"), "http://")
	if i := strings.IndexAny(o, "/:"); i >= 0 {
		o = o[:i]
	}
	// www is not a different namespace from the apex for this purpose.
	return strings.TrimPrefix(strings.ToLower(o), "www.")
}

// Slugs

// slugRegex matches the platform's alias charset (letters, numbers, hyphens and
// underscores), because slugs and aliases can share one path namespace.
var slugRegex = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// Slug length bounds, matching validateAlias.
const (
	SlugMinLen = 3
	SlugMaxLen = 50
)

// ErrSlugReserved reports a slug that names an existing TRIMS page.
var ErrSlugReserved = errors.New("slug is reserved")

// ValidateSlug checks a user-supplied slug against the platform's path rules.
// Collisions with existing links and pages are enforced by the database
// (migration 067), which two concurrent application checks could not guarantee.
func ValidateSlug(slug string) error {
	s := strings.TrimSpace(slug)
	if len(s) < SlugMinLen || len(s) > SlugMaxLen {
		return fmt.Errorf("slug must be %d-%d characters", SlugMinLen, SlugMaxLen)
	}
	if !slugRegex.MatchString(s) {
		return errors.New("slug can only contain letters, numbers, hyphens, and underscores")
	}
	// Reserved words come from the injected platform list. Without a checker the slug
	// is refused, since a reserved slug would never resolve.
	cfgMu.RLock()
	checker := reservedAliasChecker
	cfgMu.RUnlock()
	if checker == nil {
		return errors.New("slug validation unavailable")
	}
	if checker(strings.ToLower(s)) {
		return fmt.Errorf("%w: '%s' names an existing TRIMS page", ErrSlugReserved, s)
	}
	return nil
}

// NormalizeSlug lowercases and trims a slug for storage and comparison, because
// trims.app/John and trims.app/john are the same path.
func NormalizeSlug(slug string) string {
	return strings.ToLower(strings.TrimSpace(slug))
}
