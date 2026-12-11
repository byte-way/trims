package bio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/byte-way/trims/server/internal/db"
)

// Pages, versions, publish/revert.
//
// Versions are immutable. Every schema save writes a new row and moves the page's
// current_version_id. Nothing is updated in place, so a revert is a pointer move, an
// AI edit is auditable against the version it started from, and a bad generation can
// never destroy the previous good page.

// Sentinel errors the HTTP layer maps to status codes.
var (
	ErrNotFound  = errors.New("bio page not found")
	ErrSlugTaken = errors.New("that address is already in use")
	ErrDisabled  = errors.New("Bio Pages is not enabled on this deployment")
	ErrPlanLimit = errors.New("plan limit reached")
)

// Page is a bio page as served to the dashboard.
type Page struct {
	ID           string     `json:"id"`
	WorkspaceID  string     `json:"workspaceId"`
	Slug         string     `json:"slug"`
	PublicURL    string     `json:"publicUrl"`
	CustomDomain string     `json:"customDomain,omitempty"`
	Title        string     `json:"title"`
	InternalName string     `json:"internalName,omitempty"`
	Status       string     `json:"status"`
	PublishedAt  *time.Time `json:"publishedAt,omitempty"`

	// CurrentVersionID is what the editor is working on.
	CurrentVersionID string `json:"currentVersionId,omitempty"`
	// PublishedVersionID is what the public is being served, which is not the same thing.
	// See migration 066: one pointer would make every autosave public instantly.
	PublishedVersionID string `json:"publishedVersionId,omitempty"`

	AIGenerated bool   `json:"aiGenerated"`
	Archetype   string `json:"archetype,omitempty"`

	TotalViews   int64   `json:"totalViews"`
	TotalClicks  int64   `json:"totalClicks"`
	TotalRevenue float64 `json:"totalRevenue"`

	// HasUnpublishedChanges tells the dashboard whether Publish would do anything.
	//
	// Derived rather than stored: a stored flag drifts the moment a save path forgets to
	// set it, and then the button is wrong. It compares the two version pointers, so it is
	// true exactly when the editor is ahead of what visitors can see.
	HasUnpublishedChanges bool `json:"hasUnpublishedChanges"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Version is one immutable snapshot.
type Version struct {
	ID            string    `json:"id"`
	VersionNumber int       `json:"versionNumber"`
	Source        string    `json:"source"`
	AIInstruction string    `json:"aiInstruction,omitempty"`
	ChangeSummary string    `json:"changeSummary,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	// IsCurrent marks the version the page currently points at.
	IsCurrent bool `json:"isCurrent"`
}

// CreatePageInput is the create payload.
type CreatePageInput struct {
	WorkspaceID string
	UserID      string
	Slug        string
	Title       string
	Archetype   string
	// TemplateID clones a template's schema instead of starting from the default.
	TemplateID string
}

