package bio

import (
	"encoding/json"
	"strings"
	"testing"
)

// Social proof blocks.
//
// These hold arrays of AI-authored prose, which is a shape nothing else in the schema had.
// A model that loses the plot emits two hundred testimonials: unreadable as a page, close to
// MaxSchemaBytes as a row, and a list the renderer walks on every single request. So the
// interesting behaviour is the trimming, and specifically that it trims rather than rejects.

func newSocialProofSchema(t *testing.T, sec Section) PageSchema {
	t.Helper()
	SetReservedAliasChecker(func(string) bool { return false })
	s := DefaultSchema("Proof")
	s.Sections = append(s.Sections, sec)
	return s
}

// Over-long lists are trimmed in place and the page still saves. Failing the whole
// generation over a long tail would cost the user everything the model got right.
func TestValidateTrimsOverlongLists(t *testing.T) {
	cases := []struct {
		blockType string
		listKey   string
		max       int
	}{
		{"testimonials", "testimonials", MaxTestimonials},
		{"faq", "items", MaxFAQItems},
	}

	for _, c := range cases {
		items := make([]any, 0, c.max+25)
		for i := 0; i < c.max+25; i++ {
			items = append(items, map[string]any{
				"author": "A", "content": "quote", "question": "Q", "answer": "A",
			})
		}
		s := newSocialProofSchema(t, Section{
			Type: c.blockType, Visible: true,
			Props: map[string]any{c.listKey: items},
		})

		if err := s.Validate(currentPhase); err != nil {
			t.Errorf("%s: an over-long list was REJECTED rather than trimmed (%v). The user "+
				"loses everything the model got right.", c.blockType, err)
			continue
		}
		got, _ := s.Sections[len(s.Sections)-1].Props[c.listKey].([]any)
		if len(got) != c.max {
			t.Errorf("%s: list trimmed to %d, want the cap of %d", c.blockType, len(got), c.max)
		}
	}
}

// A list at or under the cap is left exactly as it arrived.
func TestValidateLeavesShortListsAlone(t *testing.T) {
	s := newSocialProofSchema(t, Section{
		Type: "testimonials", Visible: true,
		Props: map[string]any{
			"testimonials": []any{
				map[string]any{"author": "Ada", "content": "Changed how I work.", "rating": float64(5)},
				map[string]any{"author": "Bo", "content": "Worth it."},
			},
		},
	})
	if err := s.Validate(currentPhase); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	got, _ := s.Sections[len(s.Sections)-1].Props["testimonials"].([]any)
	if len(got) != 2 {
		t.Fatalf("a two-entry list became %d entries", len(got))
	}
	first, _ := got[0].(map[string]any)
	if first["author"] != "Ada" || first["rating"] != float64(5) {
		t.Errorf("entry was altered: %v", first)
	}
}

// A list prop that is not a list is removed rather than left in place. The renderer would
// ignore it, but leaving it means it survives every future round trip and every export.
func TestValidateDropsMalformedListProps(t *testing.T) {
	for _, bad := range []any{"not a list", float64(3), map[string]any{"a": 1}} {
		s := newSocialProofSchema(t, Section{
			Type: "faq", Visible: true,
			Props: map[string]any{"items": bad},
		})
		if err := s.Validate(currentPhase); err != nil {
			t.Errorf("a malformed items prop was rejected rather than dropped: %v", err)
			continue
		}
		if _, present := s.Sections[len(s.Sections)-1].Props["items"]; present {
			t.Errorf("a malformed items prop (%T) was kept in the stored schema", bad)
		}
	}
}

// All four are usable now, and the announcement's CTA is a tracked link like any other
// destination, that is what keeps a banner click attributable.
func TestSocialProofBlocksAvailableAndTracked(t *testing.T) {
	available := map[string]bool{}
	for _, b := range AvailableBlockTypes(currentPhase) {
		available[b] = true
	}
	for _, typ := range []string{"testimonials", "faq", "quote", "announcement"} {
		if !available[typ] {
			t.Errorf("%s is not available at phase %d, so the builder would offer a block "+
				"Validate then refuses", typ, currentPhase)
		}
	}

	if got := BlockURLProp("announcement"); got != "ctaUrl" {
		t.Errorf("BlockURLProp(announcement) = %q, want ctaUrl. Without it the banner's CTA "+
			"is not turned into a TRIMS short link and the click is unattributable.", got)
	}
	// The others carry no destination, so they must not claim a URL prop: provisionLinks
	// would look for one and find nothing.
	for _, typ := range []string{"testimonials", "faq", "quote"} {
		if got := BlockURLProp(typ); got != "" {
			t.Errorf("BlockURLProp(%s) = %q, want empty", typ, got)
		}
	}
}

// An announcement CTA is user-supplied and lands in an href, so it goes through the same
// scheme screening as every other destination.
func TestAnnouncementCTAIsScreened(t *testing.T) {
	s := newSocialProofSchema(t, Section{
		Type: "announcement", Visible: true,
		Props: map[string]any{"text": "Launch", "ctaUrl": "javascript:alert(1)"},
	})
	if err := s.Validate(currentPhase); err == nil {
		t.Fatal("a javascript: announcement CTA was accepted")
	}
}

// Round-tripping must preserve the nested records, since the loose Props bag is the only
// thing holding them.
func TestSocialProofRoundTrip(t *testing.T) {
	s := newSocialProofSchema(t, Section{
		Type: "faq", Visible: true,
		Props: map[string]any{
			"title": "Common questions",
			"items": []any{
				map[string]any{"question": "How long?", "answer": "Six weeks."},
			},
		},
	})
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back PageSchema
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	sec := back.Sections[len(back.Sections)-1]
	items, _ := sec.Props["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("items round-tripped to %v", sec.Props["items"])
	}
	first, _ := items[0].(map[string]any)
	if first["question"] != "How long?" || first["answer"] != "Six weeks." {
		t.Errorf("record altered by the round trip: %v", first)
	}
}

// The prompt must warn against inventing testimonials. This is the one block where a
// plausible hallucination is a false endorsement attributed to a named person, which the
// page owner is the one held to.
func TestPromptForbidsInventedTestimonials(t *testing.T) {
	prompt := SystemPrompt(currentPhase)
	i := strings.Index(prompt, "## testimonials\n")
	if i < 0 {
		t.Fatal("testimonials is not documented in the prompt")
	}
	section := prompt[i:]
	if j := strings.Index(section[3:], "\n## "); j >= 0 {
		section = section[:j+3]
	}
	for _, required := range []string{"Never write a testimonial", "never invent a name"} {
		if !strings.Contains(section, required) {
			t.Errorf("the testimonials guidance is missing %q; the model will happily write "+
				"a convincing quote and attribute it to somebody who never said it", required)
		}
	}
}
