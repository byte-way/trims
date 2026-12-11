package embed

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

func embedTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TRIMS_TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TRIMS_TEST_DATABASE_URL is not set; embed SQL is unverified")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	schema := "trims_embed_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		admin.Close(ctx)
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		admin.Close(context.Background())
	})
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	previous := db.Pool
	db.Pool = pool
	t.Cleanup(func() {
		db.Pool = previous
		pool.Close()
	})
	// Production column types (migrations 012, 030, 033).
	if _, err := pool.Exec(ctx, `
		CREATE TABLE workspaces (id UUID PRIMARY KEY, owner_id UUID NOT NULL, deleted_at TIMESTAMPTZ);
		CREATE TABLE workspace_members (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, user_id UUID NOT NULL, role TEXT NOT NULL, UNIQUE (workspace_id, user_id));
		CREATE TABLE links (id UUID PRIMARY KEY, workspace_id UUID, short_code TEXT NOT NULL,
			click_count BIGINT NOT NULL DEFAULT 0, deleted_at TIMESTAMPTZ);
		CREATE TABLE analytics_events (short_code TEXT, created_at TIMESTAMPTZ DEFAULT NOW(),
			is_bot BOOLEAN DEFAULT FALSE, country TEXT);
		CREATE TABLE embed_tokens (id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL, hashed_token TEXT NOT NULL UNIQUE, partial_token TEXT,
			scopes TEXT, expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			user_id UUID, link_id UUID);
	`); err != nil {
		t.Fatalf("create tables: %v", err)
	}
	return pool
}

// The plan source and the embed access rules, against
// PostgreSQL.
func TestPGEmbedTokenLifecycle(t *testing.T) {
	pool := embedTestPool(t)
	ctx := context.Background()
	owner, ws, other := uuid.NewString(), uuid.NewString(), uuid.NewString()
	link, foreignLink := uuid.NewString(), uuid.NewString()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO workspaces (id, owner_id) VALUES ($1, $3), ($2, $3)`, []any{ws, other, owner}},
		{`INSERT INTO links (id, workspace_id, short_code, click_count) VALUES ($1, $2, 'abc', 7), ($3, $4, 'zzz', 99)`,
			[]any{link, ws, foreignLink, other}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	prev := workspacePlanAllows
	t.Cleanup(func() { workspacePlanAllows = prev })
	workspacePlanAllows = func(ctx context.Context, wsID string) bool { return wsID == ws }

	create := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/embed-tokens", strings.NewReader(body))
		rctx := context.WithValue(r.Context(), auth.UserIDKey, owner)
		rctx = context.WithValue(rctx, auth.AuthMethodKey, auth.AuthMethodSession)
		rec := httptest.NewRecorder()
		HandleCreateToken(rec, r.WithContext(rctx))
		return rec
	}

	// The other workspace's own plan has no widgets, whatever the owner pays elsewhere.
	if rec := create(`{"workspaceId":"` + other + `"}`); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "upgrade_required") {
		t.Fatalf("unpaid workspace: status %d, body %s", rec.Code, rec.Body.String())
	}
	// A link of another workspace is refused.
	if rec := create(`{"workspaceId":"` + ws + `","linkId":"` + foreignLink + `"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("foreign linkId: status %d, want 404", rec.Code)
	}

	rec := create(`{"workspaceId":"` + ws + `","linkId":"` + link + `"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("create: status %d, body %s", rec.Code, rec.Body.String())
	}
	var created struct{ Token string }
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	verify := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		HandleVerifyToken(rec, httptest.NewRequest(http.MethodPost, "/api/embed-tokens/verify",
			strings.NewReader(`{"token":"`+created.Token+`"}`)))
		return rec
	}
	analytics := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/embed/analytics", nil)
		r.Header.Set("Authorization", "Bearer "+created.Token)
		rec := httptest.NewRecorder()
		HandleEmbedAnalytics(rec, r)
		return rec
	}
	widget := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		HandleEmbedWidget(rec, httptest.NewRequest(http.MethodGet, WidgetPath+"?token="+created.Token, nil))
		return rec
	}

	if rec := verify(); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "userId") {
		t.Errorf("verify: status %d, body %s (must not name the creator)", rec.Code, rec.Body.String())
	}
	if rec := analytics(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"totalClicks":7`) {
		t.Errorf("analytics: status %d, body %s", rec.Code, rec.Body.String())
	}
	if rec := widget(); rec.Code != http.StatusOK {
		t.Errorf("widget: status %d", rec.Code)
	}

	// A deleted link stops counting; a deleted workspace stops publishing.
	if _, err := pool.Exec(ctx, `UPDATE links SET deleted_at = NOW() WHERE id = $1`, link); err != nil {
		t.Fatal(err)
	}
	if rec := analytics(); !strings.Contains(rec.Body.String(), `"totalClicks":0`) {
		t.Errorf("analytics after link deletion: %s", rec.Body.String())
	}
	if _, err := pool.Exec(ctx, `UPDATE workspaces SET deleted_at = NOW() WHERE id = $1`, ws); err != nil {
		t.Fatal(err)
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{"verify": verify(), "analytics": analytics(), "widget": widget()} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s after workspace deletion: status %d, want 401", name, rec.Code)
		}
	}
}
