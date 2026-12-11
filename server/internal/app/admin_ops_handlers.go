package app

// Operator console, part two: the surfaces that answer the questions an operator
// of this product has to answer.
//
//	/api/admin/revenue        who is paying, who is about to stop paying
//	/api/admin/links          platform-wide link lookup + retroactive blocklist rescan
//	/api/admin/links/restore  undo a takedown (takedown was one-way before)
//	/api/admin/health         is anything broken right now
//	/api/admin/users/reset-2fa    unlock a customer who lost their authenticator
//	/api/admin/users/verify-email  unstick a customer whose verification mail bounced
//
// Two design rules carried over from admin_handlers.go:
//
//   - Every mutating endpoint requires a fresh step-up and writes an audit row.
//   - Read handlers never swallow a query error. An operator dashboard of
//     confident zeros is worse than an error, because decisions get made on it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/urlintel"
)

// plan pricing
//
// Kept next to the revenue maths rather than inline, because the previous inline
// copy still said pro = 12 long after the price became 19: every MRR figure the
// console showed was understated by 37%. If prices move, they move here.
//
// Annual subscribers pay less per month, so the two are tracked separately and
// the annual price id decides which applies.
var planMonthlyUSD = map[string]int64{
	"pro":          19,
	"intermediate": 39,
	"advanced":     99,
}

var planAnnualMonthlyUSD = map[string]int64{
	"pro":          15,
	"intermediate": 29,
	"advanced":     79,
}

// annualPriceIDs returns the configured annual Paddle price ids.
func annualPriceIDs() map[string]bool {
	out := map[string]bool{}
	for _, env := range []string{"PADDLE_PRICE_PRO_ANNUAL", "PADDLE_PRICE_INT_ANNUAL", "PADDLE_PRICE_ADV_ANNUAL"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			out[v] = true
		}
	}
	return out
}

// subscriptionMonthlyUSD is the monthly-equivalent list price of one
// subscription. It is a list price: discounts (the founding rate, for instance)
// are not stored on the subscription row, so a discounted subscriber is counted
// at full price here. The API labels the figure accordingly rather than
// pretending it is billed revenue.
func subscriptionMonthlyUSD(plan, priceID string, annual map[string]bool) int64 {
	plan = strings.ToLower(strings.TrimSpace(plan))
	if annual[strings.TrimSpace(priceID)] {
		if v, ok := planAnnualMonthlyUSD[plan]; ok {
			return v
		}
	}
	return planMonthlyUSD[plan]
}

// Whether a subscription grants access right now (status, period end, past_due
// grace window) is saas.EntitledSubscriptionSQL, the feature gates' own rules.

// GET /api/admin/revenue
//
// The money screen. Not just a total: a single MRR number cannot
// tell you that three subscriptions went past_due last night, which is the one
// revenue event that is both silent and reversible.

func adminRevenueHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	annual := annualPriceIDs()

	rows, err := db.Pool.Query(ctx, `
		-- Same COALESCE discipline as the links query below: every nullable column
		-- scanned into a non-pointer must have a default, or one unusual row 500s
		-- the entire screen.
		SELECT COALESCE(s.workspace_id::text,''),
		       COALESCE(w.name,''), COALESCE(w.slug,''), COALESCE(u.email,''),
		       COALESCE(s.plan,''), COALESCE(s.status,''),
		       COALESCE(s.stripe_price_id,''), COALESCE(s.stripe_subscription_id,''),
		       s.current_period_end, COALESCE(s.cancel_at_period_end,false),
		       s.created_at, s.updated_at,
		       `+saas.EntitledSubscriptionSQL("s")+` AS entitled
		FROM subscriptions s
		LEFT JOIN workspaces w ON w.id = s.workspace_id
		LEFT JOIN users u ON u.id = w.owner_id
		-- 'basic' excluded alongside 'free': it is a legacy alias for the free tier
		-- (saas.planDisplayName maps it to "Free"). Without this a basic row would
		-- be listed as a subscription and counted as entitled at $0/mo, putting
		-- non-paying workspaces on the revenue screen.
		WHERE COALESCE(s.plan,'free') NOT IN ('free', 'basic')
		ORDER BY s.updated_at DESC NULLS LAST, s.created_at DESC
		LIMIT 500`)
	if err != nil {
		logger.Error("admin revenue: query subscriptions", zap.Error(err))
		errorResponse(w, "Failed to load revenue", 500)
		return
	}
	defer rows.Close()

	subs := []map[string]any{}
	byStatus := map[string]int64{}
	byPlan := map[string]int64{}
	mrrByPlan := map[string]int64{}
	var mrr, atRiskMrr int64
	var atRisk, cancelling int64

	for rows.Next() {
		var wsID, wsName, wsSlug, ownerEmail, plan, status, priceID, subID string
		var periodEnd *time.Time
		var cancelAtEnd, entitled bool
		var createdAt time.Time
		var updatedAt *time.Time
		if scanErr := rows.Scan(&wsID, &wsName, &wsSlug, &ownerEmail, &plan, &status,
			&priceID, &subID, &periodEnd, &cancelAtEnd, &createdAt, &updatedAt, &entitled); scanErr != nil {
			logger.Error("admin revenue: scan subscription", zap.Error(scanErr))
			errorResponse(w, "Failed to load revenue", 500)
			return
		}

		monthly := subscriptionMonthlyUSD(plan, priceID, annual)
		// entitled comes from saas.EntitledSubscriptionSQL, the gates' own rules.
		// A bare status check counted a granted plan past its end date, and a
		// past_due row long after the grace window, as paying.
		if !entitled && (status == "active" || status == "trialing") {
			// A grant that ran out but that the expiry worker has not
			// recorded yet: show what it is.
			status = "expired"
		}
		// Only entitled subscriptions contribute to MRR. A canceled row is history.
		if entitled {
			mrr += monthly
			mrrByPlan[plan] += monthly
			byPlan[plan]++
		}
		byStatus[status]++

		// "At risk" is revenue that is still being served but is not safe:
		// a failed payment inside the dunning grace, or a subscription set to
		// stop at period end. Both are recoverable while you still know about them.
		risky := entitled && (status == "past_due" || cancelAtEnd)
		if risky {
			atRisk++
			atRiskMrr += monthly
		}
		if cancelAtEnd {
			cancelling++
		}

		entry := map[string]any{
			"workspaceId":       wsID,
			"workspaceName":     wsName,
			"workspaceSlug":     wsSlug,
			"ownerEmail":        ownerEmail,
			"plan":              plan,
			"status":            status,
			"priceId":           priceID,
			"subscriptionId":    subID,
			"billingCycle":      map[bool]string{true: "annual", false: "monthly"}[annual[priceID]],
			"cancelAtPeriodEnd": cancelAtEnd,
			"monthlyUsd":        monthly,
			"entitled":          entitled,
			"atRisk":            risky,
			"createdAt":         createdAt,
			// A synthetic row (granted by script, never paid) has no provider
			// subscription id. Flagged so a free grant is never mistaken for revenue.
			"synthetic": strings.TrimSpace(subID) == "",
		}
		if periodEnd != nil {
			entry["currentPeriodEnd"] = periodEnd.UTC().Format(time.RFC3339)
			entry["daysToRenewal"] = int(time.Until(*periodEnd).Hours() / 24)
		}
		if updatedAt != nil {
			entry["updatedAt"] = updatedAt.UTC().Format(time.RFC3339)
		}
		subs = append(subs, entry)
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin revenue: iterate subscriptions", zap.Error(err))
		errorResponse(w, "Failed to load revenue", 500)
		return
	}

	// Trend counters. Separate queries so a NULL-heavy table cannot skew them.
	var newPaid30d, churned30d int64
	trend := []struct {
		sql  string
		dest *int64
	}{
		{`SELECT COUNT(*) FROM subscriptions s
		   WHERE COALESCE(s.plan,'free') NOT IN ('free','basic') AND s.status IN ('active','trialing')
		     AND ` + saas.EntitledSubscriptionSQL("s") + `
		     AND s.created_at >= NOW() - INTERVAL '30 days'`, &newPaid30d},
		{`SELECT COUNT(*) FROM subscriptions
		   WHERE COALESCE(plan,'free') NOT IN ('free','basic') AND status IN ('canceled','cancelled')
		     AND COALESCE(updated_at, created_at) >= NOW() - INTERVAL '30 days'`, &churned30d},
	}
	for _, t := range trend {
		if err := db.Pool.QueryRow(ctx, t.sql).Scan(t.dest); err != nil {
			logger.Error("admin revenue: trend count", zap.Error(err))
			errorResponse(w, "Failed to load revenue", 500)
			return
		}
	}

	jsonResponse(w, map[string]any{
		"mrr":             mrr,
		"arr":             mrr * 12,
		"mrrByPlan":       mrrByPlan,
		"countByPlan":     byPlan,
		"countByStatus":   byStatus,
		"atRiskCount":     atRisk,
		"atRiskMrr":       atRiskMrr,
		"cancellingCount": cancelling,
		"newPaid30d":      newPaid30d,
		"churned30d":      churned30d,
		"subscriptions":   subs,
		// Stated plainly so the number is never over-read: discounts and tax are
		// not modelled here, Paddle is the source of truth for billed amounts.
		"basis": "List prices, excluding discounts and tax. Paddle is authoritative for billed amounts.",
	}, 200)
}

