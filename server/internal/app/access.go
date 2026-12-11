package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// credentialAllowsWorkspace reports whether the request's credential may name
// workspaceID. API keys and developer tokens are bound to one workspace: auth
// sets WorkspaceIDKey for them, and so do the public-API bridges. The helpers
// below only checked that the key's creator was a member, so a key made for
// workspace A could read and change every other workspace that person belongs
// to. A dashboard session has no bound workspace and is not affected. This is
// the same rule wsauth.Require applies to the internal packages.
func credentialAllowsWorkspace(ctx context.Context, workspaceID string) bool {
	bound := boundWorkspace(ctx)
	return bound == "" || strings.EqualFold(bound, strings.TrimSpace(workspaceID))
}

// boundWorkspace is the workspace an API key or token is bound to ("" for a
// dashboard session). The helpers that run their own membership SQL pass it as
// a query parameter and accept a row when it is empty or equals the row's
// workspace.
func boundWorkspace(ctx context.Context) string {
	bound, _ := ctx.Value(auth.WorkspaceIDKey).(string)
	return strings.ToLower(strings.TrimSpace(bound))
}

func workspaceAuthorized(ctx context.Context, workspaceID, userID string) (bool, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(userID) == "" {
		return false, nil
	}
	if !credentialAllowsWorkspace(ctx, workspaceID) {
		return false, nil
	}
	var exists bool
	err := db.Pool.QueryRow(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM workspaces w
			LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $2
			WHERE w.id = $1 AND w.deleted_at IS NULL AND (w.owner_id = $2 OR wm.user_id IS NOT NULL)
		)`, workspaceID, userID).Scan(&exists)
	return exists, err
}

// workspaceRoleRank orders roles for permission comparisons. The workspace
// owner outranks everyone; viewer/client are read-only.
var workspaceRoleRank = map[string]int{
	"viewer": 1,
	"client": 1,
	"editor": 2,
	"admin":  3,
	"owner":  4,
}

// effectiveWorkspaceRole returns the caller's role in a workspace ("owner" for
// the workspace owner, otherwise their workspace_members.role) and whether they
// are a member at all. Non-members get ("", false, nil).
func effectiveWorkspaceRole(ctx context.Context, workspaceID, userID string) (string, bool, error) {
	if strings.TrimSpace(workspaceID) == "" || strings.TrimSpace(userID) == "" {
		return "", false, nil
	}
	// Shape-check before querying. w.id is a UUID column compared against a text
	// parameter, so a junk ?workspace= value made Postgres fail the cast and the
	// caller turned that error into a 500 "Database error" instead of a 404.
	// Every handler taking ?workspace= was affected, not just one.
	if !looksLikeUUID(strings.TrimSpace(workspaceID)) {
		return "", false, nil
	}
	// An API key bound to another workspace is a non-member here (404), so every
	// caller of this helper and of requireWorkspaceAccess/RoleAtLeast gets it.
	if !credentialAllowsWorkspace(ctx, workspaceID) {
		return "", false, nil
	}
	var role string
	err := db.Pool.QueryRow(ctx,
		`SELECT CASE WHEN w.owner_id = $2 THEN 'owner' ELSE COALESCE(wm.role, '') END
		 FROM workspaces w
		 LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id = $2
		 WHERE w.id = $1 AND w.deleted_at IS NULL AND (w.owner_id = $2 OR wm.user_id IS NOT NULL)`,
		workspaceID, userID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return role, true, nil
}

// requireWorkspaceAccess authorizes a request against a workspace and enforces
// role-based access control:
//   - Non-members get 404 (existence is hidden).
//   - Reads (GET/HEAD) are allowed for any member.
//   - State-changing methods (POST/PUT/PATCH/DELETE) require editor+; viewers
//     and clients are read-only. This is the single choke point every
//     content handler funnels through, so it enforces RBAC app-wide.
func requireWorkspaceAccess(w http.ResponseWriter, r *http.Request, workspaceID, userID string) bool {
	role, isMember, err := effectiveWorkspaceRole(r.Context(), workspaceID, userID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return false
	}
	if !isMember {
		errorResponse(w, "Workspace not found or unauthorized", 404)
		return false
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		if workspaceRoleRank[role] < workspaceRoleRank["editor"] {
			errorResponse(w, "Your role has read-only access to this workspace", 403)
			return false
		}
	}
	return true
}

// requireWorkspaceRoleAtLeast authorizes a request and requires the caller to
// hold at least minRole (e.g. "admin" for member management / settings).
// Non-members get 404; insufficient role gets 403.
func requireWorkspaceRoleAtLeast(w http.ResponseWriter, r *http.Request, workspaceID, userID, minRole string) bool {
	role, isMember, err := effectiveWorkspaceRole(r.Context(), workspaceID, userID)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return false
	}
	if !isMember {
		errorResponse(w, "Workspace not found or unauthorized", 404)
		return false
	}
	if workspaceRoleRank[role] < workspaceRoleRank[minRole] {
		errorResponse(w, "Your role doesn't have permission to do this", 403)
		return false
	}
	return true
}

// Scoped-resource ownership checks
//
// Handlers frequently accept a secondary resource id alongside a workspace
// (a domain to publish under, a folder to file into, tags to apply, links to
// attach). Verifying the workspace alone is not enough: the secondary id has to
// belong to that same workspace, or it becomes a cross-tenant handle. These
// helpers are the single place that check is expressed.

// domainInWorkspace reports whether domainID is a live domain of workspaceID.
func domainInWorkspace(ctx context.Context, domainID, workspaceID string) (bool, error) {
	if strings.TrimSpace(domainID) == "" || strings.TrimSpace(workspaceID) == "" {
		return false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var exists bool
	err := db.Pool.QueryRow(dbCtx,
		`SELECT EXISTS(SELECT 1 FROM domains
		   WHERE id::text = $1 AND workspace_id::text = $2 AND deleted_at IS NULL)`,
		domainID, workspaceID).Scan(&exists)
	return exists, err
}

// folderInWorkspace reports whether folderID belongs to workspaceID.
func folderInWorkspace(ctx context.Context, folderID, workspaceID string) (bool, error) {
	if strings.TrimSpace(folderID) == "" || strings.TrimSpace(workspaceID) == "" {
		return false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var exists bool
	err := db.Pool.QueryRow(dbCtx,
		`SELECT EXISTS(SELECT 1 FROM folders WHERE id::text = $1 AND workspace_id::text = $2)`,
		folderID, workspaceID).Scan(&exists)
	return exists, err
}

// linkInWorkspace reports whether linkID belongs to workspaceID.
func linkInWorkspace(ctx context.Context, linkID, workspaceID string) (bool, error) {
	if strings.TrimSpace(linkID) == "" || strings.TrimSpace(workspaceID) == "" {
		return false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var exists bool
	err := db.Pool.QueryRow(dbCtx,
		`SELECT EXISTS(SELECT 1 FROM links
		   WHERE id::text = $1 AND workspace_id::text = $2 AND deleted_at IS NULL)`,
		linkID, workspaceID).Scan(&exists)
	return exists, err
}

// tagsAccessibleToUser filters tagIDs down to tags in workspaces the caller
// belongs to.
func tagsAccessibleToUser(ctx context.Context, tagIDs []string, userID string) ([]string, error) {
	if len(tagIDs) == 0 || strings.TrimSpace(userID) == "" {
		return nil, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx,
		`SELECT t.id::text FROM tags t
		 WHERE t.id = ANY($1::uuid[])
		   AND t.workspace_id IN (
		     SELECT w.id FROM workspaces w
		     LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		     WHERE w.deleted_at IS NULL AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)
		   )
		   AND ($3 = '' OR t.workspace_id::text = $3)`, tagIDs, userID, boundWorkspace(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// resolveAccessibleLink returns the workspace a link belongs to (nil for a
// personal/anonymous link) if the caller may access it at all: they created it,
// or they are a member of its workspace.
func resolveAccessibleLink(ctx context.Context, linkID, userID string) (*string, bool, error) {
	if strings.TrimSpace(linkID) == "" || strings.TrimSpace(userID) == "" {
		return nil, false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID *string
	err := db.Pool.QueryRow(dbCtx,
		`SELECT l.workspace_id::text FROM links l
		 WHERE l.id::text = $1 AND l.deleted_at IS NULL
		   AND (
		     l.user_id::text = $2
		     OR l.workspace_id IN (
		       SELECT w.id FROM workspaces w
		       LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		       WHERE w.deleted_at IS NULL AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)
		     )
		   )
		   AND ($3 = '' OR l.workspace_id IS NULL OR l.workspace_id::text = $3)`, linkID, userID, boundWorkspace(ctx)).Scan(&wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return wsID, true, nil
}

// authorizeLinkWrite authorizes a mutating operation on a link. It resolves
// access via resolveAccessibleLink and, for workspace-owned links, additionally
// enforces the workspace role rules (editor+ for writes). Writes the response on
// failure.
func authorizeLinkWrite(w http.ResponseWriter, r *http.Request, linkID, userID string) bool {
	wsID, ok, err := resolveAccessibleLink(r.Context(), linkID, userID)
	if err != nil {
		logger.Error("authorize link write", zap.String("link_id", linkID), zap.Error(err))
		errorResponse(w, "Database error", 500)
		return false
	}
	if !ok {
		errorResponse(w, "Link not found", 404)
		return false
	}
	if wsID != nil {
		return requireWorkspaceAccess(w, r, *wsID, userID)
	}
	return true
}

// maxWorkspaceShortCodes bounds the short-code lists loaded into memory to feed
// analytics and report queries.
const maxWorkspaceShortCodes = 10000

// workspaceShortCodes loads a workspace's live short codes, propagating errors
// instead of returning an empty slice (which rendered reports and
// analytics as legitimate-looking zeros).
func workspaceShortCodes(ctx context.Context, workspaceID string) ([]string, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	rows, err := db.Pool.Query(dbCtx,
		`SELECT short_code FROM links WHERE workspace_id = $1 AND deleted_at IS NULL LIMIT $2`,
		workspaceID, maxWorkspaceShortCodes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	codes := []string{}
	for rows.Next() {
		var sc string
		if err := rows.Scan(&sc); err != nil {
			return nil, err
		}
		codes = append(codes, sc)
	}
	return codes, rows.Err()
}

// folderAccessibleToUser reports whether folderID lives in a workspace the
// caller belongs to.
func folderAccessibleToUser(ctx context.Context, folderID, userID string) (bool, error) {
	if strings.TrimSpace(folderID) == "" || strings.TrimSpace(userID) == "" {
		return false, nil
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var exists bool
	err := db.Pool.QueryRow(dbCtx,
		`SELECT EXISTS(
			SELECT 1 FROM folders f
			WHERE f.id::text = $1
			  AND f.workspace_id IN (
			    SELECT w.id FROM workspaces w
			    LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
			    WHERE w.deleted_at IS NULL AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)
			  )
			  AND ($3 = '' OR f.workspace_id::text = $3)
		)`, folderID, userID, boundWorkspace(ctx)).Scan(&exists)
	return exists, err
}

// workspaceIDForResource resolves the owning workspace of a row in one of a
// fixed set of workspace-scoped tables, so callers can then run the resource
// through requireWorkspaceAccess (which enforces the editor+ rule on writes).
//
// The table name is matched against a closed allowlist, never interpolated
// from caller input.
func workspaceIDForResource(ctx context.Context, table, id string) (string, error) {
	var query string
	switch table {
	case "tags":
		query = `SELECT workspace_id::text FROM tags WHERE id::text = $1`
	case "folders":
		query = `SELECT workspace_id::text FROM folders WHERE id::text = $1`
	case "utm_templates":
		query = `SELECT workspace_id::text FROM utm_templates WHERE id::text = $1`
	case "pixels":
		query = `SELECT workspace_id::text FROM pixels WHERE id::text = $1`
	case "reports":
		query = `SELECT workspace_id::text FROM reports WHERE id::text = $1`
	case "qr_codes":
		query = `SELECT workspace_id::text FROM qr_codes WHERE id::text = $1`
	case "campaigns":
		query = `SELECT workspace_id::text FROM campaigns WHERE id::text = $1`
	default:
		return "", fmt.Errorf("workspaceIDForResource: unsupported table %q", table)
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID *string
	if err := db.Pool.QueryRow(dbCtx, query, id).Scan(&wsID); err != nil {
		return "", err
	}
	if wsID == nil {
		return "", nil
	}
	return *wsID, nil
}

// requireResourceAccess resolves a workspace-scoped resource's workspace and
// authorizes the request against it, enforcing the same role rules as every
// other content handler. Writes a 404 for a missing/foreign resource.
func requireResourceAccess(w http.ResponseWriter, r *http.Request, table, id, userID string) bool {
	wsID, err := workspaceIDForResource(r.Context(), table, id)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Not found", 404)
		return false
	}
	if err != nil {
		logger.Error("resolve resource workspace", zap.String("table", table), zap.Error(err))
		errorResponse(w, "Database error", 500)
		return false
	}
	if wsID == "" {
		errorResponse(w, "Not found", 404)
		return false
	}
	return requireWorkspaceAccess(w, r, wsID, userID)
}

// gateFeatureOnWrite blocks state-changing requests (POST/PUT/PATCH) unless the
// caller's plan includes featureName. Reads (GET) and DELETE pass through so a
// downgraded user can still view and clean up data they created while paid.
func gateFeatureOnWrite(featureName string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			saas.RequireFeature(featureName, next).ServeHTTP(w, r)
		default:
			next.ServeHTTP(w, r)
		}
	})
}

// isPlatformOperator reports whether userID holds a platform_role. Fails closed
// (true) on a lookup error: callers use it to refuse risky self-service paths.
func isPlatformOperator(ctx context.Context, userID string) bool {
	if db.Pool == nil {
		return true
	}
	var rolePtr *string
	if err := db.Pool.QueryRow(ctx, `SELECT platform_role FROM users WHERE id = $1`, userID).Scan(&rolePtr); err != nil {
		return true
	}
	return rolePtr != nil && strings.TrimSpace(*rolePtr) != ""
}
