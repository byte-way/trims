package bio

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The page schema.
//
// Why this is parsed loosely and validated strictly. A page is an ordered list of
// heterogeneous blocks, so Section keeps its properties as a raw map rather than 40
// Go structs in a union. That is a deliberate trade: the renderer only renders block
// types it recognises, so an unknown type is inert rather than dangerous, and adding a
// block type does not require a schema migration.
//
// The strictness lives in Validate, which is the security boundary. AI output is
// untrusted input, it arrives from a model that can be steered by whatever a user
// typed, so nothing reaches the database until it has been through here.

// SchemaVersion is the current schema format.
const SchemaVersion = "1.0"

// PageSchema is a complete bio page.
type PageSchema struct {
	Version  string    `json:"version"`
	Theme    Theme     `json:"theme"`
	Meta     Meta      `json:"meta"`
	Sections []Section `json:"sections"`
	Footer   Footer    `json:"footer"`
}

// Theme drives the public page's appearance.
//
// Colour only, never shape. The public page uses the TRIMS design primitives for
// radius, spacing, type scale and transitions; the theme feeds scoped CSS variables
// whose defaults are the TRIMS palette. So a themed page changes colour and stays
// recognisably part of the same product. Style/Spacing/BorderRadius select from fixed
// vocabularies rather than accepting raw CSS for the same reason.
type Theme struct {
	Style          string `json:"style"`
	Mode           string `json:"mode"`
	Background     string `json:"background"`
	BackgroundType string `json:"backgroundType"`
	// BackgroundStops are the colours a gradient is built from. The gradient string itself
	// is never stored or accepted.
	//
	// This is the whole reason gradients are safe here. A raw "linear-gradient(...)" value
	// would have to be let through safeColor, which exists to stop a string escaping an
	// inline style attribute, and a gradient legitimately contains parentheses and commas,
	// so the check could no longer tell a gradient from an injection. Storing only the
	// stops means the page composes the gradient from values that are still plain colours,
	// and the shape of the gradient stays ours.
	//
	// Capped at three: beyond that a background stops reading as a background.
	BackgroundStops   []string `json:"backgroundStops,omitempty"`
	BackgroundAssetID string   `json:"backgroundAssetId,omitempty"`
	// Pattern selects one decorative backdrop from a fixed renderer-owned vocabulary.
	// It is a name, never CSS. Templates need art direction beyond a flat gradient, but
	// allowing a creator or model to supply background-image would reopen the exact CSS
	// injection surface BackgroundStops was designed to avoid.
	Pattern string `json:"pattern,omitempty"`
	// TypeScale sets the typographic range of the page.
	//
	// The single largest lever on whether a page reads as designed. A 480px column with
	// 22px headings is a link list; the same content with a 56px display headline is an
	// editorial page. Keeping it in the schema lets each page set its own weight
	// instead of the components fixing one for all.
	TypeScale string `json:"typeScale,omitempty"`
	// Layout is the page's composition mode, and the default width every section
	// inherits unless it overrides.
	//
	//   "stack"     one narrow centred column: the classic link-in-bio
	//   "editorial" a wider, left-aligned measure for long-form authority
	//   "cinematic" full-bleed bands with contained text inside them
	//
	// This is what makes two pages differ in shape rather than only in colour.
	Layout        string `json:"layout,omitempty"`
	Accent        string `json:"accent"`
	Text          string `json:"text"`
	TextSecondary string `json:"textSecondary"`
	Surface       string `json:"surface"`
	Border        string `json:"border"`
	Font          Font   `json:"font"`
	Spacing       string `json:"spacing"`
	BorderRadius  string `json:"borderRadius"`
	Animation     string `json:"animation"`
	// CustomCSS is Pro-only and is not rendered as a stylesheet by default. Arbitrary
	// CSS on a page served from trims.app can restyle anything on the origin, so it is
	// stored but gated and sanitised at render time, never trusted from here.
	CustomCSS string `json:"customCSS,omitempty"`
}

type Font struct {
	Heading string `json:"heading"`
	Body    string `json:"body"`
	Weight  string `json:"weight"`
}

type Meta struct {
	Title          string `json:"title"`
	Description    string `json:"description"`
	OGImageAssetID string `json:"ogImageAssetId,omitempty"`
	Favicon        string `json:"favicon,omitempty"`
}

