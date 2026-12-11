package embed

import (
	"context"
	"html/template"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
)

// WidgetPath is the public, iframe-able render route for embed tokens:
//
//	GET /api/embed/widget?token=dub_embed_…[&theme=dark]
//
// embed.js should point an <iframe src> at it. It renders server-side (no
// script), shows aggregate numbers only (never visitors' data), and is the one
// route that opts out of the app-wide frame-ancestors 'none'.
const WidgetPath = "/api/embed/widget"

type widgetCountry struct {
	Country string
	Clicks  int64
}

type widgetData struct {
	Title       string
	TotalClicks int64
	Clicks30d   int64
	TotalLinks  int64
	Countries   []widgetCountry
	Dark        bool
	Error       string
}

var widgetTmpl = template.Must(template.New("embedWidget").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title>
<style>
body{margin:0;font:14px/1.4 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;background:{{if .Dark}}#09090b{{else}}#fff{{end}};color:{{if .Dark}}#fafafa{{else}}#18181b{{end}}}
.w{padding:16px}.k{display:flex;gap:24px;flex-wrap:wrap}.n{font-size:24px;font-weight:600}.l{font-size:12px;opacity:.65}
ul{list-style:none;padding:0;margin:14px 0 0}li{display:flex;justify-content:space-between;padding:4px 0;border-top:1px solid {{if .Dark}}#27272a{{else}}#f4f4f5{{end}}}
.e{opacity:.7}
</style></head><body><div class="w">
{{if .Error}}<p class="e">{{.Error}}</p>{{else}}
<div class="k">
<div><div class="n">{{.TotalClicks}}</div><div class="l">Total clicks</div></div>
<div><div class="n">{{.Clicks30d}}</div><div class="l">Last 30 days</div></div>
<div><div class="n">{{.TotalLinks}}</div><div class="l">Links</div></div>
</div>
{{if .Countries}}<ul>{{range .Countries}}<li><span>{{.Country}}</span><span>{{.Clicks}}</span></li>{{end}}</ul>{{end}}
{{end}}
</div></body></html>`))

// HandleEmbedWidget serves WidgetPath.
func HandleEmbedWidget(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		httpjson.Error(w, "method not allowed", 405)
		return
	}
	h := w.Header()
	// This page exists to be framed on customers' sites.
	h.Del("X-Frame-Options")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors *; base-uri 'none'; form-action 'none'")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, max-age=60")
	h.Set("X-Robots-Tag", "noindex, nofollow")

	data := widgetData{Title: "Link analytics", Dark: strings.EqualFold(r.URL.Query().Get("theme"), "dark")}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if !strings.HasPrefix(token, EmbedTokenPrefix) || db.Pool == nil {
		w.WriteHeader(http.StatusUnauthorized)
		data.Error = "This widget's embed token is missing or invalid."
		_ = widgetTmpl.Execute(w, data)
		return
	}
	wsID, linkID, err := TokenInfo(token)
	if err != nil {
		w.WriteHeader(http.StatusUnauthorized)
		data.Error = "This widget's embed token is invalid or has expired."
		_ = widgetTmpl.Execute(w, data)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	since := time.Now().UTC().AddDate(0, 0, -30)
	scope := ""
	if linkID != nil && *linkID != "" {
		scope = *linkID
	}
	// Aggregates only, human clicks only, live links only.
	if err := db.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(l.click_count),0), COUNT(*)
		  FROM links l
		 WHERE l.workspace_id::text = $1 AND l.deleted_at IS NULL AND ($2 = '' OR l.id::text = $2)`,
		wsID, scope).Scan(&data.TotalClicks, &data.TotalLinks); err != nil {
		zap.L().Warn("embed widget totals", zap.Error(err))
	}
	_ = db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM analytics_events ae
		  JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id::text = $1 AND ($2 = '' OR l.id::text = $2)
		   AND ae.created_at >= $3 AND NOT COALESCE(ae.is_bot,false)`,
		wsID, scope, since).Scan(&data.Clicks30d)
	if rows, qErr := db.Pool.Query(ctx, `
		SELECT COALESCE(NULLIF(ae.country,''),'Unknown'), COUNT(*) FROM analytics_events ae
		  JOIN links l ON l.short_code = ae.short_code AND l.deleted_at IS NULL
		 WHERE l.workspace_id::text = $1 AND ($2 = '' OR l.id::text = $2)
		   AND ae.created_at >= $3 AND NOT COALESCE(ae.is_bot,false)
		 GROUP BY 1 ORDER BY 2 DESC LIMIT 5`, wsID, scope, since); qErr == nil {
		for rows.Next() {
			var c widgetCountry
			if rows.Scan(&c.Country, &c.Clicks) == nil {
				data.Countries = append(data.Countries, c)
			}
		}
		rows.Close()
	}
	if err := widgetTmpl.Execute(w, data); err != nil {
		zap.L().Warn("render embed widget", zap.Error(err))
	}
}
