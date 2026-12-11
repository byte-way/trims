package app

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/ua"
)

// HTTP layer for Bio Pages.
//
// Thin by design: validation, versioning and persistence live in internal/bio. These
// handlers resolve the caller's workspace with the existing middleware and helpers, so
// there is no second auth path to keep in step with the first.
//
// Routes (registered in internal/app/server.go):
//   GET    /api/v1/bio/pages                     list
//   POST   /api/v1/bio/pages                     create
//   POST   /api/v1/bio/pages/check-slug          availability
//   GET    /api/v1/bio/pages/:id                 page + schema
//   PUT    /api/v1/bio/pages/:id                 update metadata
//   DELETE /api/v1/bio/pages/:id                 soft delete
//   PUT    /api/v1/bio/pages/:id/schema          save draft schema
//   POST   /api/v1/bio/pages/:id/publish         publish
//   POST   /api/v1/bio/pages/:id/unpublish       take offline
//   GET    /api/v1/bio/pages/:id/versions        history
//   POST   /api/v1/bio/pages/:id/revert/:vid     revert
//   GET    /api/v1/bio/config                    surface capabilities

// bioScope authenticates, resolves the workspace, and checks the surface is enabled.
// Returns ("", "") when the request has already been answered.
func bioScope(w http.ResponseWriter, r *http.Request) (workspaceID, userID string) {
	if !requireDB(w) {
		return "", ""
	}
	if !bio.Enabled() {
		errorResponse(w, "Bio Pages is not enabled on this deployment", 404)
		return "", ""
	}
	userID, _ = r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return "", ""
	}
	workspaceID = strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return "", ""
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return "", ""
	}
	return workspaceID, userID
}

// bioError maps the service's sentinel errors to status codes, so every handler
// reports the same problem the same way.
func bioError(w http.ResponseWriter, err error, op string) {
	switch {
	case errors.Is(err, bio.ErrNotFound):
		errorResponse(w, "Bio page not found", 404)
	case errors.Is(err, bio.ErrSlugTaken):
		errorResponse(w, err.Error(), 409)
	case errors.Is(err, bio.ErrDisabled):
		errorResponse(w, err.Error(), 404)
	case errors.Is(err, bio.ErrPlanLimit):
		errorResponse(w, err.Error(), 402)
	default:
		// A plan limit is an offer, not a fault. It gets the same 403 upgrade_required
		// payload the rest of the product uses, so the frontend's existing upgrade modal
		// opens instead of showing a generic failure. A limit rendered as a 400 or a 500 is
		// a customer who concludes the product is broken rather than one who sees a price.
		var limit *bio.ErrLimitReached
		if errors.As(err, &limit) {
			saas.WriteUpgradeRequired(w, limit.Limit, limit.Message)
			return
		}
		// A schema validation failure is the caller's fault and its details are
		// actionable, so they are returned rather than swallowed into a 500.
		var invalid *bio.ErrInvalidSchema
		if errors.As(err, &invalid) {
			jsonResponse(w, map[string]any{
				"error":  "The page could not be saved because it is not valid.",
				"code":   422,
				"issues": invalid.Errors,
			}, 422)
			return
		}
		if isBioValidationErr(err) {
			errorResponse(w, err.Error(), 400)
			return
		}
		logger.Error("bio: "+op, zap.Error(err))
		errorResponse(w, "Something went wrong", 500)
	}
}

// isBioValidationErr recognises the plain input errors the service returns for bad
// slugs and oversized pages, which are 400s rather than 500s.
func isBioValidationErr(err error) bool {
	if errors.Is(err, bio.ErrSlugReserved) {
		return true
	}
	m := err.Error()
	for _, s := range []string{
		"slug must be", "slug can only contain", "names an existing TRIMS page",
		"is too large", "at least one block", "template not found",
		"slug validation unavailable",
		// Upload rejections. Every one of these is something the caller sent (an
		// unsupported type, an oversized file, bytes that are not the format they claimed)
		// so they are 400s with an actionable message rather than 500s.
		"cannot be uploaded", "larger than the", "upload did not complete",
		"is empty", "not a valid", "could not verify that file",
		"unsupported file type", "workspace id is required",
	} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// GET /api/v1/bio/config?workspace=
//
// Tells the dashboard what this deployment can do, so the UI never offers a control
// that cannot work. In particular it reports whether the AI builder is available and,
// when it is not, exactly what is missing: rather than the frontend guessing.
func bioConfigHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	aiOK, aiReason := bio.AIEnabled()
	count, _ := bio.CountPages(r.Context(), workspaceID)
	ent := bio.EntitlementsForWorkspace(r.Context(), workspaceID)
	aiUsed, _ := bio.AIGenerationsUsed(r.Context(), workspaceID)
	jsonResponse(w, map[string]any{
		"enabled":             true,
		"aiAvailable":         aiOK,
		"aiUnavailableReason": aiReason,
		// The origin published pages are served from, so the UI can show a creator the
		// address they are claiming before anything is created.
		//
		// Reported rather than assembled client-side for the same reason Page.publicUrl is:
		// bio pages are expected to move to their own domain, and a host written into a
		// component would keep printing the old one after the move. Empty when
		// unconfigured, which the client must treat as "cannot show a prefix" rather than
		// substituting one.
		"publicOrigin": bio.PublicOrigin(),
		// Reported but never used to decide anything client-side; the server enforces.
		"pageCount":       count,
		"availableBlocks": bio.AvailableBlockTypes(1),
		// The plan's limits, so the UI can say "1 of 3 pages" and disable a control with an
		// explanation before the customer fills in a form and gets refused. Advisory only:
		// every one of these is enforced server-side, and a client that ignores them gets a
		// 403 with an upgrade offer.
		"limits": map[string]any{
			"plan":                    ent.Plan,
			"maxPages":                ent.MaxPages,
			"aiGenerationsPerDay":     ent.AIGenerationsPerDay,
			"aiGenerationsUsed":       aiUsed,
			"maxActiveABTestsPerPage": ent.MaxActiveABTestsPerPage,
			"requireBranding":         ent.RequireBranding,
		},
		"slugRules": map[string]any{
			"minLength": bio.SlugMinLen,
			"maxLength": bio.SlugMaxLen,
			"pattern":   "letters, numbers, hyphens and underscores",
		},
	}, 200)
}