type Footer struct {
	// ShowPoweredBy is the creator's preference, not the rule.
	//
	// It arrives from a client and from AI output, so it cannot be the control. The control
	// is PublicPage.ForcePoweredBy, resolved from the owner's plan on the public read; the
	// renderer ORs the two, so a paid plan may switch this off and a free one may not.
	ShowPoweredBy bool         `json:"showPoweredBy"`
	CustomText    string       `json:"customText,omitempty"`
	Links         []FooterLink `json:"links,omitempty"`
}

type FooterLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Section is one block. Props holds the type-specific fields.
type Section struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Visible bool   `json:"visible"`

	// Populated by the service when a block carrying a URL is saved: every such block
	// gets a TRIMS short link so the bio page is instrumented without the user doing
	// anything. This is the integration point with link management.
	TrimsLinkID   string `json:"trimsLinkId,omitempty"`
	TrimsShortURL string `json:"trimsShortUrl,omitempty"`
	// TrimsLinkURL is the destination the short link currently points at.
	//
	// Stored so a save that did not touch this block's URL does no database work. Without
	// it, every autosave would re-issue a statement per link block, and the editor
	// autosaves on a 1.2 second pause, so a page with twenty links would generate
	// twenty writes every time somebody paused while typing a heading.
	TrimsLinkURL string `json:"trimsLinkUrl,omitempty"`

	Padding    *Padding `json:"padding,omitempty"`
	Background string   `json:"background,omitempty"`

	// Props carries everything type-specific. Kept raw so an unrecognised block type
	// round-trips without loss instead of being emptied.
	Props map[string]any `json:"-"`
}

type Padding struct {
	Top    int `json:"top"`
	Bottom int `json:"bottom"`
}

// UnmarshalJSON reads the known fields and keeps everything else in Props.
func (s *Section) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	type known struct {
		ID            string   `json:"id"`
		Type          string   `json:"type"`
		Visible       *bool    `json:"visible"`
		TrimsLinkID   string   `json:"trimsLinkId"`
		TrimsShortURL string   `json:"trimsShortUrl"`
		TrimsLinkURL  string   `json:"trimsLinkUrl"`
		Padding       *Padding `json:"padding"`
		Background    string   `json:"background"`
	}
	var k known
	if err := json.Unmarshal(data, &k); err != nil {
		return err
	}
	s.ID, s.Type = k.ID, k.Type
	// Absent means visible. A block that vanished because the model omitted a boolean
	// would look like the generator lost content.
	s.Visible = k.Visible == nil || *k.Visible
	s.TrimsLinkID, s.TrimsShortURL, s.TrimsLinkURL = k.TrimsLinkID, k.TrimsShortURL, k.TrimsLinkURL
	s.Padding, s.Background = k.Padding, k.Background

	s.Props = map[string]any{}
	for key, v := range raw {
		switch key {
		case "id", "type", "visible", "trimsLinkId", "trimsShortUrl", "trimsLinkUrl",
			"padding", "background":
			continue
		}
		var val any
		if err := json.Unmarshal(v, &val); err != nil {
			continue
		}
		s.Props[key] = val
	}
	return nil
}

// MarshalJSON writes the known fields back alongside Props.
func (s Section) MarshalJSON() ([]byte, error) {
	out := map[string]any{
		"id":      s.ID,
		"type":    s.Type,
		"visible": s.Visible,
	}
	for k, v := range s.Props {
		out[k] = v
	}
	if s.TrimsLinkID != "" {
		out["trimsLinkId"] = s.TrimsLinkID
	}
	if s.TrimsShortURL != "" {
		out["trimsShortUrl"] = s.TrimsShortURL
	}
	if s.TrimsLinkURL != "" {
		out["trimsLinkUrl"] = s.TrimsLinkURL
	}
	if s.Padding != nil {
		out["padding"] = s.Padding
	}
	if s.Background != "" {
		out["background"] = s.Background
	}
	return json.Marshal(out)
}

// StringProp reads a string from Props.
func (s Section) StringProp(key string) string {
	if v, ok := s.Props[key].(string); ok {
		return v
	}
	return ""
}

// Block registry

