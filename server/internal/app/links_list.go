package app

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

type listedLinkRow struct {
	m        map[string]any
	alias    string
	domainID string
}

func listLinksHandler(w http.ResponseWriter, r *http.Request) {
	// TODO(scale): replace this multi-query summary with a precomputed summary table/materialized view.
	if !requireDB(w) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" {
		workspaceID = r.URL.Query().Get("workspace_id")
	}
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", http.StatusBadRequest)
		return
	}

	// Authorize via the shared helper. The previous inline query counted
	// workspace_members rows only, so it did not recognise the workspace owner:
	// any workspace created before an `owner` member row was auto-inserted gave
	// its own owner a hard 403 on their link list. It also returned 403 rather
	// than 404, disclosing that the workspace exists.
	authorized, err := workspaceAuthorized(ctx, workspaceID, userID)
	if err != nil {
		logger.Error("list links: authorize workspace", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if !authorized {
		errorResponse(w, "Workspace not found or unauthorized", http.StatusNotFound)
		return
	}

	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	// Optional filtering / sorting / pagination. Backward compatible: when no
	// page/limit is supplied we return all rows ordered by created_at desc.
	q := r.URL.Query()
	qArgs := []any{workspaceID}
	where := "workspace_id=$1 AND deleted_at IS NULL"
	idx := 2
	if s := strings.TrimSpace(q.Get("search")); s != "" {
		where += fmt.Sprintf(" AND (short_code ILIKE $%d OR alias ILIKE $%d OR COALESCE(title,'') ILIKE $%d OR original_url ILIKE $%d)", idx, idx, idx, idx)
		qArgs = append(qArgs, "%"+s+"%")
		idx++
	}
	switch strings.ToLower(strings.TrimSpace(q.Get("status"))) {
	case "archived":
		where += " AND archived = true"
	case "active":
		where += " AND archived = false AND (expires_at IS NULL OR expires_at > NOW())"
	case "expired":
		where += " AND expires_at IS NOT NULL AND expires_at <= NOW()"
	}
	if f := strings.TrimSpace(q.Get("folder")); f != "" {
		where += fmt.Sprintf(" AND folder_id = $%d", idx)
		qArgs = append(qArgs, f)
		idx++
	}
	// Domain filter. Accepts the domain host (e.g. "ratioai.in") or its id.
	// Filtered server-side so it spans every page and agrees with the domain's
	// link_count.
	if dom := strings.TrimSpace(q.Get("domain")); dom != "" && !strings.EqualFold(dom, "trims") && !strings.EqualFold(dom, "platform") {
		where += fmt.Sprintf(` AND domain_id IN (
			SELECT id FROM domains
			WHERE workspace_id = $1 AND deleted_at IS NULL
			  AND (lower(domain) = lower($%d) OR id::text = $%d)
		)`, idx, idx)
		qArgs = append(qArgs, dom)
		idx++
	}
	// Tag filter (by name, OR semantics): server-side so it spans all pages.
	addTagFilter(q, &where, &idx, &qArgs)
	// Sidebar status facets (active / expired / password), OR among themselves.
	addStatusFilter(q, &where)
	// Created-at date range. Accepts RFC3339 or YYYY-MM-DD.
	parseFilterDate := func(v string) (time.Time, bool) {
		v = strings.TrimSpace(v)
		if v == "" {
			return time.Time{}, false
		}
		if ts, e := time.Parse(time.RFC3339, v); e == nil {
			return ts, true
		}
		if ts, e := time.Parse("2006-01-02", v); e == nil {
			return ts, true
		}
		return time.Time{}, false
	}
	if ts, ok := parseFilterDate(q.Get("from")); ok {
		where += fmt.Sprintf(" AND created_at >= $%d", idx)
		qArgs = append(qArgs, ts)
		idx++
	}
	if ts, ok := parseFilterDate(q.Get("to")); ok {
		// Inclusive end-of-day when only a date is given.
		where += fmt.Sprintf(" AND created_at < $%d", idx)
		qArgs = append(qArgs, ts.AddDate(0, 0, 1))
		idx++
	}
	sortCol := "created_at"
	switch strings.ToLower(strings.TrimSpace(q.Get("sort"))) {
	case "clicks", "click_count":
		sortCol = "click_count"
	case "updated_at":
		sortCol = "updated_at"
	case "alpha", "title":
		sortCol = "COALESCE(NULLIF(title,''), short_code)"
	}
	order := "DESC"
	if strings.EqualFold(strings.TrimSpace(q.Get("order")), "asc") {
		order = "ASC"
	}
	listQuery := fmt.Sprintf(`SELECT id,short_code,alias,original_url,title,click_count,expires_at,created_at,updated_at,password_hash,
		 description,image,video,expired_url,comments,external_id,proxy,rewrite,do_index,public_stats,track_conversion,archived,
		 utm_source,utm_medium,utm_campaign,utm_term,utm_content,leads,sales,sale_amount,
		 android_redirect,ios_redirect,macos_redirect,windows_redirect,linux_redirect,malware_scan_enabled,bot_filter_enabled,domain_id
		 FROM links WHERE %s ORDER BY %s %s`, where, sortCol, order)
	// The true total of matching rows (with all filters applied, before paging) so
	// the client can paginate correctly. qArgs here holds only the filter args.
	totalCount := 0
	if err := db.Pool.QueryRow(dbCtx, "SELECT COUNT(*) FROM links WHERE "+where, qArgs...).Scan(&totalCount); err != nil {
		logger.Warn("links count query failed", zap.Error(err))
	}

	// ?export=all streams the full filtered set as CSV (links_export.go).
	if strings.EqualFold(strings.TrimSpace(q.Get("export")), "all") {
		streamLinksCSV(w, r, where, qArgs, sortCol, order)
		return
	}

	// A default page size is applied when the caller omits ?limit=, so an
	// unpaginated request cannot return every link in the workspace with 37
	// columns each.
	limit := defaultLinksPageSize
	if l := strings.TrimSpace(q.Get("limit")); l != "" {
		if n, e := strconv.Atoi(l); e == nil && n > 0 {
			limit = n
		}
	}
	// Prefer an explicit offset (what the frontend sends); fall back to page.
	offset := 0
	if o := strings.TrimSpace(q.Get("offset")); o != "" {
		if n, e := strconv.Atoi(o); e == nil && n > 0 {
			offset = n
		}
	} else if p := strings.TrimSpace(q.Get("page")); p != "" {
		if n, e := strconv.Atoi(p); e == nil && n > 1 && limit > 0 {
			offset = (n - 1) * limit
		}
	}
	if limit > 0 {
		if limit > 500 {
			limit = 500
		}
		listQuery += fmt.Sprintf(" LIMIT $%d OFFSET $%d", idx, idx+1)
		qArgs = append(qArgs, limit, offset)
		idx += 2
	}
	rows, err := db.Pool.Query(dbCtx, listQuery, qArgs...)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	// Two-pass so the per-row domain lookup can be batched: collect rows first,
	// then resolve all referenced domains in one query.
	pending := []listedLinkRow{}
	domainIDSet := map[string]struct{}{}

	if !scanLinkRows(w, rows, domainIDSet, &pending) {
		return
	}
	if err := rows.Err(); err != nil {
		logger.Error("list links: iterate rows", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	rows.Close()

	// Resolve every referenced custom domain in one query instead of one per row.
	domainIDs := make([]string, 0, len(domainIDSet))
	for id := range domainIDSet {
		domainIDs = append(domainIDs, id)
	}
	hostByDomainID, err := verifiedDomainHosts(ctx, domainIDs)
	if err != nil {
		logger.Warn("list links: resolve domains", zap.Error(err))
		hostByDomainID = map[string]string{}
	}

	result := make([]map[string]any, 0, len(pending))
	for _, p := range pending {
		host := hostByDomainID[p.domainID]
		p.m["shortUrl"] = shortURLForHost(host, p.alias)
		// Expose the custom-domain host ("" for platform links) so the client can
		// match the domain filter / render the chip without re-parsing shortUrl.
		linkHost := stripHostPort(host)
		if linkHost == basePlatformHost {
			linkHost = ""
		}
		p.m["domain"] = linkHost
		result = append(result, p.m)
	}
	jsonResponse(w, map[string]any{"links": result, "total": totalCount}, 200)
}

// scanLinkRows turns the query rows into the response items.
func scanLinkRows(w http.ResponseWriter, rows pgx.Rows, domainIDSet map[string]struct{}, pending *[]listedLinkRow) bool {
	for rows.Next() {
		var id, sc, alias, url string
		var title, desc, img, vid, expURL, comments, extID *string
		var utmSrc, utmMed, utmCamp, utmTrm, utmCont *string
		var clicks int64
		var exp *time.Time
		var passwordHash *string
		var ca, updAt time.Time
		var proxy, rewrite, doIdx, pubStats, trackConv, archived bool
		var leads, sales int
		var saleAmount int64
		var androidRedir, iosRedir, macosRedir, windowsRedir, linuxRedir *string
		var malwareScanEnabled, botFilterEnabled bool
		var domID *string
		// A scan failure fails the request. Skipping the row would drop a link from
		// the list, and because the edit sheet round-trips this payload, the next
		// save would delete whatever was dropped.
		if err := rows.Scan(&id, &sc, &alias, &url, &title, &clicks, &exp, &ca, &updAt, &passwordHash,
			&desc, &img, &vid, &expURL, &comments, &extID, &proxy, &rewrite, &doIdx, &pubStats, &trackConv, &archived,
			&utmSrc, &utmMed, &utmCamp, &utmTrm, &utmCont, &leads, &sales, &saleAmount,
			&androidRedir, &iosRedir, &macosRedir, &windowsRedir, &linuxRedir, &malwareScanEnabled, &botFilterEnabled, &domID); err != nil {
			logger.Error("list links: scan row", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return false
		}
		domIDStr := ""
		if domID != nil {
			domIDStr = *domID
			domainIDSet[domIDStr] = struct{}{}
		}
		m := map[string]any{
			// shortCode is the internal id (used for analytics endpoints); alias
			// is the user-facing slug; shortUrl is built from the alias.
			"id": id, "shortCode": sc, "alias": alias,
			// shortUrl and domain are filled in after the batched domain lookup below.
			"originalUrl": url, "clickCount": clicks,
			"hasPassword": passwordHash != nil && *passwordHash != "",
			"createdAt":   ca.UTC().Format(time.RFC3339),
			"updatedAt":   updAt.UTC().Format(time.RFC3339),
			"proxy":       proxy, "rewrite": rewrite, "doIndex": doIdx,
			"publicStats": pubStats, "trackConversion": trackConv, "archived": archived,
			"leads": leads, "sales": sales, "saleAmount": saleAmount,
			"malwareScan": malwareScanEnabled, "botFilter": botFilterEnabled,
		}
		if androidRedir != nil {
			m["androidRedirect"] = *androidRedir
		}
		if iosRedir != nil {
			m["iosRedirect"] = *iosRedir
		}
		if macosRedir != nil {
			m["macosRedirect"] = *macosRedir
		}
		if windowsRedir != nil {
			m["windowsRedirect"] = *windowsRedir
		}
		if linuxRedir != nil {
			m["linuxRedirect"] = *linuxRedir
		}
		if title != nil {
			m["title"] = *title
		}
		if desc != nil {
			m["description"] = *desc
		}
		if img != nil {
			m["image"] = *img
		}
		if vid != nil {
			m["video"] = *vid
		}
		if expURL != nil {
			m["expiredUrl"] = *expURL
		}
		if comments != nil {
			m["comments"] = *comments
		}
		if extID != nil {
			m["externalId"] = *extID
		}
		if utmSrc != nil {
			m["utmSource"] = *utmSrc
		}
		if utmMed != nil {
			m["utmMedium"] = *utmMed
		}
		if utmCamp != nil {
			m["utmCampaign"] = *utmCamp
		}
		if utmTrm != nil {
			m["utmTerm"] = *utmTrm
		}
		if utmCont != nil {
			m["utmContent"] = *utmCont
		}
		if exp != nil {
			m["expiresAt"] = exp.UTC().Format(time.RFC3339)
		}
		(*pending) = append((*pending), listedLinkRow{m: m, alias: alias, domainID: domIDStr})
	}
	return true
}

// addTagFilter adds the ?tags= filter.
func addTagFilter(q url.Values, where *string, idx *int, qArgs *[]any) {
	if raw := strings.TrimSpace(q.Get("tags")); raw != "" {
		names := []string{}
		for _, t := range strings.Split(raw, ",") {
			if v := strings.TrimSpace(t); v != "" {
				names = append(names, v)
			}
		}
		if len(names) > 0 {
			(*where) += fmt.Sprintf(` AND id IN (
				SELECT lt.link_id FROM link_tags lt
				JOIN tags t ON t.id = lt.tag_id
				WHERE t.name = ANY($%d)
			)`, (*idx))
			(*qArgs) = append((*qArgs), names)
			(*idx)++
		}
	}
}

// addStatusFilter adds the sidebar status filters.
func addStatusFilter(q url.Values, where *string) {
	if raw := strings.TrimSpace(q.Get("statusFilters")); raw != "" {
		parts := []string{}
		for _, s := range strings.Split(raw, ",") {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "active":
				parts = append(parts, "(archived = false AND (expires_at IS NULL OR expires_at > NOW()))")
			case "expired":
				parts = append(parts, "(expires_at IS NOT NULL AND expires_at <= NOW())")
			case "password":
				parts = append(parts, "(password_hash IS NOT NULL AND password_hash <> '')")
			}
		}
		if len(parts) > 0 {
			(*where) += " AND (" + strings.Join(parts, " OR ") + ")"
		}
	}
}

// looksLikeUUID does a cheap shape check so we can return 404 for junk ids
// instead of letting Postgres reject the uuid cast with a 500.
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// defaultLinksPageSize bounds GET /api/links when the caller does not paginate.
const defaultLinksPageSize = 100