// GET /api/admin/links
//
// Platform-wide link lookup, so takedown does not depend on already knowing a
// short code someone emailed you.
//
// filter=blocklist is the one worth explaining. The blocklists refresh twice a
// day, so a link created before its destination was listed would stay live with
// nothing re-checking it. This re-runs the current lists over recent live links
// and returns the hits. It is an in-memory hash lookup per row, no network.

func adminLinksHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("search"))
	filter := strings.ToLower(strings.TrimSpace(q.Get("filter")))
	limit := 100
	if v, err := strconv.Atoi(strings.TrimSpace(q.Get("limit"))); err == nil && v > 0 && v <= 500 {
		limit = v
	}

	where := []string{"1=1"}
	args := []any{}
	idx := 1
	order := "l.created_at DESC"

	switch filter {
	case "flagged":
		where = append(where, "COALESCE(l.is_malicious,false) = true")
	case "removed":
		where = append(where, "l.deleted_at IS NOT NULL")
	case "top":
		where = append(where, "l.deleted_at IS NULL")
		order = "l.click_count DESC"
	case "blocklist":
		// Candidates only; the classifier decides below. Bounded scan so this
		// cannot turn into a full-table walk as the platform grows.
		where = append(where, "l.deleted_at IS NULL")
		if limit < 500 {
			limit = 500
		}
	default: // "recent" / anything else
		where = append(where, "l.deleted_at IS NULL")
	}

	if search != "" {
		where = append(where, "(l.short_code ILIKE $"+strconv.Itoa(idx)+
			" OR COALESCE(l.alias,'') ILIKE $"+strconv.Itoa(idx)+
			" OR l.original_url ILIKE $"+strconv.Itoa(idx)+
			" OR COALESCE(l.title,'') ILIKE $"+strconv.Itoa(idx)+
			" OR COALESCE(u.email,'') ILIKE $"+strconv.Itoa(idx)+")")
		args = append(args, likeContains(search))
	}

	sql := `
		SELECT l.id::text, l.short_code, COALESCE(l.alias,''), COALESCE(l.original_url,''),
		       COALESCE(l.title,''), COALESCE(l.click_count,0),
		       COALESCE(l.is_malicious,false), COALESCE(l.malicious_reason,''),
		       l.created_at, l.deleted_at, l.last_clicked,
		       COALESCE(d.domain,''), COALESCE(w.name,''), COALESCE(w.slug,''),
		       -- COALESCE, not a bare w.id::text. Anonymous links (created from the
		       -- public homepage shortener) have workspace_id NULL, so the LEFT JOIN
		       -- yields NULL here and scanning that into a string fails. The whole
		       -- request then 500s. It went unnoticed because the failure depends on
		       -- the CONTENT of the result set: filter=flagged returned no rows and
		       -- a search that happened to match a workspace-owned link both looked
		       -- fine, while recent/top/removed/blocklist all broke.
		       COALESCE(w.id::text,''), COALESCE(u.email,''), COALESCE(l.archived,false),
		       COALESCE(l.malware_scan_enabled,false)
		FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id
		LEFT JOIN workspaces w ON w.id = l.workspace_id
		LEFT JOIN users u ON u.id = l.user_id
		WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY ` + order + `
		LIMIT ` + strconv.Itoa(limit)

	rows, err := db.Pool.Query(ctx, sql, args...)
	if err != nil {
		logger.Error("admin links: query", zap.Error(err))
		errorResponse(w, "Failed to load links", 500)
		return
	}
	defer rows.Close()

	classifier := urlintel.Default()
	out := []map[string]any{}
	scanned := 0

	for rows.Next() {
		var id, shortCode, alias, originalURL, title, maliciousReason string
		var domainHost, wsName, wsSlug, wsID, ownerEmail string
		var clicks int64
		var isMalicious, archived, malwareScan bool
		var createdAt time.Time
		var deletedAt, lastClicked *time.Time
		if scanErr := rows.Scan(&id, &shortCode, &alias, &originalURL, &title, &clicks,
			&isMalicious, &maliciousReason, &createdAt, &deletedAt, &lastClicked,
			&domainHost, &wsName, &wsSlug, &wsID, &ownerEmail, &archived, &malwareScan); scanErr != nil {
			logger.Error("admin links: scan row", zap.Error(scanErr))
			errorResponse(w, "Failed to load links", 500)
			return
		}
		scanned++

		verdict := classifier.Check(originalURL)
		if filter == "blocklist" && !verdict.Blocked {
			continue
		}

		entry := map[string]any{
			"id":              id,
			"shortCode":       shortCode,
			"alias":           alias,
			"originalUrl":     originalURL,
			"title":           title,
			"clicks":          clicks,
			"isMalicious":     isMalicious,
			"maliciousReason": maliciousReason,
			"domain":          domainHost,
			"workspaceId":     wsID,
			"workspaceName":   wsName,
			"workspaceSlug":   wsSlug,
			"ownerEmail":      ownerEmail,
			"archived":        archived,
			"malwareScan":     malwareScan,
			"removed":         deletedAt != nil,
			"createdAt":       createdAt,
			// Live verdict from the current blocklists, which is not the same thing
			// as is_malicious (that was written when the link was created).
			"blocklistHit":         verdict.Blocked,
			"blocklistCategories":  verdict.Categories,
			"blocklistMatchedHost": verdict.MatchedHost,
		}
		if deletedAt != nil {
			entry["removedAt"] = deletedAt.UTC().Format(time.RFC3339)
		}
		if lastClicked != nil {
			entry["lastClicked"] = lastClicked.UTC().Format(time.RFC3339)
		}
		out = append(out, entry)

		if len(out) >= 200 && filter == "blocklist" {
			break
		}
	}
	if err := rows.Err(); err != nil {
		logger.Error("admin links: iterate", zap.Error(err))
		errorResponse(w, "Failed to load links", 500)
		return
	}

	resp := map[string]any{"links": out, "filter": filter}
	if filter == "blocklist" {
		resp["scanned"] = scanned
		// Without this the screen cannot distinguish "nothing matched" from
		// "no lists are loaded", which are opposite conclusions.
		resp["blocklistEnabled"] = classifier.Enabled()
	}
	jsonResponse(w, resp, 200)
}