// blockTypes is the allowlist. A type absent from here is refused at validation and
// ignored by the renderer, which is what makes AI-generated schema safe to store: the
// model cannot invent a block that executes anything.
var blockTypes = map[string]blockSpec{
	// Phase 1
	"profile":       {phase: 1},
	"text":          {phase: 1},
	"heading":       {phase: 1},
	"divider":       {phase: 1},
	"spacer":        {phase: 1},
	"social_icons":  {phase: 1},
	"link":          {phase: 1, urlProp: "url"},
	"link_grid":     {phase: 1},
	"featured_link": {phase: 1, urlProp: "url"},
	"image":         {phase: 1},
	"image_gallery": {phase: 1},
	"video":         {phase: 1},
	"whatsapp":      {phase: 1},
	// A product is a rich link, not a row in bio_products.
	//
	// The spec models this as ProductSection{productId} with TRIMS running checkout.
	// That needs marketplace payouts, and the platform bills on Paddle, which is a
	// merchant of record and cannot split a payment to a third-party seller. So the
	// creator keeps their own checkout (Gumroad, Lemon Squeezy, their own Paddle, a
	// Shopify product) and TRIMS never touches the money.
	//
	// Nothing is lost that matters. checkoutUrl is a urlProp, so it becomes a TRIMS
	// short link like every other destination: the click is tracked, it mints a click
	// id, and the creator's existing thank-you-page pixel closes the loop through the
	// attribution engine already in production. Revenue attribution needed no new code.
	"product": {phase: 1, urlProp: "checkoutUrl"},
	// Email capture is Phase 1 because capturing a lead needs nothing external. Only
	// sending to one does, and that is a separate feature behind a separate credential.
	// Holding the block back until an email provider is configured would mean a creator
	// cannot collect an address they already own the right to collect.
	"email_capture": {phase: 1},
	// Social proof and structured copy. All pure presentation with no external
	// dependency, which is why they land now rather than waiting on a credential.
	//
	// These matter more than they look: the archetypes the generator serves best (coach,
	// freelancer) are exactly the ones whose pages are unconvincing without testimonials
	// and an FAQ, so without these blocks the model's only tool for "reassure the visitor"
	// was a paragraph of text.
	"testimonials": {phase: 1},
	"faq":          {phase: 1},
	"quote":        {phase: 1},
	"announcement": {phase: 1, urlProp: "ctaUrl"},
	// Embeds and a countdown.
	//
	// Note these carry no urlProp even though they hold a URL. A spotify or soundcloud
	// address is not a destination a visitor is sent to: it is a source an iframe loads
	// in place. Turning it into a tracked short link would produce an iframe pointed at a
	// redirect, which renders nothing and reports a click nobody made.
	"spotify":    {phase: 1},
	"soundcloud": {phase: 1},
	"countdown":  {phase: 1},
	// A slot that promotes whichever link on the page is performing best.
	//
	// No urlProp: it has no destination of its own. Its href is resolved at serve time
	// from another block that already owns a tracked short link, so registering one here
	// would mint a second short link for the same destination and split its click count
	// across two rows.
	"live_best_performer": {phase: 1},
	// A destination that changes with the visitor's country.
	//
	// fallbackUrl is the urlProp, so the "everyone else" destination gets a tracked short
	// link through the ordinary path. Each country rule is an entry in the rules list and
	// gets its own link the same way link_grid tiles do, which is what makes "how many US
	// visitors bought versus EU" answerable at all.
	"geo_smart": {phase: 1, urlProp: "fallbackUrl"},
	// Two destinations, one shown per visitor.
	//
	// No urlProp: both sides live in the variants list and are provisioned per entry, so
	// each variant has its own link and its own click count. A shared link would make the
	// test unmeasurable, which is the only thing it is for.
	"ab_test": {phase: 1},
	// Later phases: declared so schema round-trips, gated by phase on creation.
	"video_hero":     {phase: 2},
	"podcast":        {phase: 2},
	"map":            {phase: 2},
	"product_grid":   {phase: 3},
	"course":         {phase: 3},
	"booking":        {phase: 3},
	"membership":     {phase: 3},
	"webinar":        {phase: 3},
	"tip_jar":        {phase: 3},
	"lead_magnet":    {phase: 3},
	"contact_form":   {phase: 4},
	"calendar_embed": {phase: 3},
}

type blockSpec struct {
	phase int
	// urlProp names the property holding a destination URL, if any. Blocks with one
	// get a TRIMS short link created automatically.
	urlProp string
}

// KnownBlockType reports whether a type is in the allowlist.
func KnownBlockType(t string) bool {
	_, ok := blockTypes[t]
	return ok
}

// BlockURLProp returns the URL-bearing property name for a block type, or "".
func BlockURLProp(t string) string {
	return blockTypes[t].urlProp
}

// AvailableBlockTypes lists types implemented up to and including a phase.
func AvailableBlockTypes(phase int) []string {
	out := []string{}
	for t, spec := range blockTypes {
		if spec.phase <= phase {
			out = append(out, t)
		}
	}
	return out
}

