package app

import (
	"testing"
)

// requireWorkspaceRole role table

func TestWorkspaceRoleRankCoversEveryRole(t *testing.T) {
	// workspaceRoleRank is the single source of truth for roles; assert it knows
	// every role the app can assign, "editor" and "client" included, and orders
	// them correctly.
	for _, role := range []string{"viewer", "client", "editor", "admin", "owner"} {
		if workspaceRoleRank[role] == 0 {
			t.Errorf("workspaceRoleRank is missing role %q", role)
		}
	}
	if workspaceRoleRank["editor"] <= workspaceRoleRank["viewer"] {
		t.Errorf("editor must outrank viewer")
	}
	if workspaceRoleRank["admin"] <= workspaceRoleRank["editor"] {
		t.Errorf("admin must outrank editor")
	}
	if workspaceRoleRank["owner"] <= workspaceRoleRank["admin"] {
		t.Errorf("owner must outrank admin")
	}
	// viewer and client are both read-only and must rank below editor.
	if workspaceRoleRank["client"] >= workspaceRoleRank["editor"] {
		t.Errorf("client must be read-only (below editor)")
	}
}
