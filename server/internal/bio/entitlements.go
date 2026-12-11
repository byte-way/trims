package bio

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
)

// Plan entitlements for bio pages.
//
// Plans differ by limits, not by feature switches, the same as links during
// early access; branding is the one exception (see RequireBranding). Every limit
// is counted from the database on each check, never from a stored counter, so a
// missed decrement can never block a customer.

// Entitlements is what a workspace's plan allows on this surface.
type Entitlements struct {
	// Plan is the internal plan id, for phrasing an upgrade offer.
	Plan string

	// MaxPages caps published and draft pages together. 0 means unlimited. Drafts
	// count because a page reserves its slug, in a namespace shared with every short
	// link on the platform (migration 067).
	MaxPages int

	// AIGenerationsPerDay caps generate and edit calls together, since both are a
	// full model round trip. 0 means none allowed.
	AIGenerationsPerDay int

	// MaxActiveABTestsPerPage caps ab_test blocks on one page. 0 means none allowed.
	// A test with a declared winner does not count, so creators never have to delete
	// a finished test to start a new one.
	MaxActiveABTestsPerPage int

	// RequireBranding forces the "Powered by TRIMS" footer regardless of the schema.
	RequireBranding bool
}

// EntitlementsFor maps a plan to its bio limits. Free gets one page.
func EntitlementsFor(plan saas.Plan) Entitlements {
	switch strings.ToLower(plan.Name) {
	case "pro":
		return Entitlements{
			Plan: "pro", MaxPages: 3,
			AIGenerationsPerDay: 10, MaxActiveABTestsPerPage: 1,
			RequireBranding: false,
		}
	case "intermediate": // sold as Business
		return Entitlements{
			Plan: "intermediate", MaxPages: 10,
			AIGenerationsPerDay: 50, MaxActiveABTestsPerPage: 3,
			RequireBranding: false,
		}
	case "advanced": // sold as Premium
		return Entitlements{
			Plan: "advanced", MaxPages: 0,
			AIGenerationsPerDay: 200, MaxActiveABTestsPerPage: 10,
			RequireBranding: false,
		}
	default:
		// Free. AI is the one thing withheld, because every generation is a paid
		// model call and an unauthenticated-in-effect free tier calling it is a bill with no
		// revenue attached. Everything else is available, just capped.
		return Entitlements{
			Plan: "free", MaxPages: 1,
			AIGenerationsPerDay: 0, MaxActiveABTestsPerPage: 1,
			RequireBranding: true,
		}
	}
}

// Plan resolution

// planResolverFn overrides how a workspace's plan is found, for the Postgres
// integration tests, whose stub schema has no billing tables. It is nil in
// production, which means "resolve properly", and entitlements_test.go fails the
// build if an override ships.
var (
	planResolverMu sync.RWMutex
	planResolverFn func(context.Context, string) saas.Plan
)

// SetPlanResolver installs an alternative plan lookup. Tests only; nil restores the default.
func SetPlanResolver(fn func(context.Context, string) saas.Plan) {
	planResolverMu.Lock()
	planResolverFn = fn
	planResolverMu.Unlock()
}

func planResolver() func(context.Context, string) saas.Plan {
	planResolverMu.RLock()
	defer planResolverMu.RUnlock()
	return planResolverFn
}

// PlanForWorkspace resolves the plan that governs a workspace: the owner's, not
// the caller's, so one paying member cannot lift a workspace's limits and a free
// member still gets a paid workspace's limits. A workspace with no resolvable
// owner falls back to Free.
func PlanForWorkspace(ctx context.Context, workspaceID string) saas.Plan {
	if fn := planResolver(); fn != nil {
		return fn(ctx, workspaceID)
	}
	free := saas.PlanForName("free")
	if db.Pool == nil || strings.TrimSpace(workspaceID) == "" {
		return free
	}
	var ownerID string
	err := db.Pool.QueryRow(ctx,
		`SELECT owner_id::text FROM workspaces WHERE id = $1::uuid AND owner_id IS NOT NULL`,
		workspaceID).Scan(&ownerID)
	if err != nil || ownerID == "" {
		return free
	}
	// GetUserPlan is cached in process for PlanCacheTTL, so this is not a query per call.
	plan, err := saas.GetUserPlan(ctx, ownerID)
	if err != nil {
		return free
	}
	return plan
}

// EntitlementsForWorkspace is the convenience path used by the service layer.
func EntitlementsForWorkspace(ctx context.Context, workspaceID string) Entitlements {
	return EntitlementsFor(PlanForWorkspace(ctx, workspaceID))
}

// CheckAIAllowance reports whether a workspace may make another AI call. The
// handler calls it before the model round trip, which keeps billing out of the AI
// layer.
func CheckAIAllowance(ctx context.Context, workspaceID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	return checkAIQuota(ctx, workspaceID, EntitlementsForWorkspace(ctx, workspaceID))
}