// Fixed vocabularies. Free-form values here would let a model or a client inject
// arbitrary strings into class names and inline styles.
var (
	validStyles  = set("minimal", "bold", "luxury", "warm", "neon", "editorial", "glass", "earthy")
	validModes   = set("dark", "light", "custom")
	validBgTypes = set("solid", "gradient", "image", "video", "animated_gradient")
	// Renderer-owned decorative layers. Values are keys into a fixed map, never CSS.
	validPatterns = set("none", "aura", "mesh", "dots", "grid", "rays", "waves", "checker", "bubbles", "stars", "paper")
	// Composition vocabularies. Fixed sets for the same reason every other visual
	// vocabulary here is fixed: each value resolves to renderer-owned CSS, so a page can
	// choose its shape without any page-supplied CSS reaching the origin.
	validTypeScale = set("compact", "normal", "editorial", "display")
	validLayouts   = set("stack", "editorial", "cinematic")
	// Per-section overrides, read from Section.Props. Normalised in Validate so a bad
	// value cannot persist in stored schema and differ from what renders.
	validWidths = set("narrow", "contained", "wide", "full")
	validAligns = set("left", "center", "right")
	// Tone paints a section as its own band. Alternating bands is what turns a single
	// scrolling column into a composed page with rhythm.
	validTones      = set("base", "surface", "accent", "inverse")
	validSpacing    = set("compact", "normal", "relaxed")
	validRadius     = set("none", "sm", "md", "lg", "xl", "full")
	validAnimation  = set("none", "subtle", "playful")
	validFontWeight = set("light", "regular", "medium", "semibold", "bold")
)

func set(vals ...string) map[string]bool {
	m := make(map[string]bool, len(vals))
	for _, v := range vals {
		m[v] = true
	}
	return m
}

// Validation limits. Bounded because this JSON is stored, re-served to every visitor,
// and in the AI case is produced by something a user can influence.
const (
	MaxSections = 60
	// Three colours is already more than a background can carry legibly, and each extra
	// stop is another colour the foreground text has to stay readable against.
	MaxBackgroundStops = 3
	MaxTitleLen        = 200
	MaxDescLen         = 500
	MaxSchemaBytes     = 512 * 1024
)

// ValidationError describes one problem, with a path a UI can point at.
type ValidationError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

func (e ValidationError) Error() string { return e.Path + ": " + e.Message }

// ErrInvalidSchema wraps a set of validation failures.
type ErrInvalidSchema struct {
	Errors []ValidationError `json:"errors"`
}

func (e *ErrInvalidSchema) Error() string {
	parts := make([]string, 0, len(e.Errors))
	for _, v := range e.Errors {
		parts = append(parts, v.Error())
	}
	return "invalid page schema: " + strings.Join(parts, "; ")
}

