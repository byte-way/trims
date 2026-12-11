package bio

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/byte-way/trims/server/internal/db"
)

// Starter templates.
//
// The only route to a finished page that needs no API key, which makes this the on-ramp on
// any deployment without one and the fallback whenever AI generation is unavailable.
//
// Templates are platform content, not workspace content: one global set, seeded by
// migration 069, readable by every workspace and writable by none. So there is no
// workspace scoping here and no create/update path: adding a template is a migration,
// which is what keeps the set curated and keeps a tenant from publishing one.

// Template is one starter page as the gallery shows it.
type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Archetype   string `json:"archetype"`
	Description string `json:"description"`
	IsFeatured  bool   `json:"isFeatured"`
	// Schema is included so the gallery can render a real preview with the production
	// renderer rather than ship a screenshot. A screenshot goes stale the moment a
	// template or a block component changes, and nothing reports that it has.
	Schema PageSchema `json:"schema"`
}

// ListTemplates returns the starter templates, featured first.
//
// Each schema is validated on read and a template that fails is skipped rather than
// returned. A malformed template is our bug, and the user-visible consequence of showing
// it would be a gallery card that fails when picked: a broken promise at the exact moment
// somebody is choosing how to start.
func ListTemplates(ctx context.Context) ([]Template, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT id::text, name, COALESCE(archetype,''), COALESCE(description,''),
		       is_featured, schema_json
		  FROM bio_templates
		 ORDER BY is_featured DESC, sort_order ASC, name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Template{}
	for rows.Next() {
		var t Template
		var raw []byte
		if err := rows.Scan(&t.ID, &t.Name, &t.Archetype, &t.Description, &t.IsFeatured, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &t.Schema); err != nil {
			continue
		}
		// Validate normalises in place as well as checking, so what the gallery renders
		// is exactly what CreatePage would store.
		if err := t.Schema.Validate(currentPhase); err != nil {
			continue
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