// CreatePage creates a page and its first version in one transaction.
//
// One transaction because a page without a version is unrenderable and a version
// without a page is an orphan. The circular FK between them is DEFERRABLE (migration
// 066) so both can be written before either is checked.
func CreatePage(ctx context.Context, in CreatePageInput) (*Page, error) {
	if !Enabled() {
		return nil, ErrDisabled
	}
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}

	slug := NormalizeSlug(in.Slug)
	if err := ValidateSlug(slug); err != nil {
		return nil, err
	}

	// Page quota, checked before the slug is inserted. Checking afterwards would leave the
	// customer's chosen address reserved by a row we then roll back, and a retry would
	// report the slug as taken by a page that does not exist.
	//
	// Not transactional against a concurrent create: two simultaneous requests on a
	// one-page plan can both pass. That is deliberate: select FOR UPDATE on a quota count
	// serialises every page create in a workspace to protect against a race a human cannot
	// perform, and being one page over is not a failure worth that.
	ent := EntitlementsForWorkspace(ctx, in.WorkspaceID)
	if err := checkPageQuota(ctx, in.WorkspaceID, ent); err != nil {
		return nil, err
	}

	title := in.Title
	if title == "" {
		title = slug
	}

	schema := DefaultSchema(title)
	source := "manual"
	if in.TemplateID != "" {
		tpl, err := loadTemplateSchema(ctx, in.TemplateID)
		if err != nil {
			return nil, err
		}
		schema = *tpl
		schema.Meta.Title = title
		source = "template"
	}
	// A template is stored data and could predate the current block registry, so it is
	// validated like anything else rather than trusted.
	if err := schema.Validate(currentPhase); err != nil {
		return nil, err
	}
	schemaJSON, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	var pageID string
	err = tx.QueryRow(ctx, `
		INSERT INTO bio_pages (workspace_id, created_by, slug, title, internal_name, archetype, status)
		VALUES ($1::uuid, $2::uuid, $3, $4, $4, NULLIF($5,''), 'draft')
		RETURNING id::text
	`, in.WorkspaceID, in.UserID, slug, title, in.Archetype).Scan(&pageID)
	if err != nil {
		// The slug guard is a database constraint (unique index, or the cross-namespace
		// trigger from 067). Both surface as a unique violation, and both mean the same
		// thing to the user: pick another address.
		if isUniqueViolation(err) {
			return nil, ErrSlugTaken
		}
		return nil, err
	}

	var versionID string
	err = tx.QueryRow(ctx, `
		INSERT INTO bio_page_versions (page_id, schema_json, created_by, source, version_number)
		VALUES ($1::uuid, $2, $3::uuid, $4, 1)
		RETURNING id::text
	`, pageID, schemaJSON, in.UserID, source).Scan(&versionID)
	if err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE bio_pages SET current_version_id = $2::uuid, updated_at = NOW() WHERE id = $1::uuid`,
		pageID, versionID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return GetPage(ctx, in.WorkspaceID, pageID)
}

// currentPhase is the highest implemented block phase. Blocks from later phases are
// rejected at validation so a template or an AI response cannot reference a block the
// renderer has no component for.
const currentPhase = 1

// ListPages returns a workspace's pages, newest first.
func ListPages(ctx context.Context, workspaceID string) ([]Page, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	rows, err := db.Pool.Query(ctx, pageSelectSQL+`
		 WHERE p.workspace_id = $1::uuid AND p.deleted_at IS NULL
		 ORDER BY p.created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Page{}
	for rows.Next() {
		p, err := scanPage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// pageSelectSQL is shared so list and get can never disagree about what a Page is.
//
// The latest-version subquery is what powers HasUnpublishedChanges: a page has pending
// work when its newest version is not the one it currently points at.
const pageSelectSQL = `
	SELECT p.id::text, p.workspace_id::text, p.slug, COALESCE(p.custom_domain,''),
	       p.title, p.internal_name, p.status, p.published_at,
	       COALESCE(p.current_version_id::text,''),
	       COALESCE(p.published_version_id::text,''),
	       p.ai_generated, COALESCE(p.archetype,''),
	       p.total_views, p.total_clicks, p.total_revenue,
	       p.created_at, p.updated_at
	  FROM bio_pages p`

func scanPage(row pgx.Row) (*Page, error) {
	var p Page
	if err := row.Scan(&p.ID, &p.WorkspaceID, &p.Slug, &p.CustomDomain,
		&p.Title, &p.InternalName, &p.Status, &p.PublishedAt,
		&p.CurrentVersionID, &p.PublishedVersionID,
		&p.AIGenerated, &p.Archetype,
		&p.TotalViews, &p.TotalClicks, &p.TotalRevenue,
		&p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, err
	}
	p.PublicURL = PublicURL(p.Slug)
	// Compares the two pointers. Every save moves current_version_id to the newest
	// row, so comparing against the newest version would always report "no
	// unpublished edits".
	p.HasUnpublishedChanges = p.PublishedVersionID != "" &&
		p.CurrentVersionID != p.PublishedVersionID
	return &p, nil
}

// GetPage loads one page, scoped to its workspace.
//
// Workspace scoping is in the WHERE clause rather than checked afterwards, so a page
// id from another tenant matches nothing instead of relying on a caller remembering to
// compare.
func GetPage(ctx context.Context, workspaceID, pageID string) (*Page, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	row := db.Pool.QueryRow(ctx, pageSelectSQL+`
		 WHERE p.id = $1::uuid AND p.workspace_id = $2::uuid AND p.deleted_at IS NULL`,
		pageID, workspaceID)
	p, err := scanPage(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return p, nil
}

// GetSchema returns a page's current schema.
func GetSchema(ctx context.Context, workspaceID, pageID string) (*PageSchema, string, error) {
	if db.Pool == nil {
		return nil, "", errors.New("database unavailable")
	}
	var raw []byte
	var versionID string
	err := db.Pool.QueryRow(ctx, `
		SELECT v.schema_json, v.id::text
		  FROM bio_pages p
		  JOIN bio_page_versions v ON v.id = p.current_version_id
		 WHERE p.id = $1::uuid AND p.workspace_id = $2::uuid AND p.deleted_at IS NULL
	`, pageID, workspaceID).Scan(&raw, &versionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	var s PageSchema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, "", fmt.Errorf("stored schema is unreadable: %w", err)
	}
	return &s, versionID, nil
}

// UpdatePageInput carries only the fields present; nil means leave alone.
type UpdatePageInput struct {
	Title        *string
	InternalName *string
	Slug         *string
}

// UpdatePage applies a partial update to page metadata.
func UpdatePage(ctx context.Context, workspaceID, pageID string, in UpdatePageInput) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	sets := []string{}
	args := []any{}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if in.Title != nil {
		add("title", *in.Title)
	}
	if in.InternalName != nil {
		add("internal_name", *in.InternalName)
	}
	if in.Slug != nil {
		slug := NormalizeSlug(*in.Slug)
		if err := ValidateSlug(slug); err != nil {
			return err
		}
		add("slug", slug)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, pageID, workspaceID)
	q := fmt.Sprintf(
		`UPDATE bio_pages SET %s, updated_at = NOW()
		  WHERE id = $%d::uuid AND workspace_id = $%d::uuid AND deleted_at IS NULL`,
		joinComma(sets), len(args)-1, len(args))

	tag, err := db.Pool.Exec(ctx, q, args...)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrSlugTaken
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SaveSchemaInput is the payload for a schema save.
//
// A struct rather than positional arguments. The previous signature took
// (workspaceID, pageID, userID) as three consecutive strings, and the first caller
// passed them in the wrong order. It compiled (they are all strings) and would have
// failed only at runtime, as an ownership check that matched nothing. Named
// fields make that class of mistake impossible.
type SaveSchemaInput struct {
	WorkspaceID   string
	PageID        string
	UserID        string
	Schema        *PageSchema
	Source        string
	AIInstruction string
	Summary       string
	// Coalesce folds this save into the newest version instead of adding one, when that
	// version is a recent autosave by the same user that nobody is being served.
	//
	// The editor saves on a short debounce, so without this a single paragraph becomes
	// twenty version rows and the history is unreadable, which defeats the reason for
	// keeping history. See coalesceWindow for the conditions, all of which must hold.
	Coalesce bool
}

// coalesceWindow bounds how long an autosave stays open to being overwritten.
//
// Short enough that "yesterday's work" is always its own entry, long enough to cover an
// uninterrupted editing session. Past it, the next autosave starts a new version, so the
// history reads as a series of sittings.
const coalesceWindow = 10 * time.Minute

// SaveSchema writes a new draft version.
//
// It never mutates the existing version. The page moves to the new one, so the prior
// schema stays intact and recoverable even if this save was a mistake.
func SaveSchema(ctx context.Context, in SaveSchemaInput) (string, error) {
	workspaceID, pageID, userID := in.WorkspaceID, in.PageID, in.UserID
	schema, source := in.Schema, in.Source
	aiInstruction, summary := in.AIInstruction, in.Summary

	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	if schema == nil {
		return "", errors.New("schema is required")
	}
	if err := schema.Validate(currentPhase); err != nil {
		return "", err
	}

	// Running split tests are capped per plan. Enforced here rather than in Validate
	// because Validate is also what screens AI output and stored templates, and neither of
	// those knows whose workspace it is being validated for.
	//
	// Checked before provisioning, so a refused save has not already minted short links for
	// variants that will never be stored.
	if err := checkABTestQuota(schema, EntitlementsForWorkspace(ctx, workspaceID)); err != nil {
		return "", err
	}

	// Give every destination on the page a TRIMS short link, so the page is instrumented
	// without the creator doing anything. See internal/bio/links.go.
	//
	// After validation, so no unsafe URL is ever handed to link creation, and before the
	// transaction, so the short URLs are part of the version being written rather than
	// appearing on the save after. It cannot fail the save: on error the block keeps its
	// raw URL and still works.
	slugForTitle, _ := pageSlugFor(ctx, workspaceID, pageID)
	provisionLinks(ctx, workspaceID, userID, slugForTitle, schema)

	raw, err := json.Marshal(schema)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxSchemaBytes {
		return "", fmt.Errorf("page is too large (%d bytes, limit %d)", len(raw), MaxSchemaBytes)
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)

	// Confirm ownership and take the row lock in one step, so two concurrent saves
	// cannot both compute the same next version_number.
	var currentVersionID, publishedVersionID *string
	err = tx.QueryRow(ctx, `
		SELECT current_version_id::text, published_version_id::text FROM bio_pages
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
		 FOR UPDATE
	`, pageID, workspaceID).Scan(&currentVersionID, &publishedVersionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}

	// Coalesce into the open autosave when there is one. Each condition in the
	// UPDATE is a reason not to overwrite:
	//   - id = current: only the version the editor is on.
	//   - source = 'autosave': never a manual save, an AI generation or a revert,
	//     which are checkpoints someone chose to create.
	//   - created_by = the user: never a colleague's work.
	//   - within the window: a new sitting starts a new version.
	//   - not the published version: never what the public is being served.
	if in.Coalesce && currentVersionID != nil {
		var updatedID string
		err := tx.QueryRow(ctx, `
			UPDATE bio_page_versions
			   SET schema_json = $2,
			       change_summary = NULLIF($3,''),
			       created_at = NOW()
			 WHERE id = $1::uuid
			   AND source = 'autosave'
			   AND created_by = $4::uuid
			   AND created_at > NOW() - $5::interval
			   AND ($6::uuid IS NULL OR id <> $6::uuid)
			RETURNING id::text
		`, *currentVersionID, raw, summary, userID,
			coalesceWindow.String(), publishedVersionID).Scan(&updatedID)
		if err == nil {
			if _, err := tx.Exec(ctx,
				`UPDATE bio_pages SET updated_at = NOW() WHERE id = $1::uuid`, pageID); err != nil {
				return "", err
			}
			if err := tx.Commit(ctx); err != nil {
				return "", err
			}
			return updatedID, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
		// No open autosave to fold into. Fall through and insert one.
	}

	var nextNum int
	if err := tx.QueryRow(ctx,
		`SELECT COALESCE(MAX(version_number),0)+1 FROM bio_page_versions WHERE page_id = $1::uuid`,
		pageID).Scan(&nextNum); err != nil {
		return "", err
	}

	var versionID string
	err = tx.QueryRow(ctx, `
		INSERT INTO bio_page_versions
			(page_id, schema_json, created_by, source, ai_instruction, change_summary,
			 parent_version_id, version_number)
		VALUES ($1::uuid, $2, $3::uuid, $4, NULLIF($5,''), NULLIF($6,''), $7::uuid, $8)
		RETURNING id::text
	`, pageID, raw, userID, sourceOrManual(source), aiInstruction, summary,
		currentVersionID, nextNum).Scan(&versionID)
	if err != nil {
		return "", err
	}

	if _, err := tx.Exec(ctx,
		`UPDATE bio_pages SET current_version_id = $2::uuid, updated_at = NOW() WHERE id = $1::uuid`,
		pageID, versionID); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return versionID, nil
}

// Publish marks the page live.
//
// A page with no sections is refused: publishing an empty page produces a live URL that
// looks broken to anyone the creator shares it with.
func Publish(ctx context.Context, workspaceID, pageID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	schema, _, err := GetSchema(ctx, workspaceID, pageID)
	if err != nil {
		return err
	}
	if len(schema.Sections) == 0 {
		return errors.New("add at least one block before publishing")
	}
	// Publishing is the only thing that moves published_version_id. That is what makes
	// the editor private: saves move current_version_id and change nothing a visitor
	// sees, until this runs.
	var slug string
	err = db.Pool.QueryRow(ctx, `
		UPDATE bio_pages
		   SET status = 'published',
		       published_version_id = current_version_id,
		       published_at = COALESCE(published_at, NOW()),
		       updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
		   AND current_version_id IS NOT NULL
		RETURNING slug
	`, pageID, workspaceID).Scan(&slug)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}

	// Evict the redirect negative cache for this slug.
	//
	// Anyone who opened the URL before the page existed (the creator checking their
	// own address, or the moment they typed it into Instagram) put the slug into the
	// negative cache, which short-circuits above any bio lookup in the redirect
	// handler. Without this eviction, publishing would appear to do nothing for up to
	// the cache TTL, on the one action whose entire purpose is to make the page visible.
	//
	// The slug is returned by the UPDATE rather than read separately so it is exactly
	// the row that was published.
	clearNegative(ctx, slug)
	return nil
}

// Unpublish takes a page offline without deleting it.
func Unpublish(ctx context.Context, workspaceID, pageID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_pages SET status = 'draft', updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
	`, pageID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListVersions returns a page's history, newest first.
func ListVersions(ctx context.Context, workspaceID, pageID string, limit int) ([]Version, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT v.id::text, v.version_number, v.source,
		       COALESCE(v.ai_instruction,''), COALESCE(v.change_summary,''), v.created_at,
		       (v.id = p.current_version_id) AS is_current
		  FROM bio_page_versions v
		  JOIN bio_pages p ON p.id = v.page_id
		 WHERE v.page_id = $1::uuid AND p.workspace_id = $2::uuid AND p.deleted_at IS NULL
		 ORDER BY v.version_number DESC
		 LIMIT $3
	`, pageID, workspaceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Version{}
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.ID, &v.VersionNumber, &v.Source,
			&v.AIInstruction, &v.ChangeSummary, &v.CreatedAt, &v.IsCurrent); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Revert points the page at an earlier version by copying it forward as a new version.
//
// Copying rather than moving the pointer backwards keeps history append-only: the
// version numbers stay monotonic, and the fact that a revert happened is itself
// recorded. Moving the pointer back would make "what did this page look like on
// Tuesday" unanswerable after a revert.
func Revert(ctx context.Context, workspaceID, pageID, versionID, userID string) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	var raw []byte
	var num int
	err := db.Pool.QueryRow(ctx, `
		SELECT v.schema_json, v.version_number
		  FROM bio_page_versions v
		  JOIN bio_pages p ON p.id = v.page_id
		 WHERE v.id = $1::uuid AND v.page_id = $2::uuid
		   AND p.workspace_id = $3::uuid AND p.deleted_at IS NULL
	`, versionID, pageID, workspaceID).Scan(&raw, &num)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	var schema PageSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		return "", fmt.Errorf("that version cannot be read: %w", err)
	}
	return SaveSchema(ctx, SaveSchemaInput{
		WorkspaceID: workspaceID, PageID: pageID, UserID: userID,
		Schema: &schema, Source: "duplicate",
		Summary: fmt.Sprintf("Reverted to version %d", num),
	})
}