// Validate checks a schema and normalises it in place.
//
// This is the security boundary for AI output. It runs before anything is written, and
// on failure the caller returns 422 and logs the raw model output for debugging rather
// than storing it.
//
// It collects every problem instead of failing on the first, because a model that got
// three fields wrong should produce one actionable report, not three round trips.
func (p *PageSchema) Validate(maxPhase int) error {
	var errs []ValidationError
	add := func(path, msg string) { errs = append(errs, ValidationError{path, msg}) }

	if p.Version == "" {
		p.Version = SchemaVersion
	}
	if p.Version != SchemaVersion {
		add("version", "unsupported schema version "+p.Version)
	}

	// Theme: unknown values are corrected to a sane default rather than rejected. A
	// model picking "cinematic" for style is not worth failing a whole generation over.
	t := &p.Theme
	if !validStyles[t.Style] {
		t.Style = "minimal"
	}
	if !validModes[t.Mode] {
		t.Mode = "dark"
	}
	if !validBgTypes[t.BackgroundType] {
		t.BackgroundType = "solid"
	}
	if !validPatterns[t.Pattern] {
		t.Pattern = "none"
	}
	if !validTypeScale[t.TypeScale] {
		t.TypeScale = "normal"
	}
	if !validLayouts[t.Layout] {
		t.Layout = "stack"
	}
	if !validSpacing[t.Spacing] {
		t.Spacing = "normal"
	}
	if !validRadius[t.BorderRadius] {
		t.BorderRadius = "lg"
	}
	if !validAnimation[t.Animation] {
		t.Animation = "subtle"
	}
	if !validFontWeight[t.Font.Weight] {
		t.Font.Weight = "regular"
	}
	for name, v := range map[string]*string{
		"theme.background":    &t.Background,
		"theme.accent":        &t.Accent,
		"theme.text":          &t.Text,
		"theme.textSecondary": &t.TextSecondary,
		"theme.surface":       &t.Surface,
		"theme.border":        &t.Border,
	} {
		if err := validateColor(*v); err != nil {
			// Cleared rather than rejected: the renderer falls back to the TRIMS
			// default for an empty value, so the page still looks intentional.
			add(name, err.Error())
			*v = ""
		}
	}

	// Gradient stops go through the same colour check as every other theme colour, which is
	// the point of storing stops instead of a gradient string.
	//
	// A bad stop drops the whole list rather than being cleared individually: a two-stop
	// gradient becoming one stop renders as a flat panel that looks like a bug,
	// whereas no stops at all falls back to the solid background, which looks deliberate.
	if len(t.BackgroundStops) > MaxBackgroundStops {
		add("theme.backgroundStops", fmt.Sprintf("at most %d stops", MaxBackgroundStops))
		t.BackgroundStops = t.BackgroundStops[:MaxBackgroundStops]
	}
	for _, stop := range t.BackgroundStops {
		if err := validateColor(stop); err != nil {
			add("theme.backgroundStops", err.Error())
			t.BackgroundStops = nil
			break
		}
	}
	// A gradient needs at least two colours. Falling back to solid keeps the page coherent
	// instead of rendering a "gradient" that is one flat colour.
	if (t.BackgroundType == "gradient" || t.BackgroundType == "animated_gradient") &&
		len(t.BackgroundStops) < 2 {
		t.BackgroundType = "solid"
	}

	if len(p.Meta.Title) > MaxTitleLen {
		add("meta.title", fmt.Sprintf("must be at most %d characters", MaxTitleLen))
	}
	if len(p.Meta.Description) > MaxDescLen {
		add("meta.description", fmt.Sprintf("must be at most %d characters", MaxDescLen))
	}

	if len(p.Sections) == 0 {
		add("sections", "a page needs at least one section")
	}
	if len(p.Sections) > MaxSections {
		add("sections", fmt.Sprintf("a page cannot have more than %d sections", MaxSections))
	}

	seen := map[string]bool{}
	for i := range p.Sections {
		s := &p.Sections[i]
		path := fmt.Sprintf("sections[%d]", i)

		// A missing or duplicate id breaks every edit operation, which addresses
		// sections by id. Regenerating is safer than rejecting: the section's content
		// is still good.
		if s.ID == "" || seen[s.ID] {
			s.ID = uuid.NewString()
		}
		seen[s.ID] = true

		// Composition props are normalised rather than rejected, matching how the theme
		// vocabularies are handled: an unrecognised width is a cosmetic mistake, not a
		// reason to fail a whole generation. Removed when invalid so the renderer's own
		// default applies and the stored schema cannot disagree with what renders.
		normaliseEnumProp(s, "width", validWidths)
		normaliseEnumProp(s, "align", validAligns)
		normaliseEnumProp(s, "tone", validTones)

		if !KnownBlockType(s.Type) {
			add(path+".type", "unknown block type "+s.Type)
			continue
		}
		if blockTypes[s.Type].phase > maxPhase {
			add(path+".type", fmt.Sprintf("block type %s is not available yet", s.Type))
			continue
		}
		// A URL-bearing block with no URL renders a dead control.
		if prop := BlockURLProp(s.Type); prop != "" {
			if u := s.StringProp(prop); u != "" {
				if err := validatePublicURL(u); err != nil {
					add(path+"."+prop, err.Error())
				}
			}
		}

		// A displayed price is a promise to a buyer, so it is checked rather than
		// rendered as whatever arrived. A negative price, a fractional minor unit or a
		// bad currency code all produce a page that misrepresents what something costs.
		if s.Type == "product" {
			validateProductPrice(s, path, add)
		}

		// Embed sources are host-allowlisted. An embed URL becomes an iframe src, so
		// unlike every other URL in the schema it is not merely somewhere a visitor
		// might GO: it is a document loaded INTO the page, on the page's own origin's
		// screen. A hostile embed can cover the page, imitate a login, or run a
		// cryptominer for as long as the tab is open.
		switch s.Type {
		case "spotify":
			if u := s.StringProp("spotifyUrl"); u != "" {
				if _, err := SpotifyEmbedURL(u); err != nil {
					add(path+".spotifyUrl", err.Error())
				}
			}
		case "soundcloud":
			if u := s.StringProp("soundcloudUrl"); u != "" {
				if _, err := SoundCloudEmbedURL(u); err != nil {
					add(path+".soundcloudUrl", err.Error())
				}
			}
		case "countdown":
			if d := s.StringProp("targetDate"); d != "" {
				if _, err := time.Parse(time.RFC3339, d); err != nil {
					add(path+".targetDate", "target date must be an RFC 3339 timestamp, e.g. 2026-12-31T23:59:00Z")
				}
			}
		case "live_best_performer":
			validateLivePerformer(s, path, add)
		case "geo_smart":
			validateGeoSmart(s, path, add)
		case "ab_test":
			validateABTest(s, path, add)
		}

		// List-valued blocks are bounded. Their contents are AI-authored, and a model that
		// loses the plot can emit two hundred testimonials, which is a page nobody can
		// read, a schema pushing MaxSchemaBytes, and a renderer walking a list that long on
		// every request. Trimmed rather than rejected: the first few entries are almost
		// always the good ones, and failing a whole generation over a long tail is worse
		// for the user than quietly keeping what fits.
		switch s.Type {
		case "testimonials":
			trimListProp(s, "testimonials", MaxTestimonials)
		case "faq":
			trimListProp(s, "items", MaxFAQItems)
		}
	}

	if len(errs) > 0 {
		return &ErrInvalidSchema{Errors: errs}
	}
	return nil
}

