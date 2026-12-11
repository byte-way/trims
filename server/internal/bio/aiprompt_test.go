package bio

import (
	"strconv"
	"strings"
	"testing"
)

// Prompt/validator drift.
//
// The failure this prevents is the nastiest one in the whole feature, because it reports
// nothing. Add a Phase 1 block and forget the prompt: the model never emits it, so a
// capability does not exist. Document a block the validator rejects, or one the
// renderer has no component for: the model emits it confidently, Validate discards the
// section or the renderer draws nothing, and the user sees a generated page with a hole
// in it. No error is raised anywhere, in either direction.
//
// So the prompt is not checked for being well written. It is checked for agreeing exactly
// with the three lists that decide what happens: the block registry, the theme
// vocabularies, and the limits.

// Every currently-implemented block must be documented, and nothing else may be.
func TestPromptDocumentsExactlyTheAvailableBlocks(t *testing.T) {
	available := map[string]bool{}
	for _, t := range AvailableBlockTypes(currentPhase) {
		available[t] = true
	}
	if len(available) == 0 {
		t.Fatal("no blocks are available at the current phase; the registry lookup is broken, not the prompt")
	}

	for typ := range available {
		if _, ok := blockDocs[typ]; !ok {
			t.Errorf("block %q is implemented but not described in the prompt, so the model will "+
				"never emit it and the capability silently does not exist", typ)
		}
	}
	for typ := range blockDocs {
		if !KnownBlockType(typ) {
			t.Errorf("the prompt describes %q, which is not in the block registry at all; "+
				"Validate will reject every page that uses it", typ)
			continue
		}
		if !available[typ] {
			t.Errorf("the prompt describes %q, which is gated to a later phase; the model will "+
				"emit it and Validate will refuse the whole page", typ)
		}
	}
}

// The rendered catalogue must name each type, not merely have a map entry.
func TestPromptTextListsEveryAvailableBlock(t *testing.T) {
	prompt := SystemPrompt(currentPhase)
	for _, typ := range AvailableBlockTypes(currentPhase) {
		if !strings.Contains(prompt, "## "+typ+"\n") {
			t.Errorf("block %q has a doc entry but does not appear in the rendered prompt", typ)
		}
	}
	// And a later-phase block must not leak in. product_grid is the canary now that
	// product itself is Phase 1: it is in the registry and Validate rejects it today.
	if strings.Contains(prompt, "## product_grid\n") {
		t.Error("a later-phase block appears in the Phase 1 prompt")
	}
	// Every documented block must state what it is for. "use:" is the cheapest defence
	// against a sensible block used in the wrong place, which is the most common
	// generation flaw.
	for _, typ := range AvailableBlockTypes(currentPhase) {
		i := strings.Index(prompt, "## "+typ+"\n")
		if i < 0 {
			continue
		}
		section := prompt[i:]
		if j := strings.Index(section[3:], "\n## "); j >= 0 {
			section = section[:j+3]
		}
		for _, required := range []string{"properties:", "use:"} {
			if !strings.Contains(section, required) {
				t.Errorf("block %q is missing %q in the prompt", typ, required)
			}
		}
	}
}

// Every fixed vocabulary the validator enforces must be spelled out. A value the model
// guesses outside these sets is replaced with a default, so the page comes back
// looking nothing like what was asked for, with no error.
func TestPromptListsTheEnforcedVocabularies(t *testing.T) {
	prompt := SystemPrompt(currentPhase)

	vocabs := map[string]map[string]bool{
		"theme.style":          validStyles,
		"theme.mode":           validModes,
		"theme.backgroundType": validBgTypes,
		"theme.spacing":        validSpacing,
		"theme.borderRadius":   validRadius,
		"theme.animation":      validAnimation,
		"font.weight":          validFontWeight,
	}
	for name, vocab := range vocabs {
		for value := range vocab {
			if !strings.Contains(prompt, `"`+value+`"`) {
				t.Errorf("%s accepts %q but the prompt never mentions it; the model cannot "+
					"choose a value it has not been told exists", name, value)
			}
		}
	}
}

