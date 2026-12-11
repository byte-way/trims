package app

// Data-access tests that need no database: CSV formula
// neutralising, API-key workspace binding, the history-clamp plan source, and
// report recipient validation.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/saas"
)

const (
	testOwnWorkspace   = "11111111-1111-1111-1111-111111111111"
	testOtherWorkspace = "22222222-2222-2222-2222-222222222222"
)

func TestSanitizeCSVFieldNeutralisesFormulas(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`=HYPERLINK("https://evil.example","x")`, `'=HYPERLINK("https://evil.example","x")`},
		{"+cmd", "'+cmd"},
		{"-2+3", "'-2+3"},
		{"@SUM(A1)", "'@SUM(A1)"},
		{"\t=1", "'\t=1"},
		{"\r=1", "'\r=1"},
		// A formula after leading whitespace or a newline was missed by the old
		// first-byte check.
		{" =1+1", "' =1+1"},
		{"\n=1+1", "'\n=1+1"},
		{"Plain title", "Plain title"},
		{"https://example.com/a?b=c", "https://example.com/a?b=c"},
		{"", ""},
	} {
		if got := sanitizeCSVField(tc.in); got != tc.want {
			t.Errorf("sanitizeCSVField(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// csvEscape feeds /api/user/export and the campaign CSV export, so a scraped
// link title like =HYPERLINK(...) must not run in a spreadsheet.
func TestCSVEscapeNeutralisesThenQuotes(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`=HYPERLINK("https://evil.example","click")`, `"'=HYPERLINK(""https://evil.example"",""click"")"`},
		{"=1+1", "'=1+1"},
		{"a,b", `"a,b"`},
		{"plain", "plain"},
	} {
		if got := csvEscape(tc.in); got != tc.want {
			t.Errorf("csvEscape(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCredentialBoundToItsWorkspace(t *testing.T) {
	key := context.WithValue(context.Background(), auth.WorkspaceIDKey, testOwnWorkspace)
	if !credentialAllowsWorkspace(key, testOwnWorkspace) || !credentialAllowsWorkspace(key, strings.ToUpper(testOwnWorkspace)) {
		t.Fatal("a key may name its own workspace")
	}
	if credentialAllowsWorkspace(key, testOtherWorkspace) {
		t.Fatal("a key bound to one workspace must not name another")
	}
	if !credentialAllowsWorkspace(context.Background(), testOtherWorkspace) {
		t.Fatal("a dashboard session has no bound workspace")
	}
	// The SQL predicates compare against workspace_id::text, which Postgres
	// prints in lower case.
	upper := context.WithValue(context.Background(), auth.WorkspaceIDKey, " "+strings.ToUpper(testOwnWorkspace)+" ")
	if got := boundWorkspace(upper); got != testOwnWorkspace {
		t.Fatalf("boundWorkspace = %q", got)
	}
	if got := boundWorkspace(context.Background()); got != "" {
		t.Fatalf("session boundWorkspace = %q", got)
	}

	// The role helpers answer "not a member" for the other workspace before any
	// query runs (db.Pool is nil in unit tests, so reaching the database panics).
	if role, member, err := effectiveWorkspaceRole(key, testOtherWorkspace, "user-1"); member || role != "" || err != nil {
		t.Fatalf("effectiveWorkspaceRole: role=%q member=%v err=%v", role, member, err)
	}
	if ok, err := workspaceAuthorized(key, testOtherWorkspace, "user-1"); ok || err != nil {
		t.Fatalf("workspaceAuthorized: ok=%v err=%v", ok, err)
	}

	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		r := httptest.NewRequest(method, "/api/team?workspace="+testOtherWorkspace, nil).WithContext(key)
		w := httptest.NewRecorder()
		if requireWorkspaceAccess(w, r, testOtherWorkspace, "user-1") {
			t.Fatalf("%s: requireWorkspaceAccess let a key reach another workspace", method)
		}
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s: want 404, got %d", method, w.Code)
		}
		w = httptest.NewRecorder()
		if requireWorkspaceRoleAtLeast(w, r, testOtherWorkspace, "user-1", "viewer") || w.Code != http.StatusNotFound {
			t.Fatalf("%s: requireWorkspaceRoleAtLeast: want 404, got %d", method, w.Code)
		}
	}
}

// A workspace id in the query string must not lift the history limit unless the
// caller belongs to it. A key bound elsewhere is a non-member, so this runs
// without a database.
func TestHistoryClampIgnoresForeignWorkspacePlan(t *testing.T) {
	key := context.WithValue(context.Background(), auth.WorkspaceIDKey, testOwnWorkspace)
	plan, err := analyticsPlanFor(key, "user-1", testOtherWorkspace)
	if err != nil {
		t.Fatal(err)
	}
	if plan.AnalyticsRetentionDays != saas.FreePlanHistoryDays() {
		t.Fatalf("non-member got %d days of history, want the free plan's %d",
			plan.AnalyticsRetentionDays, saas.FreePlanHistoryDays())
	}
}

func TestReportRecipientsValidatedAndCapped(t *testing.T) {
	got, err := normalizeReportRecipients(" Ana@Example.com; bob@example.org , ana@example.com ")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "ana@example.com,bob@example.org" {
		t.Fatalf("got %v", got)
	}
	if _, err := normalizeReportRecipients("ana@example.com, not-an-address"); err == nil {
		t.Fatal("an invalid address must be refused")
	}
	many := []string{}
	for i := 0; i <= maxReportRecipients; i++ {
		many = append(many, fmt.Sprintf("user%d@example.com", i))
	}
	if _, err := normalizeReportRecipients(strings.Join(many, ",")); err == nil {
		t.Fatalf("more than %d recipients must be refused", maxReportRecipients)
	}
	if got, err := normalizeReportRecipients(""); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v %v", got, err)
	}
	// Addresses that signup accepts must pass (the builder pre-fills the user's
	// own); display names and header-breaking input must not.
	if got, err := normalizeReportRecipients("o'brien@example.com"); err != nil || len(got) != 1 {
		t.Fatalf("apostrophe address refused: %v %v", got, err)
	}
	for _, bad := range []string{"Bob <bob@example.com>", "bob@example.com\r\nBcc: x@example.com", "@example.com"} {
		if _, err := normalizeReportRecipients(bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}

	// Stored lists may predate validation: the send path drops junk and
	// duplicates, never mails more than the cap, and counts what it left out.
	sent, skipped := reportRecipientsForSend("junk, a@example.com, A@example.com, " + strings.Join(many, ","))
	if len(sent) != maxReportRecipients || sent[0] != "a@example.com" {
		t.Fatalf("send list = %v", sent)
	}
	if skipped != 3 { // "junk" plus the two addresses over the cap
		t.Fatalf("skipped = %d, want 3", skipped)
	}
}