// Caps on list-valued blocks.
//
// Chosen for the reader, not the database. Past roughly a dozen testimonials nobody reads
// any of them, and an FAQ longer than twenty entries is a support site rather than a bio
// page. The database limit (MaxSchemaBytes) is far higher; these are editorial.
const (
	MaxTestimonials = 12
	MaxFAQItems     = 20
)

// normaliseEnumProp drops a section prop whose value is outside its vocabulary.
//
// Dropped rather than corrected to a default: absent means "inherit the page's layout",
// which is a more useful outcome than pinning every mistake to the same fallback.
func normaliseEnumProp(s *Section, key string, allowed map[string]bool) {
	raw, present := s.Props[key]
	if !present {
		return
	}
	v, ok := raw.(string)
	if !ok || !allowed[v] {
		delete(s.Props, key)
	}
}

// trimListProp caps an array-valued prop in place, leaving a shorter list rather than an
// error. A non-array value is removed entirely: the renderer would ignore it anyway, and
// leaving it in the stored schema means it survives every future round trip.
func trimListProp(s *Section, key string, max int) {
	raw, present := s.Props[key]
	if !present {
		return
	}
	list, ok := raw.([]any)
	if !ok {
		delete(s.Props, key)
		return
	}
	if len(list) > max {
		s.Props[key] = list[:max]
	}
}

// MaxPriceMinor caps a displayed price.
//
// Ten million major units. Not a business rule about what a creator may charge: it is
// a guard against a price that overflows a display or was typed with a stuck key, on a
// value that reaches a stranger's screen as a claim about money.
const MaxPriceMinor = 1_000_000_000

// validateProductPrice checks the money fields on a product block.
//
// priceMinor arrives through the loose Props bag, so it is a float64 after JSON decoding
// even when it is conceptually an integer. A fractional value is rejected rather than
// rounded: 199.5 minor units is not a price anybody meant, and making it 200
// changes what a buyer is told they will pay.
func validateProductPrice(s *Section, path string, add func(string, string)) {
	raw, present := s.Props["priceMinor"]
	if !present {
		return
	}
	f, ok := raw.(float64)
	if !ok {
		add(path+".priceMinor", "price must be a number of minor currency units")
		return
	}
	if f != float64(int64(f)) {
		add(path+".priceMinor", "price must be a whole number of minor units (e.g. 1999 for 19.99)")
		return
	}
	if f < 0 {
		add(path+".priceMinor", "price cannot be negative")
	}
	if f > MaxPriceMinor {
		add(path+".priceMinor", "price is implausibly large")
	}

	// Currency is optional; the renderer falls back to the page default. When present it
	// must be an ISO-4217-shaped code, because it is what selects the decimal exponent.
	if c := s.StringProp("currency"); c != "" {
		if len(c) != 3 || !isAlpha(c) {
			add(path+".currency", "currency must be a three-letter code such as usd or jpy")
		}
	}
}