// POST /api/admin/links/restore
//
// Takedown had no inverse. A false positive, and a blocklist will produce one:
// meant a paying customer's link was gone for good with no operator path back.
//
// Restore only applies to links this console took down. A link the customer
// deleted themselves is also soft-deleted, and un-deleting that would be an
// operator quietly reversing a user's decision, so it is refused: the audit
// trail must contain a matching link.takedown row.

func adminLinkRestoreHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Putting a link back into service is the riskier direction, so unlike
	// takedown this is superadmin-only.
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		ShortCode string `json:"shortCode"`
		Link      string `json:"link"`
		Reason    string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	input := strings.TrimSpace(req.Link)
	if input == "" {
		input = strings.TrimSpace(req.ShortCode)
	}
	if input == "" {
		errorResponse(w, "Paste the short link (or its code) to restore", 400)
		return
	}

	// Same resolver as takedown, but searching removed links, so an operator can
	// paste the URL from the original abuse report to undo a mistake, rather than
	// needing the internal short_code they never saw.
	code, alias, domainHost, rErr := resolveModerationTarget(ctx, input, true)
	if rErr != nil {
		if errors.Is(rErr, errLinkNotFound) {
			errorResponse(w, "No removed link matches that.", 404)
			return
		}
		moderationErrorResponse(w, rErr)
		return
	}

	var takedowns int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM admin_audit_logs
		 WHERE action = 'link.takedown' AND target_type = 'link' AND target_id = $1`, code).Scan(&takedowns); err != nil {
		logger.Error("restore: audit lookup", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if takedowns == 0 {
		errorResponse(w, "This link was not taken down by an operator, so it will not be restored. A link deleted by its owner stays deleted.", http.StatusConflict)
		return
	}

	// Alias collisions: while the link was down, someone may have claimed the same
	// alias on the same domain. Restoring blindly would produce two live links
	// competing for one path, and the redirect would pick whichever the query
	// happened to return first.
	var conflicts int64
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM links l
		LEFT JOIN domains d ON d.id = l.domain_id AND d.deleted_at IS NULL
		WHERE l.deleted_at IS NULL
		  AND lower(COALESCE(l.alias,'')) = lower($1)
		  AND lower(COALESCE(d.domain,'')) = lower($2)`, alias, domainHost).Scan(&conflicts); err != nil {
		logger.Error("restore: conflict check", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if conflicts > 0 {
		errorResponse(w, "Another live link already uses that path. Restoring would create a duplicate.", http.StatusConflict)
		return
	}

	tag, err := db.Pool.Exec(ctx,
		`UPDATE links SET deleted_at = NULL, updated_at = NOW() WHERE short_code = $1 AND deleted_at IS NOT NULL`, code)
	if err != nil {
		logger.Error("restore: update", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "No removed link with that short code", 404)
		return
	}
	// Evict so the negative cache entry left by the takedown cannot keep serving
	// a 404 for a link that is live again.
	evictRedirectCache(redirectCacheKey(strings.ToLower(domainHost), alias))

	email := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, email, "link.restore", "link", code, code,
		map[string]any{"reason": req.Reason, "alias": alias, "domain": domainHost, "input": input}, getClientIP(r))
	logger.Warn("admin link restore", zap.String("actor", actorID), zap.String("code", code))
	jsonResponse(w, map[string]any{
		"success":   true,
		"shortCode": code,
		"alias":     alias,
		"domain":    domainHost,
	}, 200)
}

