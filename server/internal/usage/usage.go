// Package usage counts what a workspace has consumed against its plan.
// Enforcement and the dashboard both call it, so they always agree.
//
//   - Every count excludes soft-deleted rows.
//   - Every count returns its error instead of reporting zero usage.
//   - Each metric has one definition; seats, for instance, are always the owner
//     plus members.
//
// The SQL lives in named constants so tests can check every predicate without a
// database.
package usage

import (
	"context"
	"fmt"

	"github.com/byte-way/trims/server/internal/db"
)

// Workspace ids arrive as strings from URL paths and JSON bodies alike, so these
// queries cast the parameter rather than the column: `= $1::uuid` keeps the index
// on workspace_id usable, where `workspace_id::text = $1` would not.
const (
	domainsSQL = `
		SELECT COUNT(*) FROM domains
		 WHERE workspace_id = $1::uuid AND deleted_at IS NULL`

	linksThisMonthSQL = `
		SELECT COUNT(*) FROM links
		 WHERE workspace_id = $1::uuid
		   AND deleted_at IS NULL
		   AND created_at >= date_trunc('month', CURRENT_TIMESTAMP)`

	linksTotalSQL = `
		SELECT COUNT(*) FROM links
		 WHERE workspace_id = $1::uuid AND deleted_at IS NULL`

	clicksTotalSQL = `
		SELECT COALESCE(SUM(click_count), 0) FROM links
		 WHERE workspace_id = $1::uuid AND deleted_at IS NULL`

	// Seats are the owner UNION the members: the owner has to be counted, and a
	// member row for the owner must not be double counted.
	membersSQL = `
		SELECT COUNT(*) FROM (
		  SELECT w.owner_id AS uid FROM workspaces w
		   WHERE w.id = $1::uuid AND w.owner_id IS NOT NULL
		  UNION
		  SELECT wm.user_id AS uid FROM workspace_members wm
		   WHERE wm.workspace_id = $1::uuid
		) seats`

	// Both references to workspaces are filtered: the outer count and the
	// subquery resolving the owner.
	workspacesForOwnerSQL = `
		SELECT COUNT(*) FROM workspaces
		 WHERE deleted_at IS NULL
		   AND owner_id = (
		     SELECT owner_id FROM workspaces
		      WHERE id = $1::uuid AND deleted_at IS NULL
		   )`
)

// count runs a single-value query with the standard timeout.
func count(ctx context.Context, label, query string, args ...any) (int, error) {
	if db.Pool == nil {
		return 0, fmt.Errorf("usage %s: no database", label)
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var n int
	if err := db.Pool.QueryRow(dbCtx, query, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("usage %s: %w", label, err)
	}
	return n, nil
}

// Domains is the number of domains counting against the workspace's plan limit.
// Soft-deleted domains are excluded, although their row still holds the global
// UNIQUE (domain) slot.
func Domains(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "domains", domainsSQL, workspaceID)
}

// LinksThisMonth counts links created since the start of the current month.
func LinksThisMonth(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "links this month", linksThisMonthSQL, workspaceID)
}

// LinksTotal counts every live link in the workspace.
func LinksTotal(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "links total", linksTotalSQL, workspaceID)
}

// ClicksTotal sums recorded clicks across the workspace's live links.
func ClicksTotal(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "clicks total", clicksTotalSQL, workspaceID)
}

// Members counts the seats a workspace occupies: the owner plus every distinct
// member. The owner is counted explicitly, since older workspaces have no member
// row for the owner. Membership is removed with a hard DELETE, so there is no
// soft-delete filter.
func Members(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "members", membersSQL, workspaceID)
}

// WorkspacesForOwnerOf counts the live workspaces belonging to the owner of the
// given workspace, which is what the plan's workspace limit applies to.
func WorkspacesForOwnerOf(ctx context.Context, workspaceID string) (int, error) {
	return count(ctx, "workspaces", workspacesForOwnerSQL, workspaceID)
}
