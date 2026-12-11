package bio

import (
	"context"
	"strconv"
	"strings"
	"sync"
)

// Automatic TRIMS short links for bio blocks.
//
// Every destination a creator puts on their page becomes a TRIMS short link, and the
// block renders that instead of the raw URL. A tap on a bio page is then a tap on a TRIMS
// link: it lands in the analytics pipeline with geo, device, referrer, bot filtering and
// conversion attribution, and shows up in the same reports as everything else, with
// nothing for the creator to configure.
//
// Failure is never fatal. If provisioning fails, the block keeps its raw URL and
// blockHref falls back to it, so the page works and the save succeeds. A page must not
// fail to save because the instrumentation layer had a bad moment.
//
// The implementation is injected. Creating a link means short-code generation, the
// reserved-alias rules, the cross-namespace trigger and the redirect cache, all of which
// live in internal/app. This package cannot import it, and a copy of any of that would be
// a second link-creation path free to drift from the one the rest of the product uses.

// EnsureLinkInput describes one destination that needs a short link.
type EnsureLinkInput struct {
	WorkspaceID string
	UserID      string
	// URL is the destination. Already validated by PageSchema.Validate, so it is an
	// absolute http(s) URL.
	URL string
	// ExistingLinkID is the link this block already owns, or "".
	//
	// Retargeted rather than replaced when the destination changes. The short URL may
	// already be printed on a poster or sitting in someone's saved posts, and its click
	// history is the reason it exists, so editing the destination must not mint a new
	// code and orphan both.
	ExistingLinkID string
	// Label becomes the link's title, so the Links list reads as something a human
	// recognises rather than a wall of random codes.
	Label string
	// PageSlug is included in the title for the same reason.
	PageSlug string
}

// EnsureLinkResult is the provisioned link.
type EnsureLinkResult struct {
	LinkID string
	// ShortURL is absolute, built from the public origin, so it survives the eventual
	// move to a dedicated bio domain without rewriting stored schemas.
	ShortURL string
}

// LinkProvisioner creates or retargets short links. Implemented in internal/app.
type LinkProvisioner func(ctx context.Context, in EnsureLinkInput) (EnsureLinkResult, error)

var (
	provMu      sync.RWMutex
	provisioner LinkProvisioner
	// provisionWarn reports a provisioning failure. Injected so this package does not
	// depend on a logger; nil is fine and means failures are silent to the operator but
	// still harmless to the user.
	provisionWarn func(context.Context, string, error)
)

// SetLinkProvisioner installs the link-creation implementation. Called at startup.
func SetLinkProvisioner(fn LinkProvisioner) {
	provMu.Lock()
	provisioner = fn
	provMu.Unlock()
}

// SetProvisionWarner installs the failure reporter.
func SetProvisionWarner(fn func(context.Context, string, error)) {
	provMu.Lock()
	provisionWarn = fn
	provMu.Unlock()
}

func currentProvisioner() (LinkProvisioner, func(context.Context, string, error)) {
	provMu.RLock()
	defer provMu.RUnlock()
	return provisioner, provisionWarn
}

// shortenable reports whether a URL is worth turning into a short link.
//
// mailto: and tel: are excluded. They are valid destinations for a contact
// block, but a short link that redirects to mailto: adds a hop, loses the one-tap
// behaviour a phone gives those schemes, and measures nothing useful.
func shortenable(u string) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://")
}

