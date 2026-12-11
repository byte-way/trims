// Package surface decides which of TRIMS's two products a user opens in.
//
// It is a package, not a column read, because the answer is not always stored. There are
// four states and only one of them is a simple lookup:
//
//	explicit preference   -> use it
//	answered onboarding   -> use what they said
//	neither, but has bio pages -> they are a bio user who signed up before this existed
//	neither, nothing built     -> links, the product TRIMS has always been
//
// Putting that ladder in a handler means the next caller reimplements three quarters of it
// and disagrees on the fourth. Putting it here means "which product is this person in" has
// exactly one answer everywhere: the dashboard shell, the login redirect, and the
// cross-sell that must not offer somebody the product they are already using.
package surface

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// The two product surfaces.
//
// Two. A third would need its own navigation, its own empty state and its own
// onboarding answer, and "we have three products" is a claim the codebase would have to earn.
const (
	// Links is link management: short links, campaigns, domains, QR, attribution.
	Links = "links"
	// Bio is the link-in-bio and AI page builder.
	Bio = "bio"
)

// Valid reports whether a string names a surface.
func Valid(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case Links, Bio:
		return true
	}
	return false
}

// Normalize returns a valid surface name, or "".
func Normalize(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if Valid(v) {
		return v
	}
	return ""
}

// Preference is what the server knows about a user's product choice.
type Preference struct {
	// Surface is the resolved answer: always "links" or "bio", never empty.
	Surface string `json:"surface"`
	// Explicit reports whether the user chose it, as opposed to it being inferred.
	//
	// The UI needs the difference. An inferred surface may be corrected by the
	// switcher; an explicit one must not be second-guessed, because overriding a choice
	// somebody made is the behaviour that makes an app feel like it is fighting them.
	Explicit bool `json:"explicit"`
	// Intent is the raw onboarding answer, or nil.
	Intent map[string]any `json:"intent,omitempty"`
	// Onboarded reports whether the intent questions have been answered or skipped, so they
	// are asked exactly once.
	Onboarded bool `json:"onboarded"`
	// HasBioPages is surfaced so the client can decide whether to offer Bio as a discovery
	// card or as a normal switch.
	HasBioPages bool `json:"hasBioPages"`
}

// Resolve works out which surface a user should open in.
//
// It never returns an error that blocks a login.
// Every failure path yields the links surface, because that is what TRIMS was before this
// feature and is therefore the answer that cannot surprise anybody. A database blip must not
// turn into an empty dashboard: the worst acceptable outcome is opening in the wrong product,
// which is one click to fix.
func Resolve(ctx context.Context, userID string) Preference {
	pref := Preference{Surface: Links}
	if db.Pool == nil || strings.TrimSpace(userID) == "" {
		return pref
	}

	var stored *string
	var intentRaw []byte
	var onboarded *string
	err := db.Pool.QueryRow(ctx, `
		SELECT product_surface, onboarding_intent, onboarded_at::text
		  FROM users WHERE id = $1::uuid
	`, userID).Scan(&stored, &intentRaw, &onboarded)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		// Includes the case where 071 has not been applied: an undefined column. Falling
		// back to links means the application works before the migration lands, which is
		// what lets the binary ship independently of it.
		return pref
	}
	pref.Onboarded = onboarded != nil

	if len(intentRaw) > 0 {
		var m map[string]any
		if json.Unmarshal(intentRaw, &m) == nil {
			pref.Intent = m
		}
	}

	// 1. An explicit choice wins over everything, including what they built.
	if stored != nil {
		if s := Normalize(*stored); s != "" {
			pref.Surface = s
			pref.Explicit = true
		}
	}

	// Whether they have bio pages is needed either way: as the inference below, and as the
	// signal the client uses to decide between "switch" and "discover".
	pref.HasBioPages = hasBioPages(ctx, userID)

	if pref.Explicit {
		return pref
	}

	// 2. What they said at signup, when they have not since chosen.
	if s := surfaceFromIntent(pref.Intent); s != "" {
		pref.Surface = s
		return pref
	}

	// 3. Nothing said, but they built bio pages. Every user who adopted Bio before
	// this preference existed stays on Bio, because dropping them into link management on
	// their next login would feel like the product losing their work.
	if pref.HasBioPages {
		pref.Surface = Bio
		return pref
	}

	// 4. Default. Links is what TRIMS has always been.
	return pref
}