// The social platform list must match the renderer's glyph table. An unlisted platform is
// skipped entirely by SocialIconsBlock, so naming one here produces an invisible row.
func TestPromptSocialPlatformsAreRenderable(t *testing.T) {
	// Mirrors SOCIAL_PATHS in src/components/bio/blocks/link-blocks.tsx. Duplicated
	// across the language boundary, which is exactly why it is asserted here rather than
	// trusted: a platform added to one side and not the other renders nothing.
	renderable := map[string]bool{
		"instagram": true, "tiktok": true, "youtube": true, "twitter": true,
		"linkedin": true, "github": true, "spotify": true, "facebook": true,
		"discord": true, "twitch": true, "telegram": true, "email": true, "website": true,
	}
	if len(socialPlatforms) != len(renderable) {
		t.Errorf("the prompt lists %d platforms, the renderer has glyphs for %d",
			len(socialPlatforms), len(renderable))
	}
	for _, p := range socialPlatforms {
		if !renderable[p] {
			t.Errorf("the prompt offers %q but the renderer has no glyph for it, so that icon "+
				"renders nothing at all", p)
		}
	}
}

// The stated limits must be the enforced limits. A prompt that says 40 sections while the
// validator allows 60, or vice versa, either wastes capacity or fails whole generations.
func TestPromptStatesTheRealLimits(t *testing.T) {
	prompt := SystemPrompt(currentPhase)
	for name, want := range map[string]string{
		"MaxSections":   strconv.Itoa(MaxSections),
		"MaxTitleLen":   strconv.Itoa(MaxTitleLen),
		"MaxDescLen":    strconv.Itoa(MaxDescLen),
		"SchemaVersion": SchemaVersion,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the prompt does not state %s (%s), so the model is guessing at it", name, want)
		}
	}
}

// The prompt must tell the model the things that make output usable rather than merely
// valid. Each of these corresponds to a real generation failure: invented prices,
// fabricated URLs that 404, image blocks referencing ids that do not exist, and the
// twenty-link page nobody taps.
func TestPromptCarriesTheRulesThatMatter(t *testing.T) {
	prompt := SystemPrompt(currentPhase)
	required := map[string]string{
		"no invented facts":     "Do not invent facts",
		"no invented URLs":      "Never invent a URL",
		"no invented asset ids": "Never invent an assetId",
		"block count guidance":  "five and nine",
		"JSON only":             "single JSON object",
		"no id field":           `Do not emit "id"`,
		"colour screening":      "A colour may not contain a semicolon",
		"allowed URL schemes":   "mailto:",
		"auto short links":      "tracked TRIMS short link",
	}
	for name, snippet := range required {
		if !strings.Contains(prompt, snippet) {
			t.Errorf("the prompt is missing the %s rule (looked for %q)", name, snippet)
		}
	}
}

// The prefix must contain nothing request-specific. Anything varying here moves the
// prompt-cache breakpoint and forfeits the discount on the whole prefix.
func TestSystemPromptContainsNoRequestData(t *testing.T) {
	prompt := SystemPrompt(currentPhase)
	for _, leak := range []string{"<<<BRIEF", "<<<INSTRUCTION", "CURRENT PAGE:"} {
		if strings.Contains(prompt, leak) {
			t.Errorf("the cacheable prefix contains %q, which belongs in a per-request turn", leak)
		}
	}
}

// A repair turn must quote the validator verbatim. Paraphrasing loses the path, and the
// path is what lets one retry fix the problem.
func TestRepairTurnQuotesTheValidator(t *testing.T) {
	turn := RepairUserTurn([]ValidationError{
		{Path: "sections[3].type", Message: "unknown block type carousel"},
		{Path: "theme.accent", Message: "colour value contains disallowed characters"},
	})
	for _, want := range []string{"sections[3].type", "unknown block type carousel", "theme.accent"} {
		if !strings.Contains(turn, want) {
			t.Errorf("repair turn does not include %q", want)
		}
	}
	if !strings.Contains(turn, "Do not change anything the list does not mention") {
		t.Error("the repair turn does not scope the fix, so the model may rewrite the whole page")
	}
}

// Without asset ids, image blocks are impossible, and the prompt must say so rather than
// leaving the model to invent an id that resolves to nothing.
func TestGenerateTurnStatesAssetAvailability(t *testing.T) {
	none := GenerateUserTurn(GenerateRequest{Brief: "a page"})
	if !strings.Contains(none, "do not use blocks that need an assetId") {
		t.Error("with no assets available the turn does not rule out asset-bearing blocks")
	}
	some := GenerateUserTurn(GenerateRequest{Brief: "a page", AssetIDs: []string{"a1", "a2"}})
	if !strings.Contains(some, "a1, a2") || !strings.Contains(some, "use only these") {
		t.Error("available asset ids were not offered to the model")
	}
}