// provisionLinks walks a schema and gives every destination a TRIMS short link, mutating
// the schema in place.
//
// Called from SaveSchema after validation, so every URL it sees has already been screened
// and cannot be a javascript: or data: scheme.
//
// Runs one statement per destination that is new or changed and none at all for the rest,
// which matters because the editor autosaves on a 1.2 second pause: without that check a
// page with twenty links would write twenty rows every time the user stopped typing.
func provisionLinks(ctx context.Context, workspaceID, userID, pageSlug string, schema *PageSchema) {
	fn, warn := currentProvisioner()
	if fn == nil || schema == nil {
		return
	}

	report := func(path string, err error) {
		if warn != nil {
			warn(ctx, "bio link provisioning failed for "+path, err)
		}
	}

	for i := range schema.Sections {
		s := &schema.Sections[i]

		// Blocks with a single destination on the section itself.
		if prop := BlockURLProp(s.Type); prop != "" {
			raw := s.StringProp(prop)
			if shortenable(raw) && !(s.TrimsLinkID != "" && s.TrimsLinkURL == raw) {
				res, err := fn(ctx, EnsureLinkInput{
					WorkspaceID: workspaceID, UserID: userID, URL: raw,
					ExistingLinkID: s.TrimsLinkID,
					Label:          sectionLabel(s), PageSlug: pageSlug,
				})
				if err != nil {
					report("sections["+strconv.Itoa(i)+"]."+prop, err)
				} else {
					s.TrimsLinkID, s.TrimsShortURL, s.TrimsLinkURL = res.LinkID, res.ShortURL, raw
				}
			}
			// A destination cleared by the user leaves the link in place but stops the
			// block pointing at it. The link itself is not deleted: it may be printed
			// somewhere, and breaking a URL somebody shared is not ours to do.
			if raw == "" {
				s.TrimsShortURL, s.TrimsLinkURL = "", ""
			}
		}

		// Blocks holding a list of destinations. Each entry gets its own link, so a grid
		// of six tiles reports six numbers rather than one, which is the entire reason
		// somebody would look at this data.
		switch s.Type {
		case "link_grid":
			provisionList(ctx, fn, report, s, "links", "title", workspaceID, userID, pageSlug, i)
		case "social_icons":
			provisionList(ctx, fn, report, s, "icons", "platform", workspaceID, userID, pageSlug, i)
		// A country rule and an A/B variant each get their own link, and for these two that
		// is not a nicety: it is the feature. "Did the US destination outperform the EU
		// one" and "did variant B win" are questions about two separate click counts, and a
		// shared link would make both unanswerable while the block still looked like it was
		// working.
		case "geo_smart":
			provisionList(ctx, fn, report, s, "rules", "title", workspaceID, userID, pageSlug, i)
		case "ab_test":
			provisionList(ctx, fn, report, s, "variants", "title", workspaceID, userID, pageSlug, i)
		}
	}
}

// provisionList handles the array-valued blocks.
//
// The entries are map[string]interface{} because Props is a loose bag; a typed struct here
// would drop any field this build does not know about, which is exactly the round-trip
// guarantee the loose schema exists to provide.
func provisionList(
	ctx context.Context, fn LinkProvisioner, report func(string, error),
	s *Section, listKey, labelKey, workspaceID, userID, pageSlug string, sectionIndex int,
) {
	rawList, ok := s.Props[listKey].([]any)
	if !ok {
		return
	}
	for j, item := range rawList {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		url, _ := m["url"].(string)
		if !shortenable(url) {
			continue
		}
		existingID, _ := m["trimsLinkId"].(string)
		lastURL, _ := m["trimsLinkUrl"].(string)
		if existingID != "" && lastURL == url {
			continue
		}
		label, _ := m[labelKey].(string)
		if label == "" {
			label = blockLabelFallback(s.Type)
		}

		res, err := fn(ctx, EnsureLinkInput{
			WorkspaceID: workspaceID, UserID: userID, URL: url,
			ExistingLinkID: existingID, Label: label, PageSlug: pageSlug,
		})
		if err != nil {
			report("sections["+strconv.Itoa(sectionIndex)+"]."+listKey+"["+strconv.Itoa(j)+"]", err)
			continue
		}
		m["trimsLinkId"] = res.LinkID
		m["trimsShortUrl"] = res.ShortURL
		m["trimsLinkUrl"] = url
	}
}

// sectionLabel picks the most recognisable text on a block for the link's title.
func sectionLabel(s *Section) string {
	for _, k := range []string{"title", "name", "text", "caption", "alt"} {
		if v := strings.TrimSpace(s.StringProp(k)); v != "" {
			return v
		}
	}
	return blockLabelFallback(s.Type)
}

func blockLabelFallback(t string) string {
	return strings.ReplaceAll(t, "_", " ")
}