// validateLivePerformer checks the options on a live_best_performer block.
//
// Only "clicks" is accepted. Conversions and revenue exist only for a creator whose own
// checkout posts back through the attribution engine, and most never set that up. A
// block ranked by a metric that is zero for every candidate would fall back to page
// order and still say "best performing" on a public page.
//
// The message says so, rather than reporting "invalid metric", because the creator needs
// to know it is unavailable rather than mistyped.
func validateLivePerformer(s *Section, path string, add func(string, string)) {
	switch m := s.StringProp("metric"); m {
	case "", "clicks":
	case "conversions", "revenue":
		add(path+".metric",
			"ranking by "+m+" needs your checkout to report sales back to TRIMS; rank by clicks for now")
	default:
		add(path+".metric", "metric must be clicks")
	}

	// The window is a fixed vocabulary because it selects how many partitions of the
	// event table the serve-time query touches, on a path inside a visitor's page load.
	if raw, present := s.Props["windowDays"]; present {
		n, ok := raw.(float64)
		if !ok || (int(n) != 7 && int(n) != 14 && int(n) != 30) {
			add(path+".windowDays", "measurement window must be 7, 14 or 30 days")
		}
	}

	// Resolved props are written by the server at serve time. A stored page carrying them
	// is either a round-tripped served payload or something hand-crafted; either way they
	// are stripped, so the only values the renderer can ever see are ones we just derived.
	stripResolvedProps(s)
}

// MaxGeoRules caps a geo_smart block's rule list.
//
// Twelve, not two hundred. Every rule is a destination the creator has to keep working, and
// a page with a rule per country is a routing table nobody maintains. The cap is editorial;
// the technical limit is far higher.
const MaxGeoRules = 12

// validateGeoSmart checks a country-routing block.
//
// Each rule's own URL is screened here. provisionLinks turns them into short links after
// validation, so this is the only place a javascript: destination inside a rule can be
// caught: the top-level urlProp check does not see into the list.
func validateGeoSmart(s *Section, path string, add func(string, string)) {
	stripResolvedProps(s)
	trimListProp(s, "rules", MaxGeoRules)

	rules, _ := s.Props["rules"].([]any)
	seen := map[string]int{}
	for i, raw := range rules {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		rp := fmt.Sprintf("%s.rules[%d]", path, i)

		if u, _ := m["url"].(string); u != "" {
			if err := validatePublicURL(u); err != nil {
				add(rp+".url", err.Error())
			}
		}

		codes, _ := m["countries"].([]any)
		if len(codes) == 0 {
			add(rp+".countries", "a rule needs at least one country, or it can never apply")
		}
		for _, c := range codes {
			code, _ := c.(string)
			norm := NormalizeCountry(code)
			if norm == "" {
				add(rp+".countries", "country must be a two-letter code such as US or DE, not "+code)
				continue
			}
			// A country listed twice across rules is a rule that will never fire, and the
			// creator cannot tell which one won by looking. Reported rather than
			// deduplicated, because either rule might be the one they meant.
			if prev, dup := seen[norm]; dup {
				add(rp+".countries", norm+" is already handled by rule "+strconv.Itoa(prev)+
					", so this rule will never apply to it")
				continue
			}
			seen[norm] = i
		}
	}
}

// validateABTest checks a two-variant split test.
//
// The split must be a multiple of ten, and the message says why.
// Assignment comes from a ten-bucket hash, because the bucket is part of the page's cache
// key and a percentile would mean a hundred cached copies of every page. A 55% split would
// therefore be served as 50%, and a creator comparing their configured split
// against their realised traffic would conclude the assignment is broken.
func validateABTest(s *Section, path string, add func(string, string)) {
	stripResolvedProps(s)

	variants, _ := s.Props["variants"].([]any)
	if len(variants) != 2 {
		add(path+".variants", "an A/B test needs exactly two variants")
	}
	if len(variants) > 2 {
		s.Props["variants"] = variants[:2]
		variants = variants[:2]
	}
	for i, raw := range variants {
		m, ok := raw.(map[string]any)
		if !ok {
			add(fmt.Sprintf("%s.variants[%d]", path, i), "variant is not an object")
			continue
		}
		vp := fmt.Sprintf("%s.variants[%d]", path, i)
		u, _ := m["url"].(string)
		if u == "" {
			add(vp+".url", "each variant needs a destination, or one side of the test shows nothing")
			continue
		}
		if err := validatePublicURL(u); err != nil {
			add(vp+".url", err.Error())
		}
	}

	if raw, present := s.Props["splitPercent"]; present {
		n, ok := raw.(float64)
		switch {
		case !ok || n != float64(int(n)):
			add(path+".splitPercent", "split must be a whole percentage")
		case n < 0 || n > 100:
			add(path+".splitPercent", "split must be between 0 and 100")
		case int(n)%SplitGranularity != 0:
			add(path+".splitPercent", fmt.Sprintf(
				"split must be a multiple of %d%%; visitors are assigned from %d buckets, so a finer "+
					"split would be served as a coarser one", SplitGranularity, BucketCount))
		}
	}

	// Only clicks, for the same reason live_best_performer rejects revenue: conversions
	// need the creator's checkout to report back, and a test that can never reach
	// significance is a test that runs forever while looking healthy.
	switch m := s.StringProp("winnerMetric"); m {
	case "", "clicks":
	case "conversions":
		add(path+".winnerMetric",
			"deciding by conversions needs your checkout to report sales back to TRIMS; use clicks for now")
	default:
		add(path+".winnerMetric", "winner metric must be clicks")
	}

	// winnerId is written by the creator declaring a winner, and serving it to everyone is
	// how a winner is applied. Anything other than a or b would put every visitor on
	// variant B by falling through the switch in resolveABTest, so it is refused here.
	switch w := s.StringProp("winnerId"); w {
	case "", "a", "b":
	default:
		add(path+".winnerId", "winner must be a or b")
	}

	if raw, present := s.Props["minSampleSize"]; present {
		n, ok := raw.(float64)
		if !ok || n < 0 || n > 1_000_000 {
			add(path+".minSampleSize", "sample size must be a number between 0 and 1000000")
		}
	}
}