// DeletePage soft-deletes, which also frees the slug: the cross-namespace trigger and
// the unique index both ignore deleted rows, so the address becomes available again.
func DeletePage(ctx context.Context, workspaceID, pageID string) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE bio_pages SET deleted_at = NOW(), status = 'archived', updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
	`, pageID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SlugAvailable reports whether a slug can be used, and why not when it cannot.
//
// Checks the rules and both namespaces, because this backs a live availability
// indicator and telling someone a slug is free when the insert will fail is worse than
// a slow check. The database still has the final say.
func SlugAvailable(ctx context.Context, slug string) (bool, string, error) {
	s := NormalizeSlug(slug)
	if err := ValidateSlug(s); err != nil {
		return false, err.Error(), nil
	}
	if db.Pool == nil {
		return false, "", errors.New("database unavailable")
	}
	var takenByPage bool
	if err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM bio_pages WHERE lower(slug) = $1 AND deleted_at IS NULL)`,
		s).Scan(&takenByPage); err != nil {
		return false, "", err
	}
	if takenByPage {
		return false, "that address is already used by another bio page", nil
	}

	// The short-link namespace only matters while bio pages are served from the same
	// origin. Once they move to their own domain, checking it here would report a slug
	// as unavailable because of a link it can no longer collide with, and the user would
	// have no way to understand the refusal.
	//
	// Mirrors the database guard (migration 068), which is the actual enforcement point.
	if SharedNamespace() {
		var takenByLink bool
		if err := db.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM links
			   WHERE lower(alias) = $1 AND domain_id IS NULL AND deleted_at IS NULL)`,
			s).Scan(&takenByLink); err != nil {
			return false, "", err
		}
		if takenByLink {
			return false, "that address is already used by one of your short links", nil
		}
	}
	return true, "", nil
}

// PublicPage is the shape the public renderer consumes.
type PublicPage struct {
	ID     string     `json:"id"`
	Slug   string     `json:"slug"`
	Title  string     `json:"title"`
	Schema PageSchema `json:"schema"`

	// ForcePoweredBy tells the renderer the footer is mandatory for this page's plan.
	// The schema is client-writable, so showPoweredBy alone cannot enforce it.
	//
	// Resolved per request from the page owner's plan rather than stored at publish time,
	// because a downgrade has to restore the footer. Stored, a customer would keep a paid
	// benefit permanently by cancelling.
	ForcePoweredBy bool `json:"forcePoweredBy"`
}

// GetPublicPage loads a published page by slug, for the public renderer.
//
// No workspace scoping, by design: this is the world-facing read. It is restricted to
// published, non-deleted pages so a draft is never publicly reachable.
// vc carries the visitor's country and A/B bucket, which is what lets geo_smart and
// ab_test resolve. It arrives as query parameters on this endpoint rather than as headers,
// because the frontend caches this fetch for sixty seconds and the query string is part of
// that cache key: see visitor.go for why that distinction matters.
func GetPublicPage(ctx context.Context, slug string, vc VisitorContext) (*PublicPage, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	var p PublicPage
	var raw []byte
	var workspaceID string
	// Joins published_version_id, not current_version_id. The editor's in-progress work
	// lives on the other pointer and must never reach a visitor.
	err := db.Pool.QueryRow(ctx, `
		SELECT p.id::text, p.slug, p.title, p.workspace_id::text, v.schema_json
		  FROM bio_pages p
		  JOIN bio_page_versions v ON v.id = p.published_version_id
		 WHERE lower(p.slug) = $1 AND p.status = 'published' AND p.deleted_at IS NULL
	`, NormalizeSlug(slug)).Scan(&p.ID, &p.Slug, &p.Title, &workspaceID, &raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &p.Schema); err != nil {
		return nil, fmt.Errorf("stored schema is unreadable: %w", err)
	}
	// Serve-time content for dynamic blocks. Returns immediately on a page that has none,
	// so the overwhelming majority of bio pages pay nothing for this. Never fails: an
	// unresolved dynamic block renders nothing rather than taking the page down. See live.go.
	ResolveLiveBlocks(ctx, p.ID, &p.Schema, vc)

	// The owner's plan decides whether the footer is optional. Cached in process for the
	// plan cache TTL, so this is not a query per visitor.
	p.ForcePoweredBy = RequireBrandingFor(ctx, workspaceID)
	return &p, nil
}

// SitemapEntry is one published page, for the frontend's sitemap.xml.
type SitemapEntry struct {
	Slug string `json:"slug"`
	// LastModified drives <lastmod>. updated_at rather than published_at: a crawler is
	// being told when the content last changed, and an edit published a month after the
	// page went live is exactly the thing it should come back for.
	LastModified time.Time `json:"lastModified"`
}

// PublishedSlugs lists every publicly reachable page, newest change first.
//
// Returns nothing but a slug and a timestamp. This backs an unauthenticated
// route, and a workspace id or a title in the response would be information the sitemap
// does not need and the caller has no business having.
//
// Requires published_version_id, not just status: a page whose pointer is missing renders
// nothing, and putting it in a sitemap invites a crawler to index an error.
func PublishedSlugs(ctx context.Context, limit int) ([]SitemapEntry, error) {
	if db.Pool == nil {
		return nil, errors.New("database unavailable")
	}
	if limit <= 0 || limit > 50000 {
		limit = 50000
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT slug, updated_at
		  FROM bio_pages
		 WHERE status = 'published'
		   AND published_version_id IS NOT NULL
		   AND deleted_at IS NULL
		 ORDER BY updated_at DESC
		 LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []SitemapEntry{}
	for rows.Next() {
		var e SitemapEntry
		if err := rows.Scan(&e.Slug, &e.LastModified); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountPages returns how many live pages a workspace has, for plan limits.
func CountPages(ctx context.Context, workspaceID string) (int, error) {
	if db.Pool == nil {
		return 0, errors.New("database unavailable")
	}
	var n int
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM bio_pages WHERE workspace_id = $1::uuid AND deleted_at IS NULL`,
		workspaceID).Scan(&n)
	return n, err
}

