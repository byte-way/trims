package usage

import (
	"context"
	"strings"
	"testing"
)

// Every counter must exclude soft-deleted rows, or the usage card would count
// removed domains and show a workspace as nearly out of allowance.
//
// There is no test database here, so what is asserted is the SQL itself. That is
// the whole content of these functions, and a missing predicate is the defect
// this package exists to prevent.

type queryCase struct {
	name  string
	sql   string
	table string
}

// softDeleteAware is every counter whose underlying table has a deleted_at.
func softDeleteAware() []queryCase {
	return []queryCase{
		{"Domains", domainsSQL, "domains"},
		{"LinksThisMonth", linksThisMonthSQL, "links"},
		{"LinksTotal", linksTotalSQL, "links"},
		{"ClicksTotal", clicksTotalSQL, "links"},
		{"WorkspacesForOwnerOf", workspacesForOwnerSQL, "workspaces"},
	}
}

func TestCounters_ExcludeSoftDeletedRows(t *testing.T) {
	for _, c := range softDeleteAware() {
		if !strings.Contains(c.sql, "deleted_at IS NULL") {
			t.Fatalf("%s counts %s without excluding soft-deleted rows; removed items "+
				"would keep consuming the plan's allowance", c.name, c.table)
		}
	}
}

// WorkspacesForOwnerOf has two references to workspaces: the outer count and the
// subquery resolving the owner. Both need filtering, or a deleted workspace still
// counts toward the limit.
func TestWorkspacesCounter_FiltersBothReferences(t *testing.T) {
	if n := strings.Count(workspacesForOwnerSQL, "deleted_at IS NULL"); n < 2 {
		t.Fatalf("workspaces query has %d soft-delete filters, want 2 (outer count "+
			"and the owner subquery)", n)
	}
}

// Seats mean owner plus members. Counting workspace_members alone under-reports
// by one for workspaces created before owners got an automatic member row, and it
// is what made the two usage endpoints disagree.
func TestMembersCounter_IncludesTheOwner(t *testing.T) {
	if !strings.Contains(membersSQL, "owner_id") {
		t.Fatal("members query ignores the owner, so a full workspace shows a free seat")
	}
	if !strings.Contains(membersSQL, "UNION") {
		t.Fatal("members query should UNION owner and members so a member who is " +
			"also the owner is not counted twice")
	}
}

// The parameter is cast, not the column. Casting the column (workspace_id::text)
// would prevent the index on it being used.
func TestCounters_CastTheParameterNotTheColumn(t *testing.T) {
	all := append(softDeleteAware(), queryCase{"Members", membersSQL, "workspaces"})
	for _, c := range all {
		if strings.Contains(c.sql, "workspace_id::text") || strings.Contains(c.sql, "w.id::text") {
			t.Fatalf("%s casts the column instead of the parameter, defeating the index", c.name)
		}
		if !strings.Contains(c.sql, "$1::uuid") {
			t.Fatalf("%s does not cast the parameter to uuid; a string argument would "+
				"fail or force a scan", c.name)
		}
	}
}

// A counting failure must surface as an error, never as a zero. Reporting "0 used"
// on a database hiccup is as misleading as over-counting, just in the direction
// that hides a workspace sitting at its cap.
func TestCounters_ReturnErrorRatherThanZeroWithoutADatabase(t *testing.T) {
	ctx := context.Background()
	ws := "11111111-1111-1111-1111-111111111111"

	for name, fn := range map[string]func(context.Context, string) (int, error){
		"Domains":              Domains,
		"LinksThisMonth":       LinksThisMonth,
		"LinksTotal":           LinksTotal,
		"ClicksTotal":          ClicksTotal,
		"Members":              Members,
		"WorkspacesForOwnerOf": WorkspacesForOwnerOf,
	} {
		n, err := fn(ctx, ws)
		if err == nil {
			t.Fatalf("%s returned no error with no database", name)
		}
		if n != 0 {
			t.Fatalf("%s returned %d alongside an error; callers must not use it", name, n)
		}
		if !strings.Contains(err.Error(), "usage ") {
			t.Fatalf("%s error %q does not identify the metric", name, err)
		}
	}
}
