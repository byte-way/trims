package auditlog

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

type Entry struct {
	ID           string          `json:"id"`
	WorkspaceID  string          `json:"workspaceId"`
	UserID       *string         `json:"userId,omitempty"`
	Action       string          `json:"action"`
	ResourceType string          `json:"resourceType"`
	ResourceID   *string         `json:"resourceId,omitempty"`
	Description  *string         `json:"description,omitempty"`
	IPAddress    *string         `json:"ipAddress,omitempty"`
	UserAgent    *string         `json:"userAgent,omitempty"`
	ChangeSet    json.RawMessage `json:"changeSet,omitempty"`
	CreatedAt    time.Time       `json:"createdAt"`
	// Joined fields
	UserName  *string `json:"userName,omitempty"`
	UserEmail *string `json:"userEmail,omitempty"`
}

// Record an audit log entry (fire-and-forget safe)

type RecordParams struct {
	WorkspaceID  string
	UserID       string
	Action       string // e.g. "link.created", "domain.deleted", "member.role_changed"
	ResourceType string // e.g. "link", "domain", "member"
	ResourceID   string
	Description  string
	IPAddress    string
	UserAgent    string
	ChangeSet    json.RawMessage // optional JSON diff
}

func Record(ctx context.Context, p RecordParams) {
	if p.WorkspaceID == "" || p.Action == "" {
		return
	}
	go func() {
		bgCtx, cancel := db.WithTimeout(context.Background())
		defer cancel()

		_, err := db.Pool.Exec(bgCtx, `
			INSERT INTO audit_logs (workspace_id, user_id, action, resource_type, resource_id, description, ip_address, user_agent, change_set)
			VALUES ($1, NULLIF($2,'')::uuid, $3, $4, NULLIF($5,''), NULLIF($6,''), NULLIF($7,''), NULLIF($8,''), $9)
		`, p.WorkspaceID, p.UserID, p.Action, p.ResourceType, p.ResourceID, p.Description,
			p.IPAddress, p.UserAgent, nullableJSON(p.ChangeSet))
		if err != nil {
			zap.L().Warn("audit log write failed", zap.Error(err))
		}
	}()
}

// HTTP Handler: List audit logs

func HandleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	wsID := extractWorkspaceID(r)
	// The log holds member emails, IPs and user agents: admins only, checked
	// against ?workspaceId rather than trusting it.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	q := r.URL.Query()
	lq, perr := parseListQuery(q)
	if perr != nil {
		httpjson.Error(w, perr.Error(), 400)
		return
	}
	csvOut := strings.EqualFold(q.Get("format"), "csv")

	where := ` WHERE al.workspace_id = $1`
	args := []any{wsID}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	if v := q.Get("resourceType"); v != "" {
		add("al.resource_type = ?", v)
	}
	if v := q.Get("action"); v != "" {
		add("al.action = ?", v)
	}
	if lq.From != nil {
		add("al.created_at >= ?", *lq.From)
	}
	if lq.To != nil {
		add("al.created_at < ?", *lq.To)
	}

	var total int
	if err := db.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs al`+where, args...).Scan(&total); err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}

	limit, offset := lq.Limit, lq.Offset
	if csvOut {
		// CSV exports the whole filtered range, bounded.
		limit, offset = maxCSVRows, 0
	}
	listArgs := append(append([]any{}, args...), limit, offset)
	rows, err := db.Pool.Query(ctx, `
		SELECT al.id, al.workspace_id, al.user_id, al.action, al.resource_type, al.resource_id,
		       al.description, al.ip_address, al.user_agent, al.change_set, al.created_at,
		       u.name, u.email
		FROM audit_logs al
		LEFT JOIN users u ON u.id = al.user_id`+where+`
		ORDER BY al.created_at DESC, al.id DESC
		LIMIT $`+strconv.Itoa(len(listArgs)-1)+` OFFSET $`+strconv.Itoa(len(listArgs)), listArgs...)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	entries := []Entry{}
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.ID, &e.WorkspaceID, &e.UserID, &e.Action, &e.ResourceType,
			&e.ResourceID, &e.Description, &e.IPAddress, &e.UserAgent, &e.ChangeSet,
			&e.CreatedAt, &e.UserName, &e.UserEmail); err == nil {
			entries = append(entries, e)
		}
	}

	if csvOut {
		writeCSV(w, entries, total > len(entries))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"logs":     entries,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"has_more": offset+len(entries) < total,
	})
}

const (
	defaultPageSize = 50
	maxPageSize     = 200
	maxCSVRows      = 50000
)

type listQuery struct {
	Limit, Offset int
	From, To      *time.Time
}

// parseListQuery reads limit (1..200, default 50), offset (>=0) and the
// from/to date range. from/to accept RFC3339 or YYYY-MM-DD; a bare "to" date
// is inclusive (the whole day).
func parseListQuery(q url.Values) (listQuery, error) {
	lq := listQuery{Limit: defaultPageSize}
	if s := strings.TrimSpace(q.Get("limit")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return lq, errors.New("limit must be a positive integer")
		}
		if n > maxPageSize {
			n = maxPageSize
		}
		lq.Limit = n
	}
	if s := strings.TrimSpace(q.Get("offset")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			return lq, errors.New("offset must be a non-negative integer")
		}
		lq.Offset = n
	}
	parse := func(s string, endOfDay bool) (*time.Time, error) {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, nil
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			t = t.UTC()
			return &t, nil
		}
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return nil, errors.New("dates must be YYYY-MM-DD or RFC3339")
		}
		if endOfDay {
			t = t.AddDate(0, 0, 1)
		}
		return &t, nil
	}
	var err error
	if lq.From, err = parse(q.Get("from"), false); err != nil {
		return lq, err
	}
	if lq.To, err = parse(q.Get("to"), true); err != nil {
		return lq, err
	}
	if lq.From != nil && lq.To != nil && lq.To.Before(*lq.From) {
		return lq, errors.New("to must be after from")
	}
	return lq, nil
}

// sanitizeCSVCell neutralises spreadsheet formula injection: a cell starting
// with = + - @ (or tab / CR) is prefixed with a single quote. It also looks past
// leading whitespace, which a spreadsheet may strip on import before reading the
// formula after it (user agents and descriptions here are user-controlled).
func sanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	if t := strings.TrimLeft(s, " \t\r\n"); t != "" {
		switch t[0] {
		case '=', '+', '-', '@':
			return "'" + s
		}
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func strOr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func writeCSV(w http.ResponseWriter, entries []Entry, truncated bool) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-log.csv"`)
	w.Header().Set("Cache-Control", "private, no-store")
	if truncated {
		w.Header().Set("X-Trims-Truncated", "1")
	}
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Time", "User", "Email", "Action", "Resource type", "Resource ID", "Description", "IP address", "User agent"})
	for _, e := range entries {
		_ = cw.Write([]string{
			e.CreatedAt.UTC().Format(time.RFC3339),
			sanitizeCSVCell(strOr(e.UserName)), sanitizeCSVCell(strOr(e.UserEmail)),
			sanitizeCSVCell(e.Action), sanitizeCSVCell(e.ResourceType),
			sanitizeCSVCell(strOr(e.ResourceID)), sanitizeCSVCell(strOr(e.Description)),
			sanitizeCSVCell(strOr(e.IPAddress)), sanitizeCSVCell(strOr(e.UserAgent)),
		})
	}
	if truncated {
		_ = cw.Write([]string{"# Truncated: narrow the date range to export older entries."})
	}
	cw.Flush()
}

// extractWorkspaceID: an API key's own workspace wins, else the query string.
// HandleList checks the caller's role before reading anything.
func extractWorkspaceID(r *http.Request) string {
	if m, _ := r.Context().Value(auth.AuthMethodKey).(string); m == auth.AuthMethodAPIKey {
		if v, ok := r.Context().Value(auth.WorkspaceIDKey).(string); ok && v != "" {
			return v
		}
	}
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		return v
	}
	return r.URL.Query().Get("workspace")
}

func nullableJSON(data json.RawMessage) any {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	return data
}