// stripResolvedProps removes the props the server writes at serve time.
//
// They end up in an href, so a stored schema must never be able to supply its own. A page
// round-tripped through the public API and saved again would otherwise carry them, and a
// hand-crafted one could carry anything.
func stripResolvedProps(s *Section) {
	for _, k := range []string{propResolvedTitle, propResolvedURL, propResolvedSubtitle, propResolvedFrom} {
		delete(s.Props, k)
	}
}

func isAlpha(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return len(s) > 0
}

// validateColor accepts a hex colour or a CSS gradient/colour function, and rejects
// anything that could break out of a style attribute.
//
// The blocklist is the point: a value reaching a style attribute must not be able to
// introduce a new declaration, a comment, or a url() that fetches a third-party
// resource from a page served on our origin.
func validateColor(v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	if len(v) > 200 {
		return errors.New("colour value too long")
	}
	lower := strings.ToLower(v)
	for _, bad := range []string{";", "}", "{", "/*", "*/", "url(", "expression", "javascript:", "<", ">"} {
		if strings.Contains(lower, bad) {
			return errors.New("colour value contains disallowed characters")
		}
	}
	return nil
}

// validatePublicURL requires an absolute http(s) URL or a safe scheme.
//
// mailto/tel are allowed because contact blocks use them. Everything else, such as
// javascript:, data: and vbscript:, is refused: a link block renders into an href,
// and those schemes execute.
func validatePublicURL(u string) error {
	s := strings.TrimSpace(u)
	if s == "" {
		return errors.New("url is required")
	}
	if len(s) > 2048 {
		return errors.New("url too long")
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"),
		strings.HasPrefix(lower, "mailto:"), strings.HasPrefix(lower, "tel:"):
		return nil
	}
	return errors.New("url must start with http://, https://, mailto: or tel:")
}

// DefaultSchema returns a new page seeded with the TRIMS palette.
//
// The defaults are the dashboard's own tokens, so an untouched page looks like part of
// TRIMS. A creator who picks a theme changes the colours; the structure is unchanged.
func DefaultSchema(name string) PageSchema {
	return PageSchema{
		Version: SchemaVersion,
		Theme: Theme{
			Style: "minimal", Mode: "dark",
			Background:    "#08080A", // --bg-base
			Accent:        "#F3F1EC", // --brand
			Text:          "#F4F4F5", // --text-100
			TextSecondary: "#A1A1AA", // --text-200
			Surface:       "#101014", // --bg-elevated
			Border:        "rgba(255,255,255,0.09)",
			Font:          Font{Heading: "system", Body: "system", Weight: "regular"},
			Spacing:       "normal", BorderRadius: "lg", Animation: "subtle",
		},
		Meta: Meta{Title: name},
		Sections: []Section{{
			ID: uuid.NewString(), Type: "profile", Visible: true,
			Props: map[string]any{
				"name": name, "bio": "", "avatarShape": "circle",
				"layout": "centered", "nameSize": "lg", "verifiedBadge": false,
			},
		}},
		Footer: Footer{ShowPoweredBy: true},
	}
}
