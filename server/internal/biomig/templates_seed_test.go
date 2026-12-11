package biomig

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/bio"
)

// The seeded templates, checked against the real validator. A template is JSON typed
// by hand into a migration, and nothing in the build checks it, so a bad one would
// only fail when a user picks it. Every seeded schema goes through PageSchema.Validate
// here, plus two checks Validate cannot make: placeholder links carry no URL, and
// every block is one the renderer can draw today.

type seededTemplate struct {
	Name      string
	Archetype string
	Raw       []byte
}

// setupTemplateSeed applies 066 then 069 in a throwaway schema and returns a connection.
func setupTemplateSeed(t *testing.T) (*pgx.Conn, string) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL unset - the seeded templates are UNVERIFIED in this run")
	}
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	cfg.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Skipf("cannot connect: %v", err)
	}

	schema := fmt.Sprintf("bio_tpl_test_%d", time.Now().UnixNano())
	if _, err := conn.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		conn.Close(ctx)
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
		conn.Close(context.Background())
	})
	if _, err := conn.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatalf("search_path: %v", err)
	}
	conn.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS pgcrypto")

	stubs := `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, deleted_at TIMESTAMPTZ);
		CREATE TABLE users (id UUID PRIMARY KEY);
		CREATE TABLE links (id UUID PRIMARY KEY, alias TEXT, domain_id UUID, deleted_at TIMESTAMPTZ);
	`
	if _, err := conn.Exec(ctx, stubs); err != nil {
		t.Fatalf("stubs: %v", err)
	}
	// 072 rewrites the six from 069 in place and adds six more. Both are applied, in order,
	// so these tests validate the gallery a deployment serves: including the fact
	// that 072's upsert replaces rather than duplicates.
	for _, f := range []string{
		"066_bio_pages.sql",
		"069_bio_templates_seed.sql",
		"072_bio_templates_v2.sql",
	} {
		b, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if _, err := conn.Exec(ctx, string(b)); err != nil {
			t.Fatalf("apply %s: %v", f, err)
		}
	}
	return conn, schema
}