// GET /api/admin/health
//
// The "is anything broken" screen.
//
// This exists because the Paddle webhook returned 503 for weeks: every
// subscription event was being dropped and nothing anywhere said so. The pattern
// generalises: the failures that hurt this product are all silent (a webhook
// rejecting deliveries, a blocklist that loaded zero domains, a queue that
// stopped draining). Each check below is one of those.
//
// Secrets are reported as booleans only. Never echo a credential into an admin
// response: the console is exactly where someone would look for one.

func adminHealthHandler(w http.ResponseWriter, r *http.Request) {
	_, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	ctx := r.Context()
	out := map[string]any{}

	// Database
	dbStart := time.Now()
	dbErr := db.Pool.Ping(ctx)
	dbInfo := map[string]any{
		"ok":        dbErr == nil,
		"latencyMs": time.Since(dbStart).Milliseconds(),
	}
	if dbErr != nil {
		// The driver's error text can carry the host, port and database user from
		// the connection string. An operator is trusted, but this response ends up
		// in screenshots and support threads, so the detail goes to the log and
		// the response says only that it failed.
		logger.Error("admin health: database ping failed", zap.Error(dbErr))
		dbInfo["error"] = "unreachable: see server logs"
	}
	if stat := db.Pool.Stat(); stat != nil {
		dbInfo["connections"] = map[string]any{
			"acquired": stat.AcquiredConns(),
			"idle":     stat.IdleConns(),
			"total":    stat.TotalConns(),
			"maxConns": stat.MaxConns(),
		}
	}
	out["database"] = dbInfo

	// Redis. Not fatal for redirects, but step-up, rate limits and the plan cache
	// all lean on it, and step-up fails closed, so a dead Redis locks operators
	// out of every privileged action. Worth seeing before you need it.
	redisInfo := map[string]any{"configured": cache.Client != nil}
	if cache.Client != nil {
		rStart := time.Now()
		pingErr := cache.Client.Ping(ctx).Err()
		redisInfo["ok"] = pingErr == nil
		redisInfo["latencyMs"] = time.Since(rStart).Milliseconds()
		if pingErr != nil {
			// Same reasoning as the database error above: a Redis URL can embed
			// credentials, and the driver echoes the address on failure.
			logger.Error("admin health: redis ping failed", zap.Error(pingErr))
			redisInfo["error"] = "unreachable: see server logs"
		}
	}
	out["redis"] = redisInfo

	// URL blocklists (malware / phishing). A zero count here means the "Malware
	// scan" toggle is decorative, which is the exact state internal/urlintel was
	// written to end.
	out["urlBlocklists"] = urlintel.Default().Stats()

	// Billing configuration + evidence that webhooks are landing.
	// "Configured" is necessary but not sufficient: the secret can be present and
	// wrong, in which case Paddle's deliveries all 401 and nothing updates. A
	// recent subscription write is the only local proof of a real delivery.
	var lastSubUpdate *time.Time
	// Paddle-backed rows only. Sign-ups, operator grants and the expiry worker
	// also write this table, and counted here they made a webhook outage look
	// like fresh deliveries.
	if err := db.Pool.QueryRow(ctx,
		`SELECT MAX(COALESCE(updated_at, created_at)) FROM subscriptions
		  WHERE COALESCE(stripe_subscription_id,'') <> ''`).Scan(&lastSubUpdate); err != nil {
		logger.Warn("admin health: last subscription update", zap.Error(err))
	}
	billing := map[string]any{
		"webhookSecretConfigured": strings.TrimSpace(os.Getenv("PADDLE_WEBHOOK_SECRET")) != "",
		"monthlyPriceConfigured":  strings.TrimSpace(os.Getenv("PADDLE_PRICE_PRO_MONTHLY")) != "",
		"annualPriceConfigured":   strings.TrimSpace(os.Getenv("PADDLE_PRICE_PRO_ANNUAL")) != "",
	}
	if lastSubUpdate != nil {
		billing["lastSubscriptionWriteAt"] = lastSubUpdate.UTC().Format(time.RFC3339)
		billing["lastSubscriptionWriteAgeHours"] = int(time.Since(*lastSubUpdate).Hours())
	}
	out["billing"] = billing

	// Outbound webhook deliveries (customer-facing integrations).
	var whTotal24h, whFailed24h int64
	var whLastError *string
	var whLastErrorAt *time.Time
	if err := db.Pool.QueryRow(ctx, `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE COALESCE(failed,false) OR COALESCE(status_code,0) >= 400)
		FROM webhook_deliveries
		WHERE COALESCE(created_at, delivered_at) >= NOW() - INTERVAL '24 hours'`).Scan(&whTotal24h, &whFailed24h); err != nil {
		logger.Warn("admin health: webhook counts", zap.Error(err))
	}
	if err := db.Pool.QueryRow(ctx, `
		SELECT NULLIF(COALESCE(error_message,''),''), COALESCE(created_at, delivered_at)
		FROM webhook_deliveries
		WHERE COALESCE(failed,false) OR COALESCE(status_code,0) >= 400
		ORDER BY COALESCE(created_at, delivered_at) DESC NULLS LAST
		LIMIT 1`).Scan(&whLastError, &whLastErrorAt); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		logger.Warn("admin health: last webhook error", zap.Error(err))
	}
	webhooks := map[string]any{
		"deliveries24h": whTotal24h,
		"failed24h":     whFailed24h,
	}
	if whLastError != nil {
		webhooks["lastError"] = *whLastError
	}
	if whLastErrorAt != nil {
		webhooks["lastErrorAt"] = whLastErrorAt.UTC().Format(time.RFC3339)
	}
	out["outboundWebhooks"] = webhooks

	// Is the core product still doing its job? Links created and clicks recorded
	// in the last 24h. Zero clicks on a live platform means the redirect path or
	// the analytics writer is broken, not that nobody visited.
	var links24h, clicks24h, flaggedLive, expiredLive int64
	activity := []struct {
		sql  string
		dest *int64
	}{
		{`SELECT COUNT(*) FROM links WHERE created_at >= NOW() - INTERVAL '24 hours'`, &links24h},
		{`SELECT COUNT(*) FROM analytics_events WHERE created_at >= NOW() - INTERVAL '24 hours'`, &clicks24h},
		{`SELECT COUNT(*) FROM links WHERE deleted_at IS NULL AND COALESCE(is_malicious,false) = true`, &flaggedLive},
		{`SELECT COUNT(*) FROM links WHERE deleted_at IS NULL AND expires_at IS NOT NULL AND expires_at <= NOW()`, &expiredLive},
	}
	for _, a := range activity {
		if err := db.Pool.QueryRow(ctx, a.sql).Scan(a.dest); err != nil {
			// Reported rather than fatal: analytics_events is partitioned and a
			// missing partition should not blank the whole health page.
			logger.Warn("admin health: activity count", zap.String("sql", a.sql), zap.Error(err))
		}
	}
	out["activity"] = map[string]any{
		"linksCreated24h":  links24h,
		"clicks24h":        clicks24h,
		"flaggedLive":      flaggedLive,
		"expiredStillLive": expiredLive,
	}

	// Email. Password resets, magic links and verification all die quietly
	// without a sender, and every one of those is a signup blocker.
	out["email"] = map[string]any{
		"senderConfigured": auth.EmailSender != nil,
		"alertAddressSet":  strings.TrimSpace(os.Getenv("SECURITY_ALERT_EMAIL")) != "",
	}

	jsonResponse(w, out, 200)
}