// GET|POST /api/v1/bio/pages
func bioPagesHandler(w http.ResponseWriter, r *http.Request) {
	// check-slug is a sub-path of the collection, and Go's mux has no path params, so
	// the tail is split here.
	if strings.HasSuffix(r.URL.Path, "/check-slug") {
		bioCheckSlugHandler(w, r)
		return
	}

	workspaceID, userID := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	ctx := r.Context()

	switch r.Method {
	case http.MethodGet:
		pages, err := bio.ListPages(ctx, workspaceID)
		if err != nil {
			bioError(w, err, "list pages")
			return
		}
		jsonResponse(w, map[string]any{"pages": pages}, 200)

	case http.MethodPost:
		var req struct {
			Slug       string `json:"slug"`
			Title      string `json:"title"`
			Archetype  string `json:"archetype"`
			TemplateID string `json:"template_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		page, err := bio.CreatePage(ctx, bio.CreatePageInput{
			WorkspaceID: workspaceID,
			UserID:      userID,
			Slug:        req.Slug,
			Title:       req.Title,
			Archetype:   req.Archetype,
			TemplateID:  req.TemplateID,
		})
		if err != nil {
			bioError(w, err, "create page")
			return
		}
		jsonResponse(w, map[string]any{"page": page}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// POST /api/v1/bio/pages/check-slug
func bioCheckSlugHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Slug string `json:"slug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	available, reason, err := bio.SlugAvailable(r.Context(), req.Slug)
	if err != nil {
		bioError(w, err, "check slug")
		return
	}
	jsonResponse(w, map[string]any{
		"available": available,
		"reason":    reason,
		"slug":      bio.NormalizeSlug(req.Slug),
		"publicUrl": bio.PublicURL(bio.NormalizeSlug(req.Slug)),
	}, 200)
}

// /api/v1/bio/pages/:id and its sub-resources.
func bioPageItemHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	ctx := r.Context()

	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/bio/pages/"), "/")
	if rest == "" {
		errorResponse(w, "Not found", 404)
		return
	}
	parts := strings.Split(rest, "/")
	pageID := parts[0]

	// Sub-resources.
	if len(parts) >= 2 {
		switch parts[1] {
		case "schema":
			bioSchemaHandler(w, r, workspaceID, userID, pageID)
		case "publish":
			if r.Method != http.MethodPost {
				errorResponse(w, "Method not allowed", 405)
				return
			}
			if err := bio.Publish(ctx, workspaceID, pageID); err != nil {
				bioError(w, err, "publish")
				return
			}
			page, _ := bio.GetPage(ctx, workspaceID, pageID)
			jsonResponse(w, map[string]any{"success": true, "page": page}, 200)
		case "unpublish":
			if r.Method != http.MethodPost {
				errorResponse(w, "Method not allowed", 405)
				return
			}
			if err := bio.Unpublish(ctx, workspaceID, pageID); err != nil {
				bioError(w, err, "unpublish")
				return
			}
			jsonResponse(w, map[string]any{"success": true}, 200)
		case "custom-domain":
			bioCustomDomainHandler(w, r, workspaceID, pageID)
		case "generate":
			bioGenerateHandler(w, r, workspaceID, userID, pageID)
		case "ai-edit":
			bioAIEditHandler(w, r, workspaceID, userID, pageID)
		case "versions":
			if r.Method != http.MethodGet {
				errorResponse(w, "Method not allowed", 405)
				return
			}
			limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
			versions, err := bio.ListVersions(ctx, workspaceID, pageID, limit)
			if err != nil {
				bioError(w, err, "list versions")
				return
			}
			jsonResponse(w, map[string]any{"versions": versions}, 200)
		case "revert":
			if r.Method != http.MethodPost || len(parts) < 3 {
				errorResponse(w, "Not found", 404)
				return
			}
			versionID, err := bio.Revert(ctx, workspaceID, pageID, parts[2], userID)
			if err != nil {
				bioError(w, err, "revert")
				return
			}
			jsonResponse(w, map[string]any{"success": true, "versionId": versionID}, 200)
		default:
			errorResponse(w, "Not found", 404)
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		page, err := bio.GetPage(ctx, workspaceID, pageID)
		if err != nil {
			bioError(w, err, "get page")
			return
		}
		schema, versionID, err := bio.GetSchema(ctx, workspaceID, pageID)
		if err != nil {
			bioError(w, err, "get schema")
			return
		}
		jsonResponse(w, map[string]any{
			"page": page, "schema": schema, "versionId": versionID,
		}, 200)

	case http.MethodPut:
		var req struct {
			Title        *string `json:"title"`
			InternalName *string `json:"internal_name"`
			Slug         *string `json:"slug"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if err := bio.UpdatePage(ctx, workspaceID, pageID, bio.UpdatePageInput{
			Title: req.Title, InternalName: req.InternalName, Slug: req.Slug,
		}); err != nil {
			bioError(w, err, "update page")
			return
		}
		page, _ := bio.GetPage(ctx, workspaceID, pageID)
		jsonResponse(w, map[string]any{"page": page}, 200)

	case http.MethodDelete:
		if err := bio.DeletePage(ctx, workspaceID, pageID); err != nil {
			bioError(w, err, "delete page")
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// PUT /api/v1/bio/pages/:id/schema, save a draft version.
func bioSchemaHandler(w http.ResponseWriter, r *http.Request, workspaceID, userID, pageID string) {
	if r.Method != http.MethodPut {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Schema  *bio.PageSchema `json:"schema"`
		Summary string          `json:"change_summary"`
		// Autosave marks a save the editor made on its own, rather than one the user
		// asked for. Such saves coalesce into each other so continuous editing produces
		// a readable history instead of a version per pause.
		Autosave bool `json:"autosave"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	if req.Schema == nil {
		errorResponse(w, "schema is required", 400)
		return
	}
	source := "manual"
	if req.Autosave {
		source = "autosave"
	}
	versionID, err := bio.SaveSchema(r.Context(), bio.SaveSchemaInput{
		WorkspaceID: workspaceID,
		PageID:      pageID,
		UserID:      userID,
		Schema:      req.Schema,
		Source:      source,
		Summary:     req.Summary,
		// Only autosaves coalesce. An explicit save is a checkpoint the user chose to
		// create and must survive as its own entry.
		Coalesce: req.Autosave,
	})
	if err != nil {
		bioError(w, err, "save schema")
		return
	}
	jsonResponse(w, map[string]any{"success": true, "versionId": versionID}, 200)
}

// GET /api/v1/public/bio/sitemap: published slugs, for the frontend's sitemap.xml.
//
// Public and unauthenticated, which is fine: every value returned is already a public URL
// that anybody can discover by visiting it. What it must not leak is drafts, deleted pages,
// or anything about the workspace behind them, so it returns exactly a slug and a
// timestamp, for published pages only.
//
// Bounded rather than paginated. A sitemap consumer wants one document, and a hard cap is
// the way to stop an unbounded scan of the table from a route with no auth. Google
// caps a sitemap at 50,000 URLs anyway, so this is the same ceiling the format has.
func bioSitemapHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if !bio.Enabled() {
		errorResponse(w, "Not found", 404)
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// §20 rate limiting. The response is heavily cached and the URL takes no parameters, so
	// a cache in front absorbs normal crawler traffic, but this is a fifty-thousand-row
	// scan behind no auth, and a caller who ignores the cache headers can ask for it as fast
	// as the database will answer. A small budget is plenty: a crawler polls a sitemap on the
	// order of once an hour.
	if !cache.AllowN(r.Context(), "biositemap:"+hashIdentifier(getClientIP(r)), 20, 10*time.Minute) {
		errorResponse(w, "Too many requests", 429)
		return
	}

	entries, err := bio.PublishedSlugs(r.Context(), 50000)
	if err != nil {
		logger.Error("bio sitemap", zap.Error(err))
		errorResponse(w, "Something went wrong", 500)
		return
	}
	// Cached hard. A sitemap is polled by crawlers and changes only when somebody
	// publishes.
	w.Header().Set("Cache-Control", "public, max-age=600, s-maxage=3600")
	jsonResponse(w, map[string]any{"pages": entries}, 200)
}

// GET /api/v1/bio/templates: the starter gallery.
//
// Auth'd but not workspace-scoped, unlike every other route here, because templates are
// platform content: one curated global set, seeded by migration 069, readable by everyone
// and writable by nobody. Adding one is a migration, which is what keeps a tenant from
// publishing a template into everyone else's gallery.
//
// Each entry carries its full schema so the gallery renders a real preview with the
// production renderer instead of a screenshot. A screenshot goes stale the moment a
// template or a block component changes, and nothing reports that it has.
func bioTemplatesHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if !bio.Enabled() {
		errorResponse(w, "Bio Pages is not enabled on this deployment", 404)
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	templates, err := bio.ListTemplates(r.Context())
	if err != nil {
		bioError(w, err, "list templates")
		return
	}
	// Cacheable: the set only changes on deploy.
	w.Header().Set("Cache-Control", "private, max-age=300")
	jsonResponse(w, map[string]any{"templates": templates}, 200)
}

// GET /api/v1/public/bio/:slug, the world-facing read, no auth.
//
// Unauthenticated and workspace-agnostic: this is what the public page
// renderer calls. It only ever returns published, non-deleted pages, so a draft is
// never reachable from here.
func bioPublicPageHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	if !bio.Enabled() {
		errorResponse(w, "Not found", 404)
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	slug := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/public/bio/"), "/")
	if slug == "" || strings.Contains(slug, "/") {
		errorResponse(w, "Not found", 404)
		return
	}

	// Rate limited, and the reason is the country/bucket parameters below
	//
	// §20 requires rate limiting on public routes. This one looked exempt because it is a
	// cached read: the response carries max-age=60 and the frontend caches it, so repeat
	// traffic never reached the database.
	//
	// The visitor context changed that. country and bucket are in the URL because they are
	// part of a cache key, which means a caller can vary them: 676 possible country codes
	// times ten buckets is several thousand distinct URLs per slug, none of them cached,
	// each costing a page query and a plan lookup. Caching made this endpoint cheap and
	// personalisation handed back a way to opt out of the cache.
	//
	// The budget is per address and generous: a real visitor loads a page
	// once and Next caches it server-side, so nobody legitimate approaches this. Fails open:
	// a Redis outage must not take every public bio page offline.
	if !cache.AllowN(r.Context(), "biopage:"+hashIdentifier(getClientIP(r)), 240, time.Minute) {
		errorResponse(w, "Too many requests", 429)
		return
	}
	// The visitor's country and A/B bucket arrive as query parameters, not headers, and
	// that is deliberate: the frontend caches this fetch for sixty seconds, and only the
	// query string is part of that cache key. As headers they would be ignored by the
	// cache, and every visitor inside the window would be served whatever the first one
	// resolved to: one country's content shown worldwide for a minute, and an A/B test
	// assigning in sixty-second blocks instead of per person.
	//
	// They are derived server-side at the redirect handler (see bioVisitorContext) and are
	// not trusted here beyond being normalised. Nothing they select is private: every
	// branch of a geo or A/B block is public content on a public page, so a caller passing
	// their own values just sees a different arrangement of things they could already see.
	bucket, _ := strconv.Atoi(r.URL.Query().Get("bucket"))
	vc := bio.VisitorContext{
		Country: bio.NormalizeCountry(r.URL.Query().Get("country")),
		Bucket:  bucket,
	}

	page, err := bio.GetPublicPage(r.Context(), slug, vc)
	if err != nil {
		if errors.Is(err, bio.ErrNotFound) {
			errorResponse(w, "Not found", 404)
			return
		}
		logger.Error("bio: public page", zap.Error(err))
		errorResponse(w, "Something went wrong", 500)
		return
	}
	// Short public cache: a published page changes rarely, and 60s keeps a burst of
	// traffic from a social post off the database without making an edit feel stuck.
	//
	// Safe to make this public despite the personalisation, because the varying inputs are
	// in the URL. Two visitors with different countries request different URLs and so get
	// different cache entries; the composed HTML one hop up is what must not be shared, and
	// that is marked no-store.
	w.Header().Set("Cache-Control", "public, max-age=60, stale-while-revalidate=300")
	jsonResponse(w, page, 200)
}

// registerBioRoutes wires the surface up. Called from main's route setup.
//
// Two different gates, on purpose:
//
//   - Pages are entitlement-gated. Every plan includes at least one, and the per-plan caps
//     are enforced in internal/bio by the code that owns the data.
//   - Everything else (assets, flows, customers, analytics) keeps the plan-feature gate
//     on writes, while reads pass through so a downgraded workspace can still see and
//     export what it built while paying. That is gateFeatureOnWrite's existing rationale.
//
// The split matters because it is where a paywall and a plan table disagreed once already.
// Anything added here should be gated by whichever of the two describes it, not by
// whichever helper is nearest.
func registerBioRoutes(mux *http.ServeMux) {
	if !bio.Enabled() {
		// Not registered at all when disabled, so the routes 404 rather than existing
		// and refusing: there is nothing to discover on a deployment without it.
		return
	}
	gate := func(h http.Handler) http.Handler {
		return auth.RequireAuth(gateFeatureOnWrite(saas.FeatureAdvancedAnalytics, h))
	}
	mux.Handle("/api/v1/bio/config", gate(http.HandlerFunc(bioConfigHandler)))
	// Templates are a read of platform content, so they carry auth but skip the plan
	// gate: browsing what you could build must not be a paid feature, and the gate
	// applies on create anyway.
	mux.Handle("/api/v1/bio/templates", auth.RequireAuth(http.HandlerFunc(bioTemplatesHandler)))
	// Page routes follow the bio entitlement model, not the analytics feature flag.
	//
	// A bio page is included on every plan; free gets one. The caps live in
	// internal/bio/entitlements.go and are enforced in the layer that owns the data:
	// CreatePage calls checkPageQuota, SaveSchema calls checkABTestQuota, and both AI
	// handlers call CheckAIAllowance before any model round trip. So free plans cannot
	// spend model budget even though these routes are not feature-gated.
	//
	// Wrapping them in gateFeatureOnWrite as well would make every write Pro-only and
	// contradict the entitlements reported through /api/v1/bio/config, which tell a free
	// workspace that one bio page is included.
	//
	// Flows, customers and assets keep the paid gate further down. Those are marketing
	// automation and subscriber management, which is value we sell, rather than the page
	// the plan already promised.
	pageRoute := func(h http.Handler) http.Handler { return auth.RequireAuth(h) }
	mux.Handle("/api/v1/bio/pages", pageRoute(http.HandlerFunc(bioPagesHandler)))
	// Registered exactly, and without the plan gate.
	//
	// An exact pattern wins over a prefix in ServeMux. Without this line
	// "/api/v1/bio/pages/check-slug" would match the "/api/v1/bio/pages/" prefix below,
	// and the item handler would read "check-slug" as a page id.
	//
	// gateFeatureOnWrite treats every POST as a paid write, but this is a read; it is
	// POST only because it carries a JSON body. Asking whether an address is free must
	// not be a paid feature, and the create it precedes carries its own gate.
	mux.Handle("/api/v1/bio/pages/check-slug", pageRoute(http.HandlerFunc(bioCheckSlugHandler)))
	mux.Handle("/api/v1/bio/pages/", pageRoute(http.HandlerFunc(bioPageItemHandler)))

	// Assets. Uploads go direct to object storage with a presigned URL; these routes
	// authorise and then verify. See internal/bio/assets.go for why verification is a
	// separate step and why §20's server-side MIME check happens there.
	mux.Handle("/api/v1/bio/assets", gate(http.HandlerFunc(bioAssetsHandler)))
	mux.Handle("/api/v1/bio/assets/", gate(http.HandlerFunc(bioAssetItemHandler)))

	// Email flows. The engine runs on a worker; these routes only author and inspect.
	mux.Handle("/api/v1/bio/flows", gate(http.HandlerFunc(bioFlowsHandler)))
	mux.Handle("/api/v1/bio/flows/", gate(http.HandlerFunc(bioFlowItemHandler)))

	mux.Handle("/api/v1/bio/analytics/", gate(http.HandlerFunc(bioAnalyticsHandler)))
	mux.Handle("/api/v1/bio/customers", gate(http.HandlerFunc(bioCustomersHandler)))
	mux.Handle("/api/v1/bio/customers/", gate(http.HandlerFunc(bioCustomerItemHandler)))

	// The page tracker. No auth by necessity, it is called from a stranger's browser,
	// so it is rate limited, bot filtered, and accepts nothing a caller could fake.
	// Registered before the catch-all public prefix below so it is not swallowed by it.
	mux.Handle("/api/v1/public/bio/event", http.HandlerFunc(bioPublicEventHandler))
	// Lead capture and unsubscribe. Also public, also registered before the catch-all.
	mux.Handle("/api/v1/public/bio/email-capture", http.HandlerFunc(bioEmailCaptureHandler))
	mux.Handle("/api/v1/public/bio/unsubscribe", http.HandlerFunc(bioUnsubscribeHandler))
	mux.Handle("/api/v1/public/bio/sitemap", http.HandlerFunc(bioSitemapHandler))

	// Public renderer read. No auth, no plan gate.
	mux.Handle("/api/v1/public/bio/", http.HandlerFunc(bioPublicPageHandler))
}

// AI generation.
//
//   POST /api/v1/bio/pages/:id/generate   write a page from a brief
//   POST /api/v1/bio/pages/:id/ai-edit    change a page from an instruction
//
// Both REPLACE the page's draft schema with a new version and leave the published version
// alone, so a generation on a live page is private until Publish. That falls out of the
// two-pointer model rather than being special-cased here.
//
// A generation is also fully undoable without a special mechanism: it lands as an ordinary
// version, so History -> Restore reverts it like any other change. That is why generating
// over an existing page is safe enough to offer.

// bioAIError maps the generation failures to responses.
//
// The split that matters: a configuration problem is reported with the reason verbatim
// because the reader can fix it, whereas a rejected generation returns the validator's
// paths for the UI and keeps the model's raw output in the server log only. Storing or
// echoing that output would put unvalidated model text on a user-facing surface.
func bioAIError(w http.ResponseWriter, err error, op string) {
	var unavailable *bio.ErrAIUnavailable
	if errors.As(err, &unavailable) {
		// 503, not 500: nothing is broken, the capability is switched off or unconfigured.
		errorResponse(w, unavailable.Error(), 503)
		return
	}

	var provider *bio.ErrAIProvider
	if errors.As(err, &provider) {
		logger.Error("bio ai: provider refused", zap.String("op", op),
			zap.Int("status", provider.Status), zap.String("message", provider.Message))
		if provider.Retryable() {
			errorResponse(w, "The AI service is busy. Try again in a moment.", 503)
			return
		}
		// A key or quota problem is ours, not the user's, and must not read as their
		// mistake.
		errorResponse(w, "The AI service rejected the request. This is a server configuration problem.", 502)
		return
	}

	var rejected *bio.ErrGenerationRejected
	if errors.As(err, &rejected) {
		// The raw reply goes to the log and nowhere else. It is the only artefact that
		// explains the failure, and it is unvalidated model output.
		logger.Warn("bio ai: generated schema rejected", zap.String("op", op),
			zap.Int("problems", len(rejected.Problems)),
			zap.Int("calls", rejected.Usage.Calls),
			zap.String("raw_reply", rejected.RawReply))
		jsonResponse(w, map[string]any{
			"error":  "The AI could not produce a usable page. Try describing it differently.",
			"code":   422,
			"issues": rejected.Problems,
		}, 422)
		return
	}

	if errors.Is(err, context.DeadlineExceeded) {
		errorResponse(w, "The AI took too long. Try a shorter description.", 504)
		return
	}
	bioError(w, err, op)
}

// bioGenerateHandler writes a page from a brief.
func bioGenerateHandler(w http.ResponseWriter, r *http.Request, workspaceID, userID, pageID string) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Brief     string   `json:"brief"`
		Archetype string   `json:"archetype"`
		AssetIDs  []string `json:"asset_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Confirms the caller owns this page before spending a model call. Generating first
	// and checking after would let anyone with a page id burn our tokens.
	page, err := bio.GetPage(r.Context(), workspaceID, pageID)
	if err != nil {
		bioError(w, err, "generate: load page")
		return
	}

	// Daily allowance, also before the model call. This is the only limit on this surface
	// that protects money we spend rather than value we sell, so it is checked at the last
	// point before the spend happens.
	if err := bio.CheckAIAllowance(r.Context(), workspaceID); err != nil {
		bioError(w, err, "generate: allowance")
		return
	}

	// The asset list is resolved server-side, not taken from the request
	//
	// The prompt tells the model never to invent an asset id, which makes this list the only
	// legitimate source of one. Taking it from the body would let a caller name any id,
	// including another workspace's, and the model would place it in an image block exactly
	// as instructed. AssetIDsForGeneration returns only this workspace's ready images, so an
	// upload still in flight cannot end up in a published page pointing at nothing.
	//
	// The client's list is used only as a preference for which of them to offer.
	assetIDs, err := bio.AssetIDsForGeneration(r.Context(), workspaceID, 20)
	if err != nil {
		// Not fatal. No assets means the prompt tells the model to avoid asset-bearing blocks,
		// which is a worse page but a valid one: far better than refusing to generate.
		assetIDs = nil
	}
	if len(req.AssetIDs) > 0 && len(assetIDs) > 0 {
		assetIDs = intersect(assetIDs, req.AssetIDs)
	}

	started := time.Now()
	result, err := bio.GenerateSchema(r.Context(), bio.GenerateRequest{
		Brief:     req.Brief,
		Archetype: req.Archetype,
		PageTitle: page.Title,
		AssetIDs:  assetIDs,
	})
	if err != nil {
		// Logged before the error response, and with the tokens the failure cost.
		// A failed generation is still a billed generation, and it is also the only case where
		// the raw reply matters, so the row carrying it is the row that explains the failure.
		bioLogGeneration(r, workspaceID, pageID, "", bio.GenerationFull,
			req.Brief, req.Archetype, req.AssetIDs, started, nil, err)
		bioAIError(w, err, "generate")
		return
	}

	versionID, err := bio.SaveSchema(r.Context(), bio.SaveSchemaInput{
		WorkspaceID: workspaceID,
		PageID:      pageID,
		UserID:      userID,
		Schema:      result.Schema,
		Source:      "ai_generate",
		// Recorded so a page can be traced to the words that produced it, which is the
		// only way to tell a bad prompt from a bad brief later.
		AIInstruction: req.Brief,
		Summary:       "Generated by AI",
		// Never coalesced. A generation replaces the whole page, so it is a checkpoint
		// somebody must be able to get back to.
		Coalesce: false,
	})
	if err != nil {
		// The generation succeeded and the save failed. Logged as a success with no version
		// id, because the tokens were spent and the model did its job: filing this as a
		// generation failure would blame the model for a database problem and corrupt the
		// repair-rate signal that exists to spot a bad prompt.
		bioLogGeneration(r, workspaceID, pageID, "", bio.GenerationFull,
			req.Brief, req.Archetype, req.AssetIDs, started, result, nil)
		bioError(w, err, "generate: save")
		return
	}

	bioLogGeneration(r, workspaceID, pageID, versionID, bio.GenerationFull,
		req.Brief, req.Archetype, req.AssetIDs, started, result, nil)
	bioLogAIUsage("generate", pageID, result)
	jsonResponse(w, map[string]any{
		"success":   true,
		"versionId": versionID,
		"schema":    result.Schema,
		"repaired":  result.Repaired,
	}, 200)
}

// bioAIEditHandler applies an instruction to the current draft.
func bioAIEditHandler(w http.ResponseWriter, r *http.Request, workspaceID, userID, pageID string) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Instruction string `json:"instruction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Loaded through the workspace-scoped read, so this is the ownership check as well
	// as the input to the edit.
	currentSchema, _, err := bio.GetSchema(r.Context(), workspaceID, pageID)
	if err != nil {
		bioError(w, err, "ai edit: load schema")
		return
	}

	// An edit is a full model round trip, so it draws on the same allowance as a
	// generation. Counting them separately would let a customer spend twice the budget by
	// splitting their work between the two buttons.
	if err := bio.CheckAIAllowance(r.Context(), workspaceID); err != nil {
		bioError(w, err, "ai edit: allowance")
		return
	}

	started := time.Now()
	result, err := bio.EditSchema(r.Context(), currentSchema, req.Instruction)
	if err != nil {
		bioLogGeneration(r, workspaceID, pageID, "", bio.GenerationEdit,
			req.Instruction, "", nil, started, nil, err)
		bioAIError(w, err, "ai edit")
		return
	}

	versionID, err := bio.SaveSchema(r.Context(), bio.SaveSchemaInput{
		WorkspaceID:   workspaceID,
		PageID:        pageID,
		UserID:        userID,
		Schema:        result.Schema,
		Source:        "ai_edit",
		AIInstruction: req.Instruction,
		Summary:       "AI edit: " + truncateForSummary(req.Instruction, 80),
		Coalesce:      false,
	})
	if err != nil {
		bioLogGeneration(r, workspaceID, pageID, "", bio.GenerationEdit,
			req.Instruction, "", nil, started, result, nil)
		bioError(w, err, "ai edit: save")
		return
	}

	bioLogGeneration(r, workspaceID, pageID, versionID, bio.GenerationEdit,
		req.Instruction, "", nil, started, result, nil)
	bioLogAIUsage("ai_edit", pageID, result)
	jsonResponse(w, map[string]any{
		"success":   true,
		"versionId": versionID,
		"schema":    result.Schema,
		"repaired":  result.Repaired,
	}, 200)
}

// bioLogAIUsage records what a generation cost.
//
// cached_input is logged separately on purpose. The system prefix is several thousand
// tokens and identical on every request, so it should be a cache read almost always. A run
// of zeroes here means the prefix has stopped being byte-stable and every generation is
// being billed at full input rate: a cost regression that is invisible in every other
// signal, including latency.
func bioLogAIUsage(op, pageID string, r *bio.GenerateResult) {
	if logger == nil {
		return
	}
	logger.Info("bio ai usage",
		zap.String("op", op),
		zap.String("page_id", pageID),
		zap.String("prompt_id", r.PromptID),
		zap.Int("calls", r.Usage.Calls),
		zap.Bool("repaired", r.Repaired),
		zap.Int("input_tokens", r.Usage.InputTokens),
		zap.Int("cached_input_tokens", r.Usage.CachedInputTokens),
		zap.Int("output_tokens", r.Usage.OutputTokens))
}

// Assets.
//
//   GET    /api/v1/bio/assets                 list, optionally filtered by type
//   POST   /api/v1/bio/assets/presign         authorise one direct-to-bucket upload
//   POST   /api/v1/bio/assets/:id/confirm     verify the bytes and make it usable
//   DELETE /api/v1/bio/assets/:id             soft-delete the row, delete the object
//
// The upload itself never passes through this process. See internal/bio/store.go.

// GET /api/v1/bio/assets: the picker's list.
func bioAssetsHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	assets, err := bio.ListAssets(r.Context(), workspaceID, r.URL.Query().Get("type"), limit)
	if err != nil {
		bioError(w, err, "assets list")
		return
	}
	jsonResponse(w, map[string]any{
		"assets": assets,
		// Reported so the UI hides the upload control with a reason rather than offering one
		// that cannot work, the same way the AI panel behaves without a model.
		"uploadsEnabled": bio.StorageEnabled(),
	}, 200)
}

// bioAssetItemHandler routes /assets/presign and /assets/:id/*.
func bioAssetItemHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/bio/assets"), "/")

	switch {
	case rest == "presign":
		bioAssetPresignHandler(w, r, workspaceID, userID)

	case strings.HasSuffix(rest, "/confirm"):
		assetID := strings.TrimSuffix(rest, "/confirm")
		if assetID == "" || strings.Contains(assetID, "/") {
			errorResponse(w, "Not found", 404)
			return
		}
		if r.Method != http.MethodPost {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		asset, err := bio.ConfirmUpload(r.Context(), workspaceID, assetID)
		if err != nil {
			bioError(w, err, "asset confirm")
			return
		}
		jsonResponse(w, asset, 200)

	case rest != "" && !strings.Contains(rest, "/"):
		if r.Method != http.MethodDelete {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		if err := bio.DeleteAsset(r.Context(), workspaceID, rest); err != nil {
			bioError(w, err, "asset delete")
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		errorResponse(w, "Not found", 404)
	}
}

// POST /api/v1/bio/assets/presign: authorise one upload.
//
// The client does not choose the key, the type or the limit. It states a filename, a MIME
// type and a size. The filename is stored for display and is never used to build the object
// key; the type is checked against a closed allowlist and then bound into the signature; the
// size limit comes from the type, not from the request. So the only thing a caller can
// influence is whether an upload is authorised, not what it is authorised to do.
func bioAssetPresignHandler(w http.ResponseWriter, r *http.Request, workspaceID, userID string) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	var req struct {
		FileName  string `json:"file_name"`
		MimeType  string `json:"mime_type"`
		SizeBytes int64  `json:"size_bytes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}

	// Per-user budget on authorisations, not on bytes.
	//
	// A presigned URL is a write credential for our bucket, so the thing worth limiting is how
	// many can be minted. Without this, a script with a session can mint them as fast as the
	// database will write pending rows: each one a key somebody may then fill with 500MB.
	if !cache.AllowN(r.Context(), "bioasset:"+hashIdentifier(userID), 120, 10*time.Minute) {
		errorResponse(w, "Too many uploads started. Wait a moment and try again.", 429)
		return
	}

	res, err := bio.PresignUpload(r.Context(), bio.PresignUploadInput{
		WorkspaceID: workspaceID,
		UserID:      userID,
		FileName:    req.FileName,
		MimeType:    req.MimeType,
		SizeBytes:   req.SizeBytes,
	})
	if err != nil {
		if errors.Is(err, bio.ErrStorageUnavailable) {
			// 503 with the reason, not a 500. An operator reading this needs to know storage
			// is unconfigured rather than that something broke.
			errorResponse(w, err.Error(), 503)
			return
		}
		bioError(w, err, "asset presign")
		return
	}
	jsonResponse(w, res, 200)
}

// Email flows.
//
//   GET    /api/v1/bio/flows              list
//   POST   /api/v1/bio/flows              create
//   PUT    /api/v1/bio/flows/:id          update
//   POST   /api/v1/bio/flows/:id/status   pause or resume
//   GET    /api/v1/bio/flows/:id/stats    delivery counts
//   DELETE /api/v1/bio/flows/:id          delete, with its enrolments and ledger
//
// Nothing here sends. Sending is bio-email-flows, a worker, because a request that transmits
// mail synchronously ties a creator's save button to a third party's latency.

type bioFlowPayload struct {
	PageID      string         `json:"page_id"`
	Name        string         `json:"name"`
	TriggerType string         `json:"trigger_type"`
	Status      string         `json:"status"`
	Steps       []bio.FlowStep `json:"steps"`
}

func bioFlowsHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	switch r.Method {
	case http.MethodGet:
		flows, err := bio.ListFlows(r.Context(), workspaceID)
		if err != nil {
			bioError(w, err, "flows list")
			return
		}
		jsonResponse(w, map[string]any{
			"flows": flows,
			// So the UI can say sending is not configured rather than letting a creator
			// build a sequence and wonder why nothing arrives.
			"sendingEnabled": bio.SendingEnabled(),
		}, 200)

	case http.MethodPost:
		var p bioFlowPayload
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		id, err := bio.SaveFlow(r.Context(), bio.SaveFlowInput{
			WorkspaceID: workspaceID, PageID: p.PageID, Name: p.Name,
			TriggerType: p.TriggerType, Status: p.Status, Steps: p.Steps,
		})
		if err != nil {
			bioError(w, err, "flow create")
			return
		}
		jsonResponse(w, map[string]any{"id": id}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func bioFlowItemHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/bio/flows"), "/")
	if rest == "" {
		errorResponse(w, "Not found", 404)
		return
	}

	switch {
	case strings.HasSuffix(rest, "/status"):
		flowID := strings.TrimSuffix(rest, "/status")
		if r.Method != http.MethodPost || strings.Contains(flowID, "/") {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		var body struct {
			Status string `json:"status"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if err := bio.SetFlowStatus(r.Context(), workspaceID, flowID, body.Status); err != nil {
			bioError(w, err, "flow status")
			return
		}
		w.WriteHeader(http.StatusNoContent)

	case strings.HasSuffix(rest, "/stats"):
		flowID := strings.TrimSuffix(rest, "/stats")
		if r.Method != http.MethodGet || strings.Contains(flowID, "/") {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		stats, err := bio.FlowStatsFor(r.Context(), workspaceID, flowID)
		if err != nil {
			bioError(w, err, "flow stats")
			return
		}
		jsonResponse(w, stats, 200)

	case !strings.Contains(rest, "/"):
		switch r.Method {
		case http.MethodPut:
			var p bioFlowPayload
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&p); err != nil {
				errorResponse(w, "Invalid JSON body", 400)
				return
			}
			if _, err := bio.SaveFlow(r.Context(), bio.SaveFlowInput{
				WorkspaceID: workspaceID, FlowID: rest, PageID: p.PageID, Name: p.Name,
				TriggerType: p.TriggerType, Status: p.Status, Steps: p.Steps,
			}); err != nil {
				bioError(w, err, "flow update")
				return
			}
			w.WriteHeader(http.StatusNoContent)

		case http.MethodDelete:
			if err := bio.DeleteFlow(r.Context(), workspaceID, rest); err != nil {
				bioError(w, err, "flow delete")
				return
			}
			w.WriteHeader(http.StatusNoContent)

		default:
			errorResponse(w, "Method not allowed", 405)
		}

	default:
		errorResponse(w, "Not found", 404)
	}
}

// bioLogGeneration writes the durable audit row for one AI attempt.
//
// It never fails the request.
// A generation that worked must not be reported as an error because its audit row would not
// insert. The write happens on a background context with its own short timeout, so a slow
// insert also cannot extend the latency of a request that is already finished with the model.
//
// The consequence, stated plainly because it is a real one: this table is also the quota
// ledger, so if it stops accepting writes the daily allowance stops counting and becomes
// unlimited. That is still the right trade, refusing a paid feature over bookkeeping is
// worse, but a sustained failure here is a spend incident, which is why it logs at warn.
//
// Exactly one of result or genErr is expected. Both nil records an attempt with no spend,
// which is what a save failure after a successful generation looks like from here.
func bioLogGeneration(
	r *http.Request,
	workspaceID, pageID, versionID, genType string,
	prompt, archetype string, assetIDs []string,
	started time.Time,
	result *bio.GenerateResult, genErr error,
) {
	if db.Pool == nil || !bio.Enabled() {
		return
	}

	entry := bio.GenerationLog{
		WorkspaceID: workspaceID,
		PageID:      pageID,
		VersionID:   versionID,
		UserPrompt:  prompt,
		Archetype:   archetype,
		AssetIDs:    assetIDs,
		Type:        genType,
		Model:       bio.AIModel(),
		LatencyMS:   bio.SinceMS(started),
	}

	switch {
	case genErr != nil:
		entry.Success = false
		entry.ErrorMessage = genErr.Error()
		// A failed call is still a billed call. Recovered from the error so the cost report
		// does not understate spend by exactly the amount nobody is watching.
		u := bio.UsageFromError(genErr)
		entry.InputTokens, entry.OutputTokens, entry.CachedInputTokens =
			u.InputTokens, u.OutputTokens, u.CachedInputTokens
	case result != nil:
		entry.Success = true
		entry.Repaired = result.Repaired
		entry.PromptID = result.PromptID
		entry.Schema = result.Schema
		entry.InputTokens, entry.OutputTokens, entry.CachedInputTokens =
			result.Usage.InputTokens, result.Usage.OutputTokens, result.Usage.CachedInputTokens
	}

	// Detached from the request context. The response may already have been written, and on
	// the failure paths the caller returns immediately afterwards, so a context tied to the
	// request could be cancelled before the insert lands.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer cancel()
	if err := bio.LogGeneration(ctx, entry); err != nil && logger != nil {
		logger.Warn("bio ai generation log insert failed; the daily allowance is not counting",
			zap.Error(err), zap.String("workspace_id", workspaceID))
	}
}

// intersect keeps the members of allowed that also appear in wanted.
//
// Order follows allowed, not the request, so the newest assets stay first regardless of how a
// client ordered its preference. Returns allowed unchanged when the intersection is empty: a
// client asking only for ids it does not own should get the assets it does own rather than
// none, because "none" makes the model skip image blocks entirely.
func intersect(allowed, wanted []string) []string {
	want := make(map[string]bool, len(wanted))
	for _, w := range wanted {
		want[w] = true
	}
	out := make([]string, 0, len(allowed))
	for _, a := range allowed {
		if want[a] {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return allowed
	}
	return out
}

func truncateForSummary(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// Event tracking and bio analytics.
//
//   POST /api/v1/public/bio/event            public, no auth: the page tracker
//   GET  /api/v1/bio/analytics/overview      workspace totals
//   GET  /api/v1/bio/analytics/blocks/:id    per-block click-through rates

// bioEventPayload is what the browser may send. Small.
//
// Everything a caller could profit from faking (workspace, revenue, geo, device, the
// visitor's identity) is absent and derived server-side. The client supplies only what
// it alone knows: which page, what happened, and which block.
type bioEventPayload struct {
	PageID    string `json:"page_id"`
	EventType string `json:"event_type"`
	BlockID   string `json:"block_id"`
	BlockType string `json:"block_type"`
	SessionID string `json:"session_id"`
	// ABBucket is the A/B decile the server put in the HTML this page was built from.
	//
	// The one piece of server-derived state the client legitimately reports back, because
	// it is the only party that knows which build of the page it is looking at. Re-deriving
	// it here would use the address as seen by this request, and a visitor whose address
	// changed between the page load and the beacon would have their click filed against a
	// variant they were never shown.
	//
	// A pointer so "absent" is distinguishable from bucket 0. Unsigned integers make that
	// distinction impossible, and bucket 0 is a real bucket.
	ABBucket *int `json:"ab_bucket"`
}

// bioPublicEventHandler records one interaction on a published bio page.
//
// It always answers 204.
// Analytics must never be able to break a page. The browser sends this with
// navigator.sendBeacon, which ignores the response entirely, so a status code is only
// useful to an attacker probing for valid page ids. An unknown page, a rejected event
// type, a rate-limited caller and a database error are therefore indistinguishable from
// outside: all 204, all logged server-side at most.
//
// The one exception is a malformed body, which cannot be a real beacon.
func bioPublicEventHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !bio.Enabled() || db.Pool == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Bounded read. This is a public endpoint and the body is tiny; without a cap it is
	// a memory sink.
	var payload bioEventPayload
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&payload); err != nil {
		errorResponse(w, "Invalid body", 400)
		return
	}

	ip := getClientIP(r)
	userAgent := r.UserAgent()

	// Bots are dropped, not counted
	//
	// This is a correctness decision, not hygiene. Page views are the denominator of
	// every click-through rate on this surface, and a bio page URL sits in a public
	// social profile where it is crawled constantly. Counting crawler views would
	// deflate every creator's CTR and make the one number this feature exists
	// to report wrong in a way that looks plausible.
	if ua.IsBot(userAgent) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Per-visitor, per-page budget. Generous enough for a real session (a page view,
	// scroll depth, and a click on several blocks) and low enough that nobody inflates
	// their own numbers or somebody else's from one address. Fails open, so a Redis
	// outage loses rate limiting rather than analytics.
	visitorHash := hashIdentifier(ip)
	if !cache.AllowN(r.Context(), "bioevt:"+visitorHash+":"+payload.PageID, 60, 5*time.Minute) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	device, browser, _ := ua.Parse(userAgent)

	// Geo from the edge header when Cloudflare provides it, matching the redirect
	// handler. Not resolved from the IP here: that would put a lookup on a public write
	// path for a field nobody filters on yet.
	country := strings.ToUpper(strings.TrimSpace(r.Header.Get("CF-IPCountry")))
	if len(country) != 2 {
		country = ""
	}

	// Short timeout. A slow insert must not hold a connection open on a public endpoint,
	// and a dropped event is a rounding error whereas a stalled request is a broken page.
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	err := bio.RecordClientEvent(ctx, bio.EventInput{
		PageID:      payload.PageID,
		EventType:   payload.EventType,
		BlockID:     payload.BlockID,
		BlockType:   payload.BlockType,
		VisitorHash: visitorHash,
		SessionID:   payload.SessionID,
		GeoCountry:  country,
		// Passed straight through. nil means unknown, and the recorder range-checks it so a
		// hostile value stores NULL rather than violating the column constraint.
		ABBucket:    payload.ABBucket,
		DeviceType:  device,
		Browser:     browser,
		Referrer:    r.Header.Get("Referer"),
		UTMSource:   r.URL.Query().Get("utm_source"),
		UTMMedium:   r.URL.Query().Get("utm_medium"),
		UTMCampaign: r.URL.Query().Get("utm_campaign"),
	})
	if err != nil && logger != nil {
		// Logged at debug-ish level on purpose: an unknown page id is the expected
		// outcome of a stale tab or a probe, not an incident.
		if !errors.Is(err, bio.ErrNotFound) && !errors.Is(err, bio.ErrEventNotAllowed) {
			logger.Warn("bio event insert failed", zap.Error(err))
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// bioAnalyticsHandler serves the dashboard reads.
func bioAnalyticsHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))

	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/bio/analytics"), "/")
	switch {
	case rest == "overview":
		// One payload for the whole dashboard. Separate endpoints per tile would let the
		// tiles disagree with each other across requests, and a set of percentages that
		// does not add up destroys trust in a dashboard permanently.
		data, err := bio.Breakdown(r.Context(), workspaceID, days)
		if err != nil {
			bioError(w, err, "analytics overview")
			return
		}
		jsonResponse(w, data, 200)

	case strings.HasPrefix(rest, "blocks/"):
		pageID := strings.TrimPrefix(rest, "blocks/")
		if pageID == "" || strings.Contains(pageID, "/") {
			errorResponse(w, "Not found", 404)
			return
		}
		// Workspace scoping lives in the query, so a page id from another tenant returns
		// empty rather than depending on a check here.
		data, err := bio.BlockAnalytics(r.Context(), workspaceID, pageID, days)
		if err != nil {
			bioError(w, err, "analytics blocks")
			return
		}
		jsonResponse(w, data, 200)

	case rest == "ai-usage":
		// What this workspace's AI has cost, from bio_ai_generations.
		//
		// Workspace-scoped and no page id, because the allowance is per workspace and so is
		// the spend. It reports failures and cache hit rate alongside the totals: a failed
		// attempt still cost tokens, and a collapsed cache hit rate is the only signal that
		// the byte-stable prompt prefix has started varying and every call is being billed at
		// full input rate.
		data, err := bio.AIUsage(r.Context(), workspaceID, days)
		if err != nil {
			bioError(w, err, "analytics ai usage")
			return
		}
		jsonResponse(w, data, 200)

	case strings.HasPrefix(rest, "ab-tests/"):
		// Split-test readouts for one page. A separate route rather than a field on the
		// blocks payload, because it is a different question at a different granularity
		// (two variants of one block, with a significance verdict attached) and folding it
		// in would make every stats load pay for a query most pages have no use for.
		pageID := strings.TrimPrefix(rest, "ab-tests/")
		if pageID == "" || strings.Contains(pageID, "/") {
			errorResponse(w, "Not found", 404)
			return
		}
		data, err := bio.ABTestResults(r.Context(), workspaceID, pageID, days)
		if err != nil {
			bioError(w, err, "analytics ab tests")
			return
		}
		jsonResponse(w, data, 200)

	default:
		errorResponse(w, "Not found", 404)
	}
}

// Email capture.
//
//   POST /api/v1/public/bio/email-capture    public: the form on a bio page
//   GET  /api/v1/public/bio/unsubscribe      public: the link in a sent email

// bioEmailCaptureHandler records a subscriber from a public bio page.
//
// The response is the same whether or not the address is new.
// A form that answers differently for a known address is an oracle: anyone could test
// whether a given person subscribes to a given creator, which for plenty of creators is
// information their audience would not want published. So a first-time signup, a repeat
// submission and a resubscribe all return an identical 200.
//
// A rate-limited caller also gets that same 200. Telling a script it has been throttled
// only tells it how fast to go.
func bioEmailCaptureHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if !bio.Enabled() || db.Pool == nil {
		errorResponse(w, "Not available", 404)
		return
	}

	var req struct {
		PageID  string `json:"page_id"`
		BlockID string `json:"block_id"`
		Email   string `json:"email"`
		Name    string `json:"name"`
		// Note: no tags and no workspace. Those are read from the stored page schema, so
		// a caller cannot write arbitrary segments onto real subscribers. See
		// internal/bio/leads.go.
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		errorResponse(w, "Invalid body", 400)
		return
	}

	// Success shape, reused for every non-validation outcome so they are
	// indistinguishable from outside.
	ok := func() {
		jsonResponse(w, map[string]any{"success": true}, 200)
	}

	// A malformed address is reported, because the person typing it needs to know. It
	// reveals nothing about who is subscribed.
	if _, valid := bio.NormalizeEmail(req.Email); !valid {
		errorResponse(w, "Please enter a valid email address.", 400)
		return
	}

	if ua.IsBot(r.UserAgent()) {
		ok()
		return
	}
	// Tight budget: a real person submits a form once. Keyed on the hashed address of the
	// submitter and the page, and fails open so a Redis outage loses throttling rather
	// than signups.
	visitor := hashIdentifier(getClientIP(r))
	if !cache.AllowN(r.Context(), "biolead:"+visitor+":"+req.PageID, 5, 10*time.Minute) {
		ok()
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	res, err := bio.CaptureLead(ctx, bio.LeadInput{
		PageID:  req.PageID,
		BlockID: req.BlockID,
		Email:   req.Email,
		Name:    req.Name,
	})
	if err != nil {
		// An unknown or unpublished page is the expected outcome of a stale tab, not an
		// incident, and the caller learns nothing either way.
		if !errors.Is(err, bio.ErrNotFound) && !errors.Is(err, bio.ErrInvalidEmail) && logger != nil {
			logger.Warn("bio email capture failed", zap.Error(err))
		}
		ok()
		return
	}

	// Recorded as an event too, so the capture block appears in the funnel next to the
	// clicks. Only for a new subscriber: counting a repeat submission would
	// overstate conversions.
	if res.Created {
		_ = bio.RecordClientEvent(ctx, bio.EventInput{
			PageID: req.PageID, EventType: "email_capture",
			BlockID: req.BlockID, BlockType: "email_capture",
			VisitorHash: visitor,
		})
	}
	ok()
}

// bioUnsubscribeHandler opts a subscriber out via the token in their email.
//
// GET, because it is a link clicked from an inbox. That makes it prefetchable by mail
// clients, which is a known and accepted trade for unsubscribe links: the alternative is a
// confirmation page that many people never complete, and an unsubscribe that
// fails is worse than one that occasionally fires early.
//
// Answers the same for a valid token, an unknown token and a second click. An unsubscribe
// page must not confirm whether a token is real, and somebody clicking an old link should
// see "you are unsubscribed" rather than an error.
func bioUnsubscribeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// §20 rate limiting. The token is random and unguessable, so this is not protecting
	// against enumeration succeeding: it is stopping somebody from trying at volume, which
	// is an UPDATE per attempt against a table indexed on the token.
	//
	// Over the budget the page is still rendered, not refused: it answers identically for a
	// valid token, an unknown one and a second click, and a 429 here would be the one
	// response that tells a caller they found something worth rate limiting. The write is
	// what gets skipped.
	overBudget := !cache.AllowN(r.Context(), "biounsub:"+hashIdentifier(getClientIP(r)), 30, 10*time.Minute)
	if bio.Enabled() && db.Pool != nil && !overBudget {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if err := bio.Unsubscribe(ctx, r.URL.Query().Get("token")); err != nil && logger != nil {
			logger.Warn("bio unsubscribe failed", zap.Error(err))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width,initial-scale=1">`+
		`<meta name="robots" content="noindex">`+
		`<title>Unsubscribed</title></head>`+
		`<body style="font-family:system-ui,sans-serif;background:#08080A;color:#F4F4F5;`+
		`display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0">`+
		`<main style="max-width:24rem;padding:1.5rem;text-align:center">`+
		`<h1 style="font-size:1.05rem;margin:0 0 .5rem">You're unsubscribed</h1>`+
		`<p style="font-size:.85rem;line-height:1.5;color:#A1A1AA;margin:0">`+
		`You won't receive any more emails from this sender. `+
		`You can sign up again from their page at any time.</p>`+
		`</main></body></html>`)
}

// Customers.
//
//   GET    /api/v1/bio/customers                list, filter, paginate
//   GET    /api/v1/bio/customers/export         CSV download
//   GET    /api/v1/bio/customers/tags           tags in use, for the filter menu
//   GET    /api/v1/bio/customers/:id            one person
//   PUT    /api/v1/bio/customers/:id/tags       replace tags
//   POST   /api/v1/bio/customers/:id/unsubscribe
//   DELETE /api/v1/bio/customers/:id            erasure request

func bioCustomerFilterFrom(r *http.Request) bio.CustomerFilter {
	q := r.URL.Query()
	f := bio.CustomerFilter{
		Search: q.Get("search"),
		Tag:    q.Get("tag"),
		Cursor: q.Get("cursor"),
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	// Tri-state: absent means both. An absent filter must not mean "subscribed
	// only", or a creator would never see the people who opted out.
	switch q.Get("subscribed") {
	case "true":
		v := true
		f.Subscribed = &v
	case "false":
		v := false
		f.Subscribed = &v
	}
	return f
}

func bioCustomersHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	page, err := bio.ListCustomers(r.Context(), workspaceID, bioCustomerFilterFrom(r))
	if err != nil {
		bioError(w, err, "list customers")
		return
	}
	jsonResponse(w, page, 200)
}

// bioCustomersExportHandler streams the filtered list as CSV.
//
// Streamed with a flush per page rather than buffered, so a workspace with two hundred
// thousand subscribers does not build the whole file in memory before sending a byte.
//
// Content-Disposition names a file with a date, because an export called "download.csv"
// sitting in a downloads folder next to five others is unusable a week later.
func bioCustomersExportHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	filename := "trims-subscribers-" + time.Now().UTC().Format("2006-01-02") + ".csv"
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	// This is personal data. It must never sit in a shared cache.
	w.Header().Set("Cache-Control", "no-store, private")

	cw := csv.NewWriter(w)
	err := bio.ExportCustomersCSV(r.Context(), workspaceID, bioCustomerFilterFrom(r), cw.Write)
	cw.Flush()

	// Headers are already sent by now, so a late failure cannot become a clean error
	// response. Logged instead, and the truncated file is the visible symptom, which is
	// why the write error is checked at all rather than ignored.
	if err == nil {
		err = cw.Error()
	}
	if err != nil && logger != nil {
		logger.Error("bio customer export failed mid-stream", zap.Error(err))
	}
}

// bioCustomerItemHandler handles the per-customer routes.
func bioCustomerItemHandler(w http.ResponseWriter, r *http.Request) {
	workspaceID, _ := bioScope(w, r)
	if workspaceID == "" {
		return
	}
	ctx := r.Context()

	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/bio/customers/"), "/")
	if rest == "" {
		errorResponse(w, "Not found", 404)
		return
	}

	// Collection-level sub-paths share this prefix and are dispatched first.
	switch rest {
	case "export":
		bioCustomersExportHandler(w, r)
		return
	case "tags":
		if r.Method != http.MethodGet {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		tags, err := bio.WorkspaceTags(ctx, workspaceID)
		if err != nil {
			bioError(w, err, "customer tags")
			return
		}
		jsonResponse(w, map[string]any{"tags": tags}, 200)
		return
	}

	parts := strings.Split(rest, "/")
	customerID := parts[0]

	if len(parts) >= 2 {
		switch parts[1] {
		case "tags":
			if r.Method != http.MethodPut {
				errorResponse(w, "Method not allowed", 405)
				return
			}
			var req struct {
				Tags []string `json:"tags"`
			}
			if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
				errorResponse(w, "Invalid JSON body", 400)
				return
			}
			if err := bio.UpdateCustomerTags(ctx, workspaceID, customerID, req.Tags); err != nil {
				bioError(w, err, "update tags")
				return
			}
			jsonResponse(w, map[string]any{"success": true}, 200)
		case "unsubscribe":
			if r.Method != http.MethodPost {
				errorResponse(w, "Method not allowed", 405)
				return
			}
			// Only ever off. Re-subscribing on someone's behalf is not a thing a
			// dashboard may do; see bio.SetSubscribed.
			if err := bio.SetSubscribed(ctx, workspaceID, customerID, false); err != nil {
				bioError(w, err, "unsubscribe customer")
				return
			}
			jsonResponse(w, map[string]any{"success": true}, 200)
		default:
			errorResponse(w, "Not found", 404)
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		c, err := bio.GetCustomer(ctx, workspaceID, customerID)
		if err != nil {
			bioError(w, err, "get customer")
			return
		}
		jsonResponse(w, map[string]any{"customer": c}, 200)

	case http.MethodDelete:
		// Erasure. Orders are anonymised rather than deleted: see bio.DeleteCustomer for
		// why removing a financial record is the wrong reading of a deletion request.
		if err := bio.DeleteCustomer(ctx, workspaceID, customerID); err != nil {
			bioError(w, err, "delete customer")
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// Custom domains.
//
//   POST   /api/v1/bio/pages/:id/custom-domain
//   DELETE /api/v1/bio/pages/:id/custom-domain
//
// Attaching requires a domain the workspace has already verified for short links. There is
// no verification here on purpose: see internal/bio/domains.go for why a second source of
// truth about hostname ownership is the thing to avoid.

func bioCustomDomainHandler(w http.ResponseWriter, r *http.Request, workspaceID, pageID string) {
	ctx := r.Context()

	switch r.Method {
	case http.MethodPost:
		var req struct {
			Domain string `json:"domain"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		domain, err := bio.SetCustomDomain(ctx, workspaceID, pageID, req.Domain)
		if err != nil {
			switch {
			case errors.Is(err, bio.ErrDomainReserved):
				// 400, not 403: it is a bad value, and saying "forbidden" invites the
				// reader to think permissions are the problem.
				errorResponse(w, "That domain belongs to TRIMS and cannot be used for a page.", 400)
			case errors.Is(err, bio.ErrDomainInUse):
				errorResponse(w, err.Error(), 409)
			case errors.Is(err, bio.ErrDomainNotVerified):
				// The actionable message. A domain has to be added and verified under
				// Settings first, which is where the DNS and certificate work happens.
				errorResponse(w,
					"Add and verify that domain under Settings first, then attach it here.", 409)
			default:
				bioError(w, err, "set custom domain")
			}
			return
		}
		jsonResponse(w, map[string]any{"success": true, "domain": domain}, 200)

	case http.MethodDelete:
		if err := bio.RemoveCustomDomain(ctx, workspaceID, pageID); err != nil {
			bioError(w, err, "remove custom domain")
			return
		}
		// The domain itself stays verified and keeps serving short links; only the page's
		// claim on its root is released.
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}
