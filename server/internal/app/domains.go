package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/usage"
	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"
)

// workspaceForDomainAccessibleToUser returns the workspace owning domainID if
// the caller belongs to it, else "".
func workspaceForDomainAccessibleToUser(ctx context.Context, domainID, userID string) (string, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var wsID string
	err := db.Pool.QueryRow(dbCtx,
		`SELECT d.workspace_id::text FROM domains d
		 WHERE d.id::text = $1 AND d.deleted_at IS NULL
		   AND d.workspace_id IN (
		     SELECT w.id FROM workspaces w
		     LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $2
		     WHERE w.deleted_at IS NULL AND (w.owner_id::text = $2 OR wm.user_id IS NOT NULL)
		   )
		   AND ($3 = '' OR d.workspace_id::text = $3)`, domainID, userID, boundWorkspace(ctx)).Scan(&wsID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return wsID, nil
}

func domainsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	workspaceID := r.URL.Query().Get("workspace")
	// For POST (create), the dashboard sends the workspace in the body
	// ({domain, workspace_id}) rather than the query string, so defer the
	// workspace requirement + access check to the POST branch in that case.
	if r.Method != http.MethodPost {
		if workspaceID == "" {
			errorResponse(w, "workspace parameter required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, workspaceID, userID) {
			return
		}
	}

	verified := r.URL.Query().Get("verified")

	switch r.Method {
	case http.MethodGet:
		listDomains(w, ctx, workspaceID, verified)

	case http.MethodPatch:
		// PATCH /api/domains?workspace=<id>  body: {id, expiredUrl, notFoundUrl, placeholder, archived}
		patchDomains(w, r, ctx, workspaceID)

	case http.MethodPost:
		createDomain(w, r, ctx, workspaceID, userID)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// listDomains answers GET /api/domains.
func listDomains(w http.ResponseWriter, ctx context.Context, workspaceID string, verified string) {
	query := `SELECT id::text, domain, verified, ssl_status, is_default,
				COALESCE(expired_url,''), COALESCE(not_found_url,''),
				COALESCE(placeholder,false), COALESCE(archived,false), created_at,
				(SELECT COUNT(*) FROM links l WHERE l.domain_id = domains.id AND l.deleted_at IS NULL) AS link_count
			FROM domains WHERE workspace_id = $1 AND deleted_at IS NULL`
	args := []any{workspaceID}
	argIdx := 2

	if verified != "" {
		query += fmt.Sprintf(` AND verified = $%d`, argIdx)
		args = append(args, verified == "true")
	}

	query += " ORDER BY is_default DESC, created_at ASC"

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()

	domains := []map[string]any{}
	for rows.Next() {
		var id, domain, sslStatus, expiredURL, notFoundURL string
		var domVerified, isDefault, placeholder, archived bool
		var createdAt time.Time
		var linkCount int64
		if err := rows.Scan(&id, &domain, &domVerified, &sslStatus, &isDefault,
			&expiredURL, &notFoundURL, &placeholder, &archived, &createdAt, &linkCount); err == nil {
			domains = append(domains, map[string]any{
				"id":            id,
				"domain":        domain,
				"verified":      domVerified,
				"ssl_status":    sslStatus,
				"is_default":    isDefault,
				"expired_url":   expiredURL,
				"not_found_url": notFoundURL,
				"placeholder":   placeholder,
				"archived":      archived,
				"created_at":    createdAt,
				"link_count":    linkCount,
			})
		}
	}
	jsonResponse(w, map[string]any{"domains": domains}, 200)
}

// patchDomains answers PATCH /api/domains.
func patchDomains(w http.ResponseWriter, r *http.Request, ctx context.Context, workspaceID string) {
	var req struct {
		ID          string  `json:"id"`
		ExpiredURL  *string `json:"expiredUrl"`
		NotFoundURL *string `json:"notFoundUrl"`
		Placeholder *bool   `json:"placeholder"`
		Archived    *bool   `json:"archived"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ID == "" {
		errorResponse(w, "id required", 400)
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	// One statement, its error checked, and a row that changed. A domain
	// id belonging to another workspace matches zero rows and must not report
	// success.
	domainUpdates := []string{}
	domainArgs := []any{}
	dIdx := 1
	addDomainUpdate := func(col string, val any) {
		domainUpdates = append(domainUpdates, fmt.Sprintf("%s = $%d", col, dIdx))
		domainArgs = append(domainArgs, val)
		dIdx++
	}
	if req.ExpiredURL != nil {
		addDomainUpdate("expired_url", *req.ExpiredURL)
	}
	if req.NotFoundURL != nil {
		addDomainUpdate("not_found_url", *req.NotFoundURL)
	}
	if req.Placeholder != nil {
		addDomainUpdate("placeholder", *req.Placeholder)
	}
	if req.Archived != nil {
		addDomainUpdate("archived", *req.Archived)
	}
	if len(domainUpdates) == 0 {
		errorResponse(w, "No fields to update", 400)
		return
	}
	domainUpdates = append(domainUpdates, "updated_at = NOW()")
	domainArgs = append(domainArgs, req.ID, workspaceID)
	// Column names come from the closed set above, never from request data.
	domainQuery := fmt.Sprintf(
		`UPDATE domains SET %s WHERE id::text = $%d AND workspace_id::text = $%d AND deleted_at IS NULL`,
		strings.Join(domainUpdates, ", "), dIdx, dIdx+1)
	tag, err := db.Pool.Exec(dbCtx, domainQuery, domainArgs...)
	if err != nil {
		logger.Error("domain settings update", zap.String("domain_id", req.ID), zap.Error(err))
		errorResponse(w, "Failed to update domain", 500)
		return
	}
	if tag.RowsAffected() == 0 {
		errorResponse(w, "Domain not found", 404)
		return
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// createDomain answers POST /api/domains.
func createDomain(w http.ResponseWriter, r *http.Request, ctx context.Context, workspaceID string, userID string) {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Domain      string `json:"domain"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Host names are case-insensitive, and every lookup that serves traffic
	// (resolveRedirectDomain, autocert, tls-check) compares lower(domain). The
	// domain is stored lowercased and the claim checks below compare lowercased
	// values; otherwise "Victim.com" would pass "already verified on another
	// account" for a verified victim.com and could then be verified by the
	// victim's own CNAME.
	req.Domain = strings.ToLower(strings.TrimSpace(req.Domain))
	if req.Domain == "" {
		errorResponse(w, "domain is required", 400)
		return
	}
	if req.WorkspaceID == "" {
		req.WorkspaceID = workspaceID
	}
	if req.WorkspaceID == "" {
		errorResponse(w, "workspace is required", 400)
		return
	}
	if workspaceID != "" && req.WorkspaceID != workspaceID {
		errorResponse(w, "workspace mismatch", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, req.WorkspaceID, userID) {
		return
	}

	// Per-plan custom-domain cap. The feature itself is enabled on every
	// plan (free gets 1), but the count is an upgrade lever: free=1, Pro=5,
	// Business=25, Premium=unlimited (MaxDomains 0).
	//
	// Counted via internal/usage, which is also what the dashboard's usage card
	// reads, so the card and this check always agree on what counts. The cap is
	// this workspace's plan, not the caller's best plan anywhere: a member of
	// someone else's paid workspace does not get its cap in their own free one.
	if plan, planErr := saas.GetWorkspacePlan(ctx, req.WorkspaceID); planErr == nil && plan.MaxDomains > 0 {
		domainCount, cntErr := usage.Domains(ctx, req.WorkspaceID)
		if cntErr != nil {
			// Fail open on a counting error rather than blocking a legitimate
			// add, but do not do it.
			logger.Warn("domain limit check failed, allowing",
				zap.String("workspace_id", req.WorkspaceID), zap.Error(cntErr))
		}
		if cntErr == nil && domainCount >= plan.MaxDomains {
			saas.WriteUpgradeRequired(w, saas.FeatureCustomDomain,
				fmt.Sprintf("You've reached your plan's limit of %d custom domain(s). Upgrade to add more.", plan.MaxDomains))
			return
		}
	}

	// Validate domain format (basic RFC 1035 check)
	domainRegex := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,61}[a-zA-Z0-9]?(\.[a-zA-Z0-9][a-zA-Z0-9-]{0,61}[a-zA-Z0-9]?)+$`)
	if !domainRegex.MatchString(req.Domain) {
		errorResponse(w, "Invalid domain format", 400)
		return
	}
	// The platform's own hosts often resolve to our origin, so verification by
	// "points to us" would pass for anyone.
	if isPlatformDomain(req.Domain) {
		errorResponse(w, "This domain belongs to the platform and can't be added.", 400)
		return
	}

	// Verify-to-claim: a domain is only globally reserved once it has been
	// VERIFIED (DNS ownership proven) by some workspace. An unverified
	// registration elsewhere must not block the real owner from adding and
	// verifying it here. Also block re-adding it to this workspace.
	var verifiedElsewhere, alreadyHere int
	if err := db.Pool.QueryRow(ctx,
		`SELECT
			   COUNT(*) FILTER (WHERE verified = true AND workspace_id <> $2),
			   COUNT(*) FILTER (WHERE workspace_id = $2)
			 FROM domains WHERE lower(domain) = $1 AND deleted_at IS NULL`,
		req.Domain, req.WorkspaceID).Scan(&verifiedElsewhere, &alreadyHere); err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	if verifiedElsewhere > 0 {
		errorResponse(w, "This domain is already verified on another account.", 409)
		return
	}
	if alreadyHere > 0 {
		errorResponse(w, "You've already added this domain.", 409)
		return
	}

	// Generate verification token
	token, err := randomOpaqueToken(16)
	if err != nil {
		errorResponse(w, "Server error", 500)
		return
	}

	// `domain` carries a global unique index, and deletes are soft (the row
	// lingers with deleted_at set). A plain INSERT of a previously-removed domain
	// would therefore hit a unique violation. ON CONFLICT takes the existing row
	// over (reassigning it to this workspace, fresh + unverified) when it is
	// either:
	//
	//   - soft-deleted, or
	//   - still unverified in another workspace with no live links on it. An
	//     unverified add proves nothing, so it must not block the real owner,
	//     or anyone could park a brand's domain unverified and the
	//     brand would get "already in use".
	//
	// Either way, if the row last belonged to a different workspace it is
	// flagged ownership_txt_required: the domain probably still points at us,
	// so only the TXT token can show who controls it now (see the verify
	// handler). Otherwise DO UPDATE's WHERE matches nothing, RETURNING is
	// empty, and we surface a clean 409 instead of a 500.
	//
	// The unique index on `domain` is case-sensitive, so an older row for the
	// same host in different letter case (stored before domains were
	// lowercased) is not the conflict target. If such a row ever belonged to
	// another workspace, require the TXT token here too.
	var domainID string
	err = db.Pool.QueryRow(ctx,
		`INSERT INTO domains (workspace_id, domain, verified, ssl_status, verification_token, ownership_txt_required, created_at, updated_at)
			 VALUES ($1, $2, false, 'pending', $3,
			         EXISTS (SELECT 1 FROM domains o
			                  WHERE lower(o.domain) = $2 AND o.domain <> $2
			                    AND o.workspace_id IS DISTINCT FROM $1::uuid),
			         NOW(), NOW())
			 ON CONFLICT (domain) DO UPDATE
			   SET workspace_id           = EXCLUDED.workspace_id,
			       verified               = false,
			       ssl_status             = 'pending',
			       verification_token     = EXCLUDED.verification_token,
			       is_default             = false,
			       archived               = false,
			       deleted_at             = NULL,
			       ownership_txt_required = domains.workspace_id IS DISTINCT FROM EXCLUDED.workspace_id
			                                OR EXCLUDED.ownership_txt_required,
			       updated_at             = NOW()
			   -- Also take over an UNVERIFIED row of a different workspace with no
			   -- live links: an unverified add proves nothing, so it must not block
			   -- the real owner. ownership_txt_required then makes the taker prove it.
			   WHERE domains.deleted_at IS NOT NULL
			      OR (domains.verified = false
			          AND domains.workspace_id IS DISTINCT FROM EXCLUDED.workspace_id
			          AND NOT EXISTS (SELECT 1 FROM links l
			                           WHERE l.domain_id = domains.id AND l.deleted_at IS NULL))
			 RETURNING id::text`,
		req.WorkspaceID, req.Domain, token).Scan(&domainID)
	if errors.Is(err, pgx.ErrNoRows) {
		// The conflicting row is active, so the revive above matched nothing.
		// "Already in use" on its own is the least helpful thing we can say
		// here, because the commonest cause is the caller holding the domain in
		// another of their own workspaces, which they cannot see from this
		// screen. Name it when they have access; stay vague when they do not, so
		// this does not become a way to enumerate other tenants' domains.
		errorResponse(w, domainInUseMessage(ctx, req.Domain, userID), 409)
		return
	}
	if err != nil {
		logger.Error("create domain failed", zap.String("domain", req.Domain), zap.Error(err))
		errorResponse(w, "Failed to create domain", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"domain": map[string]any{
			"id":                 domainID,
			"domain":             req.Domain,
			"verified":           false,
			"ssl_status":         "pending",
			"verification_token": token,
			// The same target domainPointsToUs checks. This was a hard-coded
			// "links.trims.io", which no domain could ever verify against.
			"cname_target": strings.TrimSuffix(strings.TrimSpace(getEnv("CUSTOM_DOMAIN_CNAME_TARGET", "cname.trims.app")), "."),
			"txt_record":   req.Domain,
			"txt_value":    "trims-verify=" + token,
		},
	}, 201)
}

func domainPathParts(path string) (string, string) {
	rel := strings.Trim(strings.TrimPrefix(path, "/api/domains/"), "/")
	parts := strings.Split(rel, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return "", ""
	}
	action := ""
	if len(parts) > 1 {
		action = strings.TrimSpace(parts[1])
	}
	return strings.TrimSpace(parts[0]), action
}

// tlsCheckHandler answers Caddy's on-demand-TLS "ask" request. Caddy calls
// GET /internal/tls-check?domain=<sni> before obtaining a certificate; we
// return 200 only when the host is a verified custom domain (or a platform
// host), so the edge never requests a cert for an arbitrary/spoofed SNI.
func tlsCheckHandler(w http.ResponseWriter, r *http.Request) {
	host := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain")))
	if host == "" {
		host = stripHostPort(r.URL.Query().Get("host"))
	}
	if host == "" {
		http.Error(w, "missing domain", http.StatusBadRequest)
		return
	}
	// Always allow the platform's own hosts (base + frontend + www variants).
	if _, ok := autocertBaseHosts()[host]; ok {
		w.WriteHeader(http.StatusOK)
		return
	}
	if db.Pool == nil {
		http.Error(w, "db unavailable", http.StatusServiceUnavailable)
		return
	}
	var n int
	dbCtx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	if err := db.Pool.QueryRow(dbCtx,
		`SELECT COUNT(*) FROM domains WHERE lower(domain) = $1 AND verified = true AND deleted_at IS NULL`,
		host).Scan(&n); err != nil || n == 0 {
		http.Error(w, "domain not allowed", http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// domainPointsToUs reports whether `domain` currently routes to this platform,
// either via a CNAME to our custom-domain target (cname.trims.app) or an A
// record to our origin IP. This lets a customer verify with a single routing
// record (no separate TXT), since pointing DNS at us both routes traffic and
// proves they control the domain's DNS.
func domainPointsToUs(ctx context.Context, domain string) bool {
	domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if domain == "" {
		return false
	}
	target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(getEnv("CUSTOM_DOMAIN_CNAME_TARGET", "cname.trims.app")), "."))
	originIP := strings.TrimSpace(getEnv("CUSTOM_DOMAIN_IP", "35.154.241.169"))

	if cname, err := verifyTXTResolver.LookupCNAME(ctx, domain); err == nil {
		c := strings.ToLower(strings.TrimSuffix(cname, "."))
		if target != "" && (c == target || strings.HasSuffix(c, "."+target)) {
			return true
		}
	}
	if addrs, err := verifyTXTResolver.LookupHost(ctx, domain); err == nil {
		for _, a := range addrs {
			if a == originIP {
				return true
			}
		}
	}
	return false
}

// verifyTXTResolver resolves TXT records via public DNS resolvers (Cloudflare,
// then Google) instead of the host's system resolver. The local resolver can
// cache negative answers for a freshly-created record, which would make domain
// verification fail even after the user correctly adds the TXT record.
var verifyTXTResolver = &net.Resolver{
	PreferGo: true,
	Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 3 * time.Second}
		var lastErr error
		for _, srv := range []string{"1.1.1.1:53", "8.8.8.8:53"} {
			if c, err := d.DialContext(ctx, network, srv); err == nil {
				return c, nil
			} else {
				lastErr = err
			}
		}
		return nil, lastErr
	},
}

func domainVerifyHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	domainID, _ := domainPathParts(r.URL.Path)
	if domainID == "" {
		errorResponse(w, "Not found", 404)
		return
	}

	var domain, workspaceID, verificationToken string
	var verified, txtRequired bool
	err := db.Pool.QueryRow(ctx,
		`SELECT domain, workspace_id::text, verification_token, verified, ownership_txt_required
		 FROM domains WHERE id = $1 AND deleted_at IS NULL`,
		domainID).Scan(&domain, &workspaceID, &verificationToken, &verified, &txtRequired)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Domain not found", 404)
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	if verified {
		jsonResponse(w, map[string]any{"verified": true, "ssl_status": "active"}, 200)
		return
	}
	// Rows added before the create handler refused platform hosts.
	if isPlatformDomain(domain) {
		errorResponse(w, "This domain belongs to the platform and can't be verified.", 400)
		return
	}

	// Query public resolvers directly (see verifyTXTResolver) rather than the
	// host's system resolver, which on this box serves stale negative caches for
	// freshly-added records: the #1 cause of "I added the record but it won't
	// verify". We still fold in the local resolver's answers as a fallback.
	lookupCtx, cancelLookup := context.WithTimeout(ctx, 5*time.Second)
	defer cancelLookup()
	// Primary check: the domain points at us (CNAME -> our target, or an
	// A record -> our origin IP). That both routes traffic and proves DNS
	// control, so a single CNAME/A record is all a customer needs: no separate
	// TXT step. TXT is still accepted as a fallback (e.g. domains proxied through
	// the customer's own Cloudflare, which resolve to Cloudflare IPs, not us).
	//
	// A domain another workspace held before (ownership_txt_required) must use
	// TXT. Removed domains usually keep pointing here, so "points to us" proved
	// nothing about who controls them now, and anyone could claim one and serve
	// their own links on a brand's old domain.
	pointsToUs := domainPointsToUs(lookupCtx, domain)
	verifiedOK := pointsToUs && !txtRequired
	if !verifiedOK {
		records := []string{}
		for _, name := range []string{domain, "_trims-verify." + domain} {
			if txt, err := verifyTXTResolver.LookupTXT(lookupCtx, name); err == nil {
				records = append(records, txt...)
			}
			if txt, err := net.LookupTXT(name); err == nil {
				records = append(records, txt...)
			}
		}
		expected := "trims-verify=" + verificationToken
		for _, record := range records {
			trimmed := strings.TrimSpace(record)
			if trimmed == verificationToken || trimmed == expected {
				verifiedOK = true
				break
			}
		}
	}

	if verifiedOK {
		// Race guard: don't allow a second workspace to verify a domain that another
		// workspace has already claimed (verified). A DB error fails closed, because
		// treating it as "not claimed" would let two workspaces verify the same
		// domain. lower() on both sides, so a letter-case variant of a verified
		// domain cannot verify as a second row for the same host.
		var claimedElsewhere int
		if cErr := db.Pool.QueryRow(ctx,
			`SELECT COUNT(*) FROM domains WHERE lower(domain) = lower($1) AND verified = true AND deleted_at IS NULL AND id <> $2`,
			domain, domainID).Scan(&claimedElsewhere); cErr != nil {
			logger.Error("domain verify: claim check failed", zap.String("domain", domain), zap.Error(cErr))
			errorResponse(w, "Could not verify domain right now", 500)
			return
		}
		if claimedElsewhere > 0 {
			errorResponse(w, "This domain is already verified on another account.", 409)
			return
		}
		// A failed UPDATE must fail the request. Answering {"verified": true} anyway
		// would leave a domain the UI shows as verified but whose links never
		// resolve.
		if _, err = db.Pool.Exec(ctx,
			`UPDATE domains SET verified = true, ssl_status = 'active', updated_at = NOW() WHERE id = $1`,
			domainID); err != nil {
			logger.Error("domain verify: persist failed", zap.String("domain", domain), zap.Error(err))
			errorResponse(w, "Domain check passed but could not be saved. Please retry.", 500)
			return
		}
		// Drop any cached (negative) resolution so the domain redirects immediately.
		invalidateDomainCache(domain)
		jsonResponse(w, map[string]any{"verified": true, "ssl_status": "active"}, 200)
		return
	}

	// txt_required tells the UI to ask for the TXT record rather than repeat the
	// CNAME advice, which this domain has already satisfied.
	jsonResponse(w, map[string]any{
		"verified": false, "ssl_status": "pending",
		"txt_required": txtRequired, "points_to_us": pointsToUs,
	}, 200)
}

func domainPatchHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	domainID, action := domainPathParts(r.URL.Path)
	if domainID == "" || action == "" {
		errorResponse(w, "Not found", 404)
		return
	}
	var workspaceID string
	if err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text FROM domains WHERE id = $1 AND deleted_at IS NULL`, domainID).Scan(&workspaceID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Domain not found", 404)
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	if action != "default" {
		errorResponse(w, "Not found", 404)
		return
	}

	var req struct {
		IsDefault *bool `json:"is_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	if req.IsDefault != nil && *req.IsDefault {
		// Get workspace_id for this domain
		var workspaceID string
		err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text FROM domains WHERE id = $1`, domainID).Scan(&workspaceID)
		if err != nil {
			errorResponse(w, "Domain not found", 404)
			return
		}

		// Set is_default=false on all other domains in same workspace
		_, err = db.Pool.Exec(ctx,
			`UPDATE domains SET is_default = false, updated_at = NOW() WHERE workspace_id = $1 AND id != $2`,
			workspaceID, domainID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}

		// Set is_default=true on this domain
		_, err = db.Pool.Exec(ctx,
			`UPDATE domains SET is_default = true, updated_at = NOW() WHERE id = $1`,
			domainID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
	}

	jsonResponse(w, map[string]any{"success": true}, 200)
}

func domainDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !requireDB(w) {
		return
	}

	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	domainID, _ := domainPathParts(r.URL.Path)
	if domainID == "" {
		errorResponse(w, "Not found", 404)
		return
	}
	var workspaceID string
	var wasDefault bool
	if err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text, COALESCE(is_default,false) FROM domains WHERE id = $1 AND deleted_at IS NULL`, domainID).Scan(&workspaceID, &wasDefault); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Domain not found", 404)
			return
		}
		errorResponse(w, "Database error", 500)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	var linkCount int
	err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM links WHERE domain_id = $1 AND deleted_at IS NULL`,
		domainID).Scan(&linkCount)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	// onLinks controls what happens to links attached to this domain:
	//   ""         -> block if any active links remain (safe default, back-compat)
	//   "reassign" -> move links to `target` domain (empty target = platform/NULL)
	//   "delete"   -> soft-delete the attached links along with the domain
	onLinks := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("onLinks")))
	target := strings.TrimSpace(r.URL.Query().Get("target")) // target domain id for reassign

	if linkCount > 0 && onLinks != "reassign" && onLinks != "delete" {
		errorResponse(w, fmt.Sprintf("Cannot delete domain with active links (link_count: %d)", linkCount), 409)
		return
	}

	// Resolve + validate the reassignment target up front. An empty target
	// (or the sentinel "platform"/"trims") means the platform domain -> NULL
	// domain_id, so the links fall back to trims.app/<code>.
	var targetDomainID any = nil
	if onLinks == "reassign" && target != "" && target != "platform" && target != "trims" {
		if target == domainID {
			errorResponse(w, "Cannot reassign links to the domain being deleted", 400)
			return
		}
		var targetWS string
		var targetVerified bool
		if e := db.Pool.QueryRow(ctx,
			`SELECT workspace_id::text, verified FROM domains WHERE id = $1 AND deleted_at IS NULL`, target).Scan(&targetWS, &targetVerified); e != nil {
			if errors.Is(e, pgx.ErrNoRows) {
				errorResponse(w, "Target domain not found", 404)
				return
			}
			errorResponse(w, "Database error", 500)
			return
		}
		if targetWS != workspaceID {
			errorResponse(w, "Target domain belongs to a different workspace", 403)
			return
		}
		targetDomainID = target
	}

	// Do the link mutation + domain soft-delete atomically so we never end up
	// with orphaned links pointing at a deleted domain.
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		errorResponse(w, "Database error", 500)
		return
	}
	defer tx.Rollback(ctx)

	if linkCount > 0 {
		switch onLinks {
		case "reassign":
			if _, err = tx.Exec(ctx,
				`UPDATE links SET domain_id = $2, updated_at = NOW() WHERE domain_id = $1 AND deleted_at IS NULL`,
				domainID, targetDomainID); err != nil {
				errorResponse(w, "Failed to reassign links", 500)
				return
			}
		case "delete":
			if _, err = tx.Exec(ctx,
				`UPDATE links SET deleted_at = NOW(), updated_at = NOW() WHERE domain_id = $1 AND deleted_at IS NULL`,
				domainID); err != nil {
				errorResponse(w, "Failed to delete links", 500)
				return
			}
		}
	}

	// Soft delete the domain
	if _, err = tx.Exec(ctx,
		`UPDATE domains SET deleted_at = NOW(), is_default = false, updated_at = NOW() WHERE id = $1`,
		domainID); err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	// If we just removed the default domain, promote another one (prefer a
	// verified domain, most recently added) so the workspace still has a
	// default. If none remain, the platform domain is the implicit default.
	if wasDefault {
		_, _ = tx.Exec(ctx, `
			UPDATE domains SET is_default = true, updated_at = NOW()
			WHERE id = (
				SELECT id FROM domains
				WHERE workspace_id = $1 AND deleted_at IS NULL
				ORDER BY verified DESC, created_at DESC
				LIMIT 1
			)`, workspaceID)
	}

	if err = tx.Commit(ctx); err != nil {
		errorResponse(w, "Database error", 500)
		return
	}

	jsonResponse(w, map[string]any{
		"success":        true,
		"links_affected": linkCount,
		"action":         onLinks,
	}, 200)
}
