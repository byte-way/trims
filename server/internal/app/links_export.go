package app

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// linksCSVExportCap bounds GET /api/links?export=all.
const linksCSVExportCap = 100000

// linksCSVHeader is the column contract for GET /api/links?export=all.
var linksCSVHeader = []string{"Alias", "Short URL", "Destination", "Title", "Domain", "Tags", "Folder", "Clicks", "Created At", "Expires At", "Archived", "Password"}

// csvSafeCell neutralises spreadsheet formula injection: a cell that starts
// with =, +, - or @ (optionally after leading whitespace/control characters
// that spreadsheets strip) is prefixed with a single quote so Excel/Sheets
// treat it as text. Quoting of commas/quotes/newlines is left to encoding/csv.
func csvSafeCell(s string) string {
	if s == "" {
		return s
	}
	trimmed := strings.TrimLeft(s, " \t\r\n")
	if trimmed == "" {
		return s
	}
	switch trimmed[0] {
	case '=', '+', '-', '@':
		return "'" + s
	}
	// Tab / CR at the very start are also formula vectors in some tools.
	switch s[0] {
	case '\t', '\r':
		return "'" + s
	}
	return s
}

// csvSafeRow applies csvSafeCell to every cell.
func csvSafeRow(row []string) []string {
	out := make([]string, len(row))
	for i, c := range row {
		out[i] = csvSafeCell(c)
	}
	return out
}

// workspaceDomainHosts resolves every verified custom domain of a workspace
// (id -> host, with port stripped and the platform host mapped to "").
func workspaceDomainHosts(r *http.Request, workspaceID string) map[string]string {
	out := map[string]string{}
	if db.Pool == nil {
		return out
	}
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	rows, err := db.Pool.Query(ctx, `SELECT id::text FROM domains WHERE workspace_id = $1 AND deleted_at IS NULL`, workspaceID)
	if err != nil {
		return out
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	hosts, err := verifiedDomainHosts(r.Context(), ids)
	if err != nil {
		return out
	}
	return hosts
}

// streamLinksCSV writes the full filtered link set for listLinksHandler's
// ?export=all mode. where/args are the list handler's already-built filter
// (args[0] is the workspace id) so the export matches the list exactly.
func streamLinksCSV(w http.ResponseWriter, r *http.Request, where string, args []any, sortCol, order string) {
	workspaceID, _ := args[0].(string)
	hosts := workspaceDomainHosts(r, workspaceID)

	query := fmt.Sprintf(`SELECT COALESCE(alias, short_code), COALESCE(original_url, ''), COALESCE(title, ''),
		COALESCE(domain_id::text, ''),
		COALESCE((SELECT string_agg(t.name, ', ' ORDER BY t.name) FROM link_tags lt JOIN tags t ON t.id = lt.tag_id WHERE lt.link_id = links.id), ''),
		COALESCE((SELECT f.name FROM folders f WHERE f.id = links.folder_id), ''),
		click_count, created_at, expires_at, archived,
		(password_hash IS NOT NULL AND password_hash <> '')
		FROM links WHERE %s ORDER BY %s %s LIMIT %d`, where, sortCol, order, linksCSVExportCap)

	// Exports can be large; give the query more than the default request timeout.
	ctx := r.Context()
	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		logger.Error("links export: query", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="links-%s.csv"`, time.Now().UTC().Format("2006-01-02")))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.Write(linksCSVHeader)
	n := 0
	for rows.Next() {
		var alias, dest, title, domID, tags, folder string
		var clicks int64
		var created time.Time
		var expires *time.Time
		var archived, hasPw bool
		if err := rows.Scan(&alias, &dest, &title, &domID, &tags, &folder, &clicks, &created, &expires, &archived, &hasPw); err != nil {
			logger.Warn("links export: scan", zap.Error(err))
			break
		}
		host := hosts[domID]
		domain := stripHostPort(host)
		if domain == basePlatformHost {
			domain = ""
		}
		exp := ""
		if expires != nil {
			exp = expires.UTC().Format(time.RFC3339)
		}
		_ = cw.Write(csvSafeRow([]string{
			alias, shortURLForHost(host, alias), dest, title, domain, tags, folder,
			strconv.FormatInt(clicks, 10), created.UTC().Format(time.RFC3339), exp,
			strconv.FormatBool(archived), yesNo(hasPw),
		}))
		n++
		if n%1000 == 0 {
			cw.Flush()
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
	}
	cw.Flush()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
