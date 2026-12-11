package bio

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/saas"
)

// Plan entitlements.
//
// The limits themselves are business numbers and not very interesting to assert. What is
// worth protecting is the shape of the enforcement:
//
//   * limits must be monotonic across tiers, or a customer pays more for less
//   * a limit must surface as an upgrade offer, not as a fault
//   * a concluded A/B test must not consume the running-test allowance
//   * the branding control must be wired, which it was not

func TestEntitlementsAreMonotonicAcrossTiers(t *testing.T) {
	// Plan ids in ascending price order. "intermediate" is sold as Business and "advanced"
	// as Premium; the ids are historical, see saas.planDisplayName.
	tiers := []string{"free", "pro", "intermediate", "advanced"}
	prev := EntitlementsFor(saas.PlanForName(tiers[0]))

	for _, name := range tiers[1:] {
		cur := EntitlementsFor(saas.PlanForName(name))

		// 0 means unlimited for MaxPages, so it is the top of the order rather than the
		// bottom. Compared explicitly, because a naive >= would read "unlimited" as the
		// smallest possible allowance and pass while the plan gave nothing.
		if !atLeastPages(cur.MaxPages, prev.MaxPages) {
			t.Errorf("%s allows %d pages, less than the tier below it (%d)",
				name, cur.MaxPages, prev.MaxPages)
		}
		if cur.AIGenerationsPerDay < prev.AIGenerationsPerDay {
			t.Errorf("%s allows %d AI calls a day, fewer than the tier below it (%d)",
				name, cur.AIGenerationsPerDay, prev.AIGenerationsPerDay)
		}
		if cur.MaxActiveABTestsPerPage < prev.MaxActiveABTestsPerPage {
			t.Errorf("%s allows %d running tests, fewer than the tier below it (%d)",
				name, cur.MaxActiveABTestsPerPage, prev.MaxActiveABTestsPerPage)
		}
		if cur.RequireBranding && !prev.RequireBranding {
			t.Errorf("%s forces branding while the cheaper tier below it does not", name)
		}
		prev = cur
	}
}

func atLeastPages(cur, prev int) bool {
	if cur == 0 {
		return true // unlimited
	}
	if prev == 0 {
		return false // the cheaper tier was unlimited and this one is not
	}
	return cur >= prev
}

// Free must get a real page and no AI. The page is the product; the AI call is money we
// spend, and an unpaid tier calling it is a bill with no revenue attached.
func TestFreePlanShape(t *testing.T) {
	e := EntitlementsFor(saas.PlanForName("free"))
	if e.MaxPages != 1 {
		t.Errorf("free allows %d pages, want 1", e.MaxPages)
	}
	if e.AIGenerationsPerDay != 0 {
		t.Errorf("free allows %d AI calls a day; every one is a paid model call",
			e.AIGenerationsPerDay)
	}
	if !e.RequireBranding {
		t.Error("free does not require branding, so the free tier gives away the one thing " +
			"that makes it worth serving")
	}
	// An unknown or empty plan name must land on free, not on something permissive.
	for _, name := range []string{"", "enterprise", "gibberish"} {
		if got := EntitlementsFor(saas.PlanForName(name)).Plan; got != "free" {
			t.Errorf("plan %q resolved to entitlements for %q, want free", name, got)
		}
	}
}

// A paid plan must be able to remove the footer, or the field is decorative.
func TestPaidPlansDoNotRequireBranding(t *testing.T) {
	for _, name := range []string{"pro", "intermediate", "advanced"} {
		if EntitlementsFor(saas.PlanForName(name)).RequireBranding {
			t.Errorf("%s still forces the TRIMS footer", name)
		}
	}
}

// A/B test allowance

func abTestPage(n int, withWinner int) *PageSchema {
	p := DefaultSchema("Test")
	for i := 0; i < n; i++ {
		s := abSection(50, "")
		s.ID = "ab" + strconv.Itoa(i)
		if i < withWinner {
			s.Props["winnerId"] = "a"
		}
		p.Sections = append(p.Sections, s)
	}
	return &p
}

func TestABTestQuotaCountsOnlyRunningTests(t *testing.T) {
	pro := EntitlementsFor(saas.PlanForName("pro")) // one running test

	if err := checkABTestQuota(abTestPage(1, 0), pro); err != nil {
		t.Fatalf("one running test was refused on Pro: %v", err)
	}
	if err := checkABTestQuota(abTestPage(2, 0), pro); err == nil {
		t.Error("two running tests were allowed on a one-test plan")
	}
	// A concluded test is serving one variant to everyone: it is a link with a record
	// attached. Counting it would force a creator to delete what they learned in order to
	// try something new.
	if err := checkABTestQuota(abTestPage(4, 3), pro); err != nil {
		t.Errorf("three concluded tests plus one running was refused: %v", err)
	}
	if err := checkABTestQuota(abTestPage(5, 3), pro); err == nil {
		t.Error("two running tests were allowed alongside three concluded ones")
	}
	// A page with no tests at all must never be refused.
	if err := checkABTestQuota(abTestPage(0, 0), pro); err != nil {
		t.Errorf("a page with no split tests was refused: %v", err)
	}
}