// readSeeded reads the templates straight out of the migrated database, so these tests
// check what a deployment would serve rather than a copy of the JSON.
func readSeeded(t *testing.T, conn *pgx.Conn) []seededTemplate {
	t.Helper()
	rows, err := conn.Query(context.Background(),
		`SELECT name, COALESCE(archetype,''), schema_json FROM bio_templates ORDER BY sort_order`)
	if err != nil {
		t.Fatalf("read templates: %v", err)
	}
	defer rows.Close()

	var out []seededTemplate
	for rows.Next() {
		var rec seededTemplate
		if err := rows.Scan(&rec.Name, &rec.Archetype, &rec.Raw); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

func TestSeededTemplatesValidate(t *testing.T) {
	conn, _ := setupTemplateSeed(t)
	tpls := readSeeded(t, conn)

	// Control. Without it the loop passes trivially on an unseeded database, and a
	// migration that inserted nothing would look like a clean run.
	if len(tpls) == 0 {
		t.Fatal("no templates were seeded; migration 069 did not insert, so every " +
			"assertion below would pass by having nothing to check")
	}

	for _, tpl := range tpls {
		var schema bio.PageSchema
		if err := json.Unmarshal(tpl.Raw, &schema); err != nil {
			t.Errorf("%s: schema_json is not a page schema: %v", tpl.Name, err)
			continue
		}
		// Phase 1, because that is what CreatePage validates against today.
		if err := schema.Validate(1); err != nil {
			t.Errorf("%s: FAILS VALIDATION, so picking this template returns an error to the "+
				"user for our mistake: %v", tpl.Name, err)
			continue
		}
		if len(schema.Sections) == 0 {
			t.Errorf("%s: has no sections, so a page made from it cannot be published", tpl.Name)
			continue
		}
		// Every template opens with identity. A page starting with a row of links gives a
		// visitor nothing to attach them to.
		if schema.Sections[0].Type != "profile" {
			t.Errorf("%s: starts with %q, want a profile block first", tpl.Name, schema.Sections[0].Type)
		}
		if strings.TrimSpace(schema.Meta.Title) == "" {
			t.Errorf("%s: has no meta.title, so the browser tab and every share preview are empty", tpl.Name)
		}
		if tpl.Archetype == "" {
			t.Errorf("%s: has no archetype, so it cannot be filtered in the gallery", tpl.Name)
		}
	}
}

// Placeholder destinations must be empty, never a plausible-looking example URL.
//
// SaveSchema provisions a real TRIMS short link for every non-empty destination, so a
// seeded https://example.com would mint tracked links to nowhere the moment somebody used
// the template: showing up in their link list, their analytics and their plan quota for a
// page they had not finished writing.
func TestSeededTemplatesHaveNoPlaceholderURLs(t *testing.T) {
	conn, _ := setupTemplateSeed(t)
	tpls := readSeeded(t, conn)
	if len(tpls) == 0 {
		t.Fatal("no templates seeded; nothing to check")
	}

	for _, tpl := range tpls {
		var schema bio.PageSchema
		if err := json.Unmarshal(tpl.Raw, &schema); err != nil {
			continue
		}
		for i, s := range schema.Sections {
			if prop := bio.BlockURLProp(s.Type); prop != "" {
				if u := s.StringProp(prop); u != "" {
					t.Errorf("%s sections[%d] (%s) seeds a URL (%q). Using this template would "+
						"create a real tracked short link to it.", tpl.Name, i, s.Type, u)
				}
			}
			for _, key := range []string{"links", "icons"} {
				list, ok := s.Props[key].([]any)
				if !ok {
					continue
				}
				for j, item := range list {
					m, ok := item.(map[string]any)
					if !ok {
						continue
					}
					if u, _ := m["url"].(string); u != "" {
						t.Errorf("%s sections[%d].%s[%d] seeds a URL (%q); same problem",
							tpl.Name, i, key, j, u)
					}
				}
			}
		}
	}
}

// Every block a template uses must be renderable today, or the template shows a gap where
// the user expected content.
func TestSeededTemplatesUseOnlyRenderableBlocks(t *testing.T) {
	conn, _ := setupTemplateSeed(t)
	tpls := readSeeded(t, conn)
	if len(tpls) == 0 {
		t.Fatal("no templates seeded; nothing to check")
	}

	available := map[string]bool{}
	for _, b := range bio.AvailableBlockTypes(1) {
		available[b] = true
	}
	for _, tpl := range tpls {
		var schema bio.PageSchema
		if err := json.Unmarshal(tpl.Raw, &schema); err != nil {
			continue
		}
		for i, s := range schema.Sections {
			if !available[s.Type] {
				t.Errorf("%s sections[%d] uses %q, not available at Phase 1; it renders as a gap",
					tpl.Name, i, s.Type)
			}
			// Asset-bearing blocks cannot work until there is an upload pipeline: the ids
			// they need do not exist, so they render nothing at all.
			switch s.Type {
			case "image", "image_gallery", "video":
				t.Errorf("%s sections[%d] is %q, which needs an uploaded asset id no template "+
					"can supply; it renders as nothing", tpl.Name, i, s.Type)
			}
		}
	}
}

// The seed must be re-runnable. It is content: improving a template later means editing 069
// and redeploying, and that has to update the row rather than insert a duplicate competing
// with the original in the gallery.
func TestTemplateSeedIsIdempotent(t *testing.T) {
	conn, _ := setupTemplateSeed(t)
	ctx := context.Background()

	before := len(readSeeded(t, conn))
	if before == 0 {
		t.Fatal("no templates seeded; the idempotency of nothing proves nothing")
	}

	b, err := os.ReadFile("../../migrations/069_bio_templates_seed.sql")
	if err != nil {
		t.Fatalf("read 069: %v", err)
	}
	if _, err := conn.Exec(ctx, string(b)); err != nil {
		t.Fatalf("re-applying the seed failed, so a redeploy would break: %v", err)
	}

	after := len(readSeeded(t, conn))
	if after != before {
		t.Errorf("re-running the seed changed the count %d -> %d; the gallery would show duplicates",
			before, after)
	}
}

// Each down migration must remove exactly its own rows and leave everything else alone.
//
// The count expectations changed when 072 arrived: 069's down removes the six names it
// seeded, and 072's six plus the foreign row must survive it. Asserting a bare "1 remains"
// would now fail for the right reason, so the assertions name whose rows are whose.
func TestTemplateSeedDownIsTargeted(t *testing.T) {
	conn, _ := setupTemplateSeed(t)
	ctx := context.Background()

	// A row neither migration created. A rollback must not take it with it.
	if _, err := conn.Exec(ctx, `
		INSERT INTO bio_templates (name, archetype, description, schema_json)
		VALUES ('Kept By Someone Else', 'personal', 'not ours',
		        '{"version":"1.0","sections":[]}'::jsonb)`); err != nil {
		t.Fatalf("insert foreign template: %v", err)
	}

	// 072's down first: it must remove its own six and touch nothing else. Since 072 rewrote
	// the original six in place, they are 069's rows to delete, not its own.
	down072, err := os.ReadFile("../../migrations/072_bio_templates_v2.down.sql")
	if err != nil {
		t.Fatalf("read 072 down: %v", err)
	}
	if _, err := conn.Exec(ctx, string(down072)); err != nil {
		t.Fatalf("072 DOWN FAILED: %v", err)
	}

	var afterV2 int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM bio_templates`).Scan(&afterV2); err != nil {
		t.Fatalf("count: %v", err)
	}
	// The six 069 names, still present because 072 updated rather than inserted them, plus
	// the foreign row.
	if afterV2 != 7 {
		t.Errorf("after rolling back 072, %d templates remain, want 7 (069's six plus the "+
			"foreign row); 072's down must delete only the six archetypes it added", afterV2)
	}
	// A name 072 introduced is gone, and a name it merely updated is not.
	for name, wantPresent := range map[string]bool{"Podcast": false, "Creator": true} {
		var n int
		if err := conn.QueryRow(ctx,
			`SELECT COUNT(*) FROM bio_templates WHERE name = $1`, name).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", name, err)
		}
		if (n > 0) != wantPresent {
			t.Errorf("%s present = %v after 072 rollback, want %v", name, n > 0, wantPresent)
		}
	}

	down069, err := os.ReadFile("../../migrations/069_bio_templates_seed.down.sql")
	if err != nil {
		t.Fatalf("read 069 down: %v", err)
	}
	if _, err := conn.Exec(ctx, string(down069)); err != nil {
		t.Fatalf("069 DOWN FAILED: %v", err)
	}

	var remaining int
	if err := conn.QueryRow(ctx, `SELECT COUNT(*) FROM bio_templates`).Scan(&remaining); err != nil {
		t.Fatalf("count: %v", err)
	}
	if remaining != 1 {
		t.Errorf("after rolling back both, %d templates remain, want exactly the 1 neither "+
			"migration created; a TRUNCATE-style down would destroy other rows", remaining)
	}
}