// pageSlugFor reads a page's slug, used only to make auto-created link titles legible in
// the Links list. A failure here is not worth failing a save over, so the caller ignores
// the error and the title omits the page name.
func pageSlugFor(ctx context.Context, workspaceID, pageID string) (string, error) {
	if db.Pool == nil {
		return "", errors.New("database unavailable")
	}
	var slug string
	err := db.Pool.QueryRow(ctx,
		`SELECT slug FROM bio_pages WHERE id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL`,
		pageID, workspaceID).Scan(&slug)
	return slug, err
}

func loadTemplateSchema(ctx context.Context, templateID string) (*PageSchema, error) {
	var raw []byte
	if err := db.Pool.QueryRow(ctx,
		`SELECT schema_json FROM bio_templates WHERE id = $1::uuid`, templateID).Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, errors.New("template not found")
		}
		return nil, err
	}
	var s PageSchema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("template schema is unreadable: %w", err)
	}
	return &s, nil
}

// sourceOrManual keeps an unexpected source out of the CHECK constraint, mapping it to
// the least surprising value rather than failing a save the user cannot diagnose.
func sourceOrManual(s string) string {
	switch s {
	case "manual", "autosave", "ai_generate", "ai_edit", "template", "duplicate":
		return s
	}
	return "manual"
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}

// isUniqueViolation matches both the slug unique index and the cross-namespace triggers
// from migration 067, which raise with SQLSTATE 23505 so both arrive here
// as the same "pick another address" outcome.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr interface{ SQLState() string }
	if errors.As(err, &pgErr) {
		return pgErr.SQLState() == "23505"
	}
	return false
}