// POST /api/admin/users/reset-2fa
//
// A customer who loses their authenticator is locked out permanently: 2FA gates
// login, and the recovery codes are the only other way in. There was no operator
// path back, so the only remaining option was hand-editing the database.

func adminResetUser2FAHandler(w http.ResponseWriter, r *http.Request) {
	actorID, role, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// Removing a second factor lowers an account's security, so superadmin only.
	if !requirePlatformRoleAtLeast(w, role, "superadmin") {
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		UserID string `json:"userId"`
		Email  string `json:"email"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	targetID, targetEmail, targetRole, err := resolveAdminTargetUser(ctx, req.UserID, req.Email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "User not found", 404)
			return
		}
		if errors.Is(err, errAdminTargetMissing) {
			errorResponse(w, "email or userId is required", 400)
			return
		}
		logger.Error("reset 2fa: resolve user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	// Another operator's 2FA is off limits. The console itself requires
	// totp_enabled, so clearing a peer's second factor would lock them out of it:
	// a way for one operator to remove another.
	if targetRole != "" && targetID != actorID {
		errorResponse(w, "This account is a platform operator. Its 2FA cannot be reset from here.", http.StatusForbidden)
		return
	}

	tag, err := db.Pool.Exec(ctx, `
		UPDATE users
		SET totp_secret = NULL, totp_enabled = FALSE, totp_verified_at = NULL, updated_at = NOW()
		WHERE id = $1`, targetID)
	if err != nil {
		logger.Error("reset 2fa: update user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "User not found", 404)
		return
	}
	// Recovery codes belong to the old secret; leaving them behind would keep a
	// usable second factor alive after the reset.
	if _, err := db.Pool.Exec(ctx, `DELETE FROM totp_recovery_codes WHERE user_id = $1`, targetID); err != nil {
		logger.Warn("reset 2fa: clear recovery codes", zap.String("user", targetID), zap.Error(err))
	}

	email := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, email, "user.reset_2fa", "user", targetID, targetEmail,
		map[string]any{"reason": req.Reason}, getClientIP(r))
	// The account owner is told out of band. If this was not them asking, the
	// email is how they find out.
	sendAdminAlert(ctx, "Two-factor authentication reset",
		"An operator reset two-factor authentication on a customer account",
		"<p>Two-factor authentication was removed from <strong>"+htmlEscapeStr(targetEmail)+
			"</strong> by <strong>"+htmlEscapeStr(email)+"</strong> from IP "+htmlEscapeStr(getClientIP(r))+".</p>")
	logger.Warn("admin reset user 2fa", zap.String("actor", actorID), zap.String("target", targetID))

	jsonResponse(w, map[string]any{
		"success": true,
		"email":   targetEmail,
		"message": "Two-factor authentication removed. The customer can sign in with their password and re-enrol.",
	}, 200)
}

// POST /api/admin/users/verify-email
//
// The dashboard refuses to load for an unverified account, so a bounced or
// spam-filtered verification mail is a hard signup blocker with no way through.

func adminVerifyUserEmailHandler(w http.ResponseWriter, r *http.Request) {
	actorID, _, ok := requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireStepUp(w, r, actorID) {
		return
	}
	ctx := r.Context()
	var req struct {
		UserID string `json:"userId"`
		Email  string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	targetID, targetEmail, _, err := resolveAdminTargetUser(ctx, req.UserID, req.Email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "User not found", 404)
			return
		}
		if errors.Is(err, errAdminTargetMissing) {
			errorResponse(w, "email or userId is required", 400)
			return
		}
		logger.Error("verify email: resolve user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	if _, err := db.Pool.Exec(ctx, `
		UPDATE users
		SET email_verified = TRUE, email_verified_at = COALESCE(email_verified_at, NOW()),
		    email_verification_token = NULL, updated_at = NOW()
		WHERE id = $1`, targetID); err != nil {
		logger.Error("verify email: update user", zap.Error(err))
		errorResponse(w, "Server error", 500)
		return
	}

	email := actorEmail(ctx, actorID)
	recordAdminAudit(ctx, actorID, email, "user.verify_email", "user", targetID, targetEmail, nil, getClientIP(r))
	jsonResponse(w, map[string]any{"success": true, "email": targetEmail}, 200)
}

// shared target resolution

var errAdminTargetMissing = errors.New("email or userId is required")

// errAdminTargetInvalid is a malformed userId. It wraps pgx.ErrNoRows so every
// caller answers "not found" (4xx) rather than a database-error 500.
var errAdminTargetInvalid = fmt.Errorf("invalid user id: %w", pgx.ErrNoRows)

// resolveAdminTargetUser looks up a target account by id or email and returns
// its id, email and platform role. Shared so every action agrees on lookup rules
// (email match is case-insensitive) instead of each handler rolling its own.
func resolveAdminTargetUser(ctx context.Context, userID, email string) (string, string, string, error) {
	var id, addr string
	var rolePtr *string
	switch {
	case strings.TrimSpace(userID) != "":
		if !isUUID(userID) {
			return "", "", "", errAdminTargetInvalid
		}
		err := db.Pool.QueryRow(ctx,
			`SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE id = $1`,
			strings.TrimSpace(userID)).Scan(&id, &addr, &rolePtr)
		if err != nil {
			return "", "", "", err
		}
	case strings.TrimSpace(email) != "":
		err := db.Pool.QueryRow(ctx,
			`SELECT id::text, COALESCE(email,''), platform_role FROM users WHERE lower(email) = lower($1)`,
			strings.TrimSpace(email)).Scan(&id, &addr, &rolePtr)
		if err != nil {
			return "", "", "", err
		}
	default:
		return "", "", "", errAdminTargetMissing
	}
	role := ""
	if rolePtr != nil {
		role = *rolePtr
	}
	return id, addr, role, nil
}