// AIGenerationsUsed reports how many AI calls a workspace has made in the last 24
// hours. It counts attempts in bio_ai_generations, not saved versions, because
// the allowance bounds what the provider bills, and a failed attempt is billed
// too. The dashboard reads the same rows the limit counts.
func AIGenerationsUsed(ctx context.Context, workspaceID string) (int, error) {
	if db.Pool == nil {
		return 0, errors.New("database unavailable")
	}
	var n int
	err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*)
		  FROM bio_ai_generations
		 WHERE workspace_id = $1::uuid
		   AND created_at > NOW() - INTERVAL '24 hours'
	`, workspaceID).Scan(&n)
	return n, err
}

// RequireBrandingFor reports whether a workspace's plan forces the footer. It is
// resolved on each public page load rather than stored at publish time, so a
// downgrade brings the branding back.
func RequireBrandingFor(ctx context.Context, workspaceID string) bool {
	return EntitlementsForWorkspace(ctx, workspaceID).RequireBranding
}

// Limit errors

// ErrLimitReached reports that a plan limit blocked a request. The handler turns
// it into a 403 with the upgrade payload the frontend's upgrade modal listens
// for.
type ErrLimitReached struct {
	// Limit names what ran out, for the upgrade payload.
	Limit string
	// Plan is the plan that was in force.
	Plan string
	// Message is shown to the user.
	Message string
}

func (e *ErrLimitReached) Error() string { return e.Message }

func limitReached(limit, plan, message string) error {
	return &ErrLimitReached{Limit: limit, Plan: plan, Message: message}
}

// Enforcement

// checkPageQuota refuses a create that would exceed the plan's page count.
// Soft-deleted pages do not count.
func checkPageQuota(ctx context.Context, workspaceID string, ent Entitlements) error {
	if ent.MaxPages <= 0 {
		return nil
	}
	var n int
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM bio_pages
		 WHERE workspace_id = $1::uuid AND deleted_at IS NULL
	`, workspaceID).Scan(&n); err != nil {
		// A failed count must not become a free pass. Refusing on a database error would
		// block a legitimate create during a blip, so this allows it: over-granting one
		// page is recoverable, and the alternative is an outage on a paid action.
		return nil
	}
	if n < ent.MaxPages {
		return nil
	}
	return limitReached("bio_pages", ent.Plan,
		countPhrase(ent.MaxPages, "bio page", "bio pages")+
			" included on your plan. Delete one, or upgrade for more.")
}

// checkAIQuota refuses an AI call that would exceed the plan's daily allowance,
// counted from bio_ai_generations over a rolling 24 hours. A rolling window cannot
// be doubled by working either side of midnight.
func checkAIQuota(ctx context.Context, workspaceID string, ent Entitlements) error {
	if ent.AIGenerationsPerDay <= 0 {
		return limitReached("bio_ai", ent.Plan,
			"The AI page builder is available on paid plans. You can still build and edit pages by hand.")
	}
	n, err := AIGenerationsUsed(ctx, workspaceID)
	if err != nil {
		// Unlike the page count, a failed count here does refuse. This limit protects
		// spend on a third-party API, and failing open on it means an outage in our own
		// database becomes an uncapped bill somewhere else.
		return errors.New("could not check your AI allowance, please try again")
	}
	if n < ent.AIGenerationsPerDay {
		return nil
	}
	return limitReached("bio_ai", ent.Plan,
		countPhrase(ent.AIGenerationsPerDay, "AI generation a day", "AI generations a day")+
			" included on your plan. The allowance rolls forward as the day passes.")
}

// checkABTestQuota refuses a schema with more running tests than the plan
// allows. Tests with a declared winner do not count.
func checkABTestQuota(schema *PageSchema, ent Entitlements) error {
	active := 0
	for i := range schema.Sections {
		s := &schema.Sections[i]
		if s.Type != "ab_test" {
			continue
		}
		if w := s.StringProp("winnerId"); w == "a" || w == "b" {
			continue
		}
		active++
	}
	if active <= ent.MaxActiveABTestsPerPage {
		return nil
	}
	if ent.MaxActiveABTestsPerPage <= 0 {
		return limitReached("bio_ab_test", ent.Plan,
			"Split testing is available on paid plans.")
	}
	return limitReached("bio_ab_test", ent.Plan,
		countPhrase(ent.MaxActiveABTestsPerPage,
			"running split test per page", "running split tests per page")+
			" included on your plan. Declare a winner on one to start another.")
}

// countPhrase builds "One bio page is" or "Three bio pages are", choosing the
// verb with the noun. Small numbers are spelled out.
func countPhrase(n int, singular, plural string) string {
	if n == 1 {
		return "One " + singular + " is"
	}
	return numberWord(n) + " " + plural + " are"
}

func numberWord(n int) string {
	switch n {
	case 2:
		return "Two"
	case 3:
		return "Three"
	case 4:
		return "Four"
	case 5:
		return "Five"
	case 10:
		return "Ten"
	default:
		return strconv.Itoa(n)
	}
}