// A limit must be recognisable as a limit, so the handler can answer with an upgrade offer
// rather than a generic failure. errors.As is what the handler uses, so that is what is
// tested.
func TestLimitErrorsCarryAnUpgradePayload(t *testing.T) {
	err := checkABTestQuota(abTestPage(3, 0), EntitlementsFor(saas.PlanForName("pro")))
	if err == nil {
		t.Fatal("expected a limit error")
	}
	var limit *ErrLimitReached
	if !errors.As(err, &limit) {
		t.Fatalf("a plan limit is not an *ErrLimitReached (%T), so the handler would report it "+
			"as a fault and the customer would think the product is broken", err)
	}
	if limit.Limit == "" {
		t.Error("the limit has no name, so the upgrade modal cannot say what ran out")
	}
	if limit.Plan == "" {
		t.Error("the limit does not record the plan in force")
	}
	if limit.Message == "" || !strings.Contains(limit.Message, "plan") {
		t.Errorf("message %q does not explain what happened", limit.Message)
	}
}

// The branding control.
//
// showPoweredBy is forced true for free plans server-side, by the public renderer's override;
// otherwise any workspace on any plan could remove the footer by setting one boolean to false
// in a schema it fully controls.
//
// The assertions below are about the wiring rather than the value, because the value in the
// type says nothing about whether the renderer applies it.

func TestPublicRendererReceivesTheBrandingOverride(t *testing.T) {
	raw, err := os.ReadFile("../../../web/src/app/bio-render/[slug]/page.tsx")
	if err != nil {
		t.Skipf("cannot read the public render route: %v", err)
	}
	src := string(raw)

	// The renderer must be handed the server's answer. Without this line the schema's own
	// boolean is the only input and the plan is irrelevant.
	if !strings.Contains(src, "forcePoweredBy={page.forcePoweredBy}") {
		t.Error("the public render route does not pass forcePoweredBy to SchemaRenderer, so a " +
			"free-plan page removes the TRIMS footer by editing its own schema")
	}

	rendererRaw, err := os.ReadFile("../../../web/src/components/bio/schema-renderer.tsx")
	if err != nil {
		t.Skipf("cannot read the renderer: %v", err)
	}
	renderer := string(rendererRaw)
	// An OR, never a replacement: a paid plan may switch the footer off, a free one may not.
	// If this became a ternary or an override the free tier would be able to opt out again.
	if !strings.Contains(renderer, "Boolean(forcePoweredBy) || Boolean(schema?.footer?.showPoweredBy)") {
		t.Error("the renderer no longer ORs the server override with the schema preference; a " +
			"replacement in either direction lets one side win when it should not")
	}
}

// The plan-resolver seam must be off unless a test turns it on.
//
// It exists so the Postgres suite does not need billing fixtures, and it is the one thing in
// this package that can switch billing off wholesale. This asserts the default, so shipping
// with an override installed fails the build rather than quietly running every workspace on
// whatever the override returns.
//
// Runs before the Postgres suite's setup installs its own, because Go runs tests in source
// order within a file and this file is not that one, but the stub is also removed in that
// suite's cleanup, so the assertion holds either way.
func TestPlanResolverIsNotOverriddenByDefault(t *testing.T) {
	if planResolver() != nil {
		t.Fatal("a plan resolver override is installed outside a test that set it; billing on " +
			"this surface would be whatever the override says")
	}
}

// The public payload must carry the field, or the frontend has nothing to pass.
func TestPublicPageCarriesTheBrandingFlag(t *testing.T) {
	// Compile-time in effect: the field must exist with a JSON name the frontend reads.
	p := PublicPage{ForcePoweredBy: true}
	if !p.ForcePoweredBy {
		t.Fatal("PublicPage.ForcePoweredBy does not round-trip")
	}
	raw, err := os.ReadFile("../../../web/src/lib/bio/schema.ts")
	if err != nil {
		t.Skipf("cannot read the TypeScript schema: %v", err)
	}
	if !strings.Contains(string(raw), "forcePoweredBy") {
		t.Error("PublicBioPage in TypeScript has no forcePoweredBy field, so the render route " +
			"cannot read what the server sent")
	}
}