// surfaceFromIntent maps an onboarding answer to a surface.
//
// Reads a single "surface" key rather than inferring from the goal checkboxes. The goals are
// for preselecting an archetype and shaping the first screen; letting them also decide the
// surface would mean "collect emails", true of both products, routing somebody.
func surfaceFromIntent(intent map[string]any) string {
	if intent == nil {
		return ""
	}
	if v, ok := intent["surface"].(string); ok {
		return Normalize(v)
	}
	return ""
}

// hasBioPages reports whether any workspace this user belongs to has a bio page.
//
// EXISTS with a LIMIT rather than a count: the question is boolean and this runs on the
// dashboard shell's first render. Soft-deleted pages do not count: somebody who tried Bio
// once and deleted the page is not a bio user.
//
// Membership is by owner or member, matching how the billing side resolves a workspace's
// users, so a designer invited into an agency workspace sees the product that workspace uses.
func hasBioPages(ctx context.Context, userID string) bool {
	var exists bool
	err := db.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM bio_pages p
			 WHERE p.deleted_at IS NULL
			   AND p.workspace_id IN (
			       SELECT id FROM workspaces WHERE owner_id = $1::uuid
			       UNION
			       SELECT workspace_id FROM workspace_members WHERE user_id = $1::uuid
			   )
			 LIMIT 1
		)
	`, userID).Scan(&exists)
	if err != nil {
		// bio_pages may not exist yet on a deployment that has not applied 066. Reported as
		// false, which routes to links: the safe direction.
		return false
	}
	return exists
}

// SetSurface records an explicit choice.
//
// Refuses an unknown value rather than storing it: the column has a CHECK constraint, and a
// rejected write would surface as a 500 on a click that should either work or say why.
func SetSurface(ctx context.Context, userID, s string) error {
	v := Normalize(s)
	if v == "" {
		return errors.New("surface must be links or bio")
	}
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	_, err := db.Pool.Exec(ctx,
		`UPDATE users SET product_surface = $2 WHERE id = $1::uuid`, userID, v)
	return err
}

// MaxIntentBytes bounds the stored answer.
//
// It is a handful of checkboxes. Anything larger is a client sending something it should not,
// and this column is read on every dashboard load.
const MaxIntentBytes = 4096

// SaveIntent records the onboarding answers and derives the initial surface.
//
// The surface is set here as explicit.
// Answering "I am here to create a bio page" is choosing a product, so it is stored as a real
// preference rather than left to be re-inferred. The alternative, treating it as a weak
// hint, means a creator who builds nothing on their first visit gets dropped into link
// management on their second, having already told us what they wanted.
//
// Skipping is recorded too, with no surface, so the questions are never asked twice.
func SaveIntent(ctx context.Context, userID string, intent map[string]any) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	if intent == nil {
		intent = map[string]any{}
	}
	raw, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	if len(raw) > MaxIntentBytes {
		return errors.New("that is more than we asked for")
	}

	chosen := surfaceFromIntent(intent)
	// NULLIF so a skip leaves product_surface untouched rather than writing an empty string
	// the CHECK constraint would reject.
	_, err = db.Pool.Exec(ctx, `
		UPDATE users
		   SET onboarding_intent = $2,
		       onboarded_at = COALESCE(onboarded_at, NOW()),
		       product_surface = COALESCE(NULLIF($3,''), product_surface)
		 WHERE id = $1::uuid
	`, userID, raw, chosen)
	return err
}
