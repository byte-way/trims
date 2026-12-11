package app

import (
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/addelivery"
	"github.com/byte-way/trims/server/internal/auth"
)

// HTTP handlers for ad destinations.
//
// Thin: validation and workspace authorization live here, all persistence and the
// token encryption live in internal/addelivery. The token is accepted on write and
// never returned on read (see addelivery.DestinationView), so these handlers only
// have to make sure a caller can act on the workspace they name.

// GET/POST /api/ad-destinations?workspace=<id>
func adDestinationsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	switch r.Method {
	case http.MethodGet:
		list, err := addelivery.ListDestinations(ctx, workspaceID)
		if err != nil {
			logger.Error("list ad destinations", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"destinations": list}, 200)

	case http.MethodPost:
		var req struct {
			Platform    string `json:"platform"`
			Name        string `json:"name"`
			AccountID   string `json:"account_id"`
			AdAccountID string `json:"ad_account_id"`
			AccessToken string `json:"access_token"`
			TestCode    string `json:"test_code"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		id, err := addelivery.CreateDestination(ctx, addelivery.CreateDestinationInput{
			WorkspaceID: workspaceID,
			Platform:    req.Platform,
			Name:        req.Name,
			AccountID:   req.AccountID,
			AdAccountID: req.AdAccountID,
			AccessToken: req.AccessToken,
			TestCode:    req.TestCode,
		})
		if err != nil {
			// Validation errors are the caller's fault (400); a unique-violation is a
			// duplicate destination (409); anything else is ours (500).
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				errorResponse(w, "A destination for this platform and account already exists", 409)
				return
			}
			if isValidationErr(err) {
				errorResponse(w, err.Error(), 400)
				return
			}
			logger.Error("create ad destination", zap.Error(err))
			errorResponse(w, "Failed to create destination", 500)
			return
		}
		jsonResponse(w, map[string]any{"id": id}, 201)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// PATCH/DELETE /api/ad-destinations/:id?workspace=<id>
func adDestinationItemHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/ad-destinations/"), "/")
	if rest == "" {
		errorResponse(w, "Not found", 404)
		return
	}
	// Sub-resources: /:id/test and /:id/deliveries. Routed here rather than as
	// separate mux entries because Go's mux has no path parameters, so a prefix
	// handler has to split the tail itself.
	if parts := strings.Split(rest, "/"); len(parts) == 2 {
		switch parts[1] {
		case "test":
			adDestinationTestHandler(w, r, parts[0])
			return
		case "deliveries":
			adDestinationDeliveriesHandler(w, r, parts[0])
			return
		default:
			errorResponse(w, "Not found", 404)
			return
		}
	} else if len(parts) > 2 {
		errorResponse(w, "Not found", 404)
		return
	}
	id := rest
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}

	switch r.Method {
	case http.MethodPatch:
		var req struct {
			Name        *string `json:"name"`
			AccountID   *string `json:"account_id"`
			AdAccountID *string `json:"ad_account_id"`
			AccessToken *string `json:"access_token"`
			TestCode    *string `json:"test_code"`
			Enabled     *bool   `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		err := addelivery.UpdateDestination(ctx, workspaceID, id, addelivery.UpdateDestinationInput{
			Name:        req.Name,
			AccountID:   req.AccountID,
			AdAccountID: req.AdAccountID,
			AccessToken: req.AccessToken,
			TestCode:    req.TestCode,
			Enabled:     req.Enabled,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Destination not found", 404)
			return
		}
		if err != nil {
			if isValidationErr(err) {
				errorResponse(w, err.Error(), 400)
				return
			}
			logger.Error("update ad destination", zap.Error(err))
			errorResponse(w, "Failed to update destination", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	case http.MethodDelete:
		err := addelivery.DeleteDestination(ctx, workspaceID, id)
		if errors.Is(err, pgx.ErrNoRows) {
			errorResponse(w, "Destination not found", 404)
			return
		}
		if err != nil {
			logger.Error("delete ad destination", zap.Error(err))
			errorResponse(w, "Failed to delete destination", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// isValidationErr distinguishes a caller-fault error (bad platform, empty field,
// too long) from an internal one, so the handler can return 400 vs 500. These are
// plain errors.New values from the addelivery layer, matched by message prefix
// rather than sentinel because they are all user-input validation.
func isValidationErr(err error) bool {
	if err == nil {
		return false
	}
	m := err.Error()
	for _, s := range []string{"invalid platform", "is required", "too long", "cannot be empty"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// Ad campaign mapping.
//
// GET  /api/ad-campaigns?workspace=<id>: discovered platform campaigns + spend
// PATCH /api/ad-campaigns/:mapId?workspace=: attach one to a TRIMS campaign
//
// This is what replaces matching by campaign name. Name matching still runs as a
// fallback, but it refuses to guess when two campaigns share a name, and anything it
// cannot resolve shows up here as unattributed spend for the user to map explicitly.

// GET /api/ad-campaigns?workspace=<id>
func adCampaignsHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	list, err := addelivery.ListPlatformCampaigns(ctx, workspaceID)
	if err != nil {
		logger.Error("list platform campaigns", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	jsonResponse(w, map[string]any{"campaigns": list}, 200)
}

// PATCH /api/ad-campaigns/:mapId?workspace=<id>
func adCampaignItemHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	mapID := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/ad-campaigns/"), "/")
	if mapID == "" || strings.Contains(mapID, "/") {
		errorResponse(w, "Not found", 404)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	if r.Method != http.MethodPatch {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	var req struct {
		CampaignID string `json:"campaign_id"`
		Ignored    bool   `json:"ignored"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	err := addelivery.MapPlatformCampaign(ctx, workspaceID, mapID, addelivery.MapCampaignInput{
		CampaignID: req.CampaignID,
		Ignored:    req.Ignored,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Ad campaign not found", 404)
		return
	}
	if err != nil {
		if strings.Contains(err.Error(), "not found in this workspace") {
			errorResponse(w, err.Error(), 400)
			return
		}
		logger.Error("map platform campaign", zap.Error(err))
		errorResponse(w, "Failed to update mapping", 500)
		return
	}
	jsonResponse(w, map[string]any{"success": true}, 200)
}

// Capabilities, verification, diagnostics and OAuth.
//
// GET  /api/ad-destinations/platforms: what each platform needs/can do
// POST /api/ad-destinations/:id/test, send a test conversion
// GET  /api/ad-destinations/:id/deliveries, per-event delivery log
// GET  /api/ad-destinations/oauth/start: begin an OAuth connection
// GET  /api/ad-destinations/oauth/callback: finish it

// GET /api/ad-destinations/platforms
//
// Drives the connect form. Unauthenticated data in the sense that it contains no
// workspace information, but still behind auth because it reveals which integrations
// this deployment has configured.
func adPlatformsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	if userID, _ := r.Context().Value(auth.UserIDKey).(string); userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	jsonResponse(w, map[string]any{"platforms": addelivery.PlatformCapabilities()}, 200)
}

// POST /api/ad-destinations/:id/test?workspace=<id>
func adDestinationTestHandler(w http.ResponseWriter, r *http.Request, destID string) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	res, err := addelivery.SendTestEvent(ctx, workspaceID, destID)
	if err != nil {
		errorResponse(w, err.Error(), 404)
		return
	}
	// 200 even when the platform rejected the event: the request succeeded and the
	// verdict is the payload. A non-2xx here would make the frontend treat a
	// legitimate "your pixel id is wrong" answer as a transport failure and hide it.
	jsonResponse(w, map[string]any{"result": res}, 200)
}

// GET /api/ad-destinations/:id/deliveries?workspace=<id>&limit=50
func adDestinationDeliveriesHandler(w http.ResponseWriter, r *http.Request, destID string) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := addelivery.ListDeliveries(ctx, workspaceID, destID, limit)
	if err != nil {
		logger.Error("list ad deliveries", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	jsonResponse(w, map[string]any{"deliveries": list}, 200)
}

// GET /api/ad-destinations/oauth/start?workspace=<id>&destination=<id>&platform=google
//
// Returns the provider consent URL rather than redirecting, so the SPA can open it in
// a popup and keep its own state. The signed state parameter carries the workspace,
// platform and user, and is verified on callback, so a forged callback cannot attach
// an attacker's ad account to someone else's workspace.
func adOAuthStartHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	workspaceID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	destID := strings.TrimSpace(r.URL.Query().Get("destination"))
	platform := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	if workspaceID == "" || destID == "" || platform == "" {
		errorResponse(w, "workspace, destination and platform are required", 400)
		return
	}
	// Editor, not just member: this is a GET, so requireWorkspaceAccess would let
	// a read-only viewer through, and the callback writes this flow's tokens onto
	// the destination (a viewer could swap in their own ad account).
	if !requireWorkspaceRoleAtLeast(w, r, workspaceID, userID, "editor") {
		return
	}
	if ok, reason := addelivery.OAuthConfigured(platform); !ok {
		// 409, not 500: the server is working correctly and has not been given
		// these credentials yet. The reason names what is missing.
		errorResponse(w, reason, 409)
		return
	}
	// The destination id travels in the state so the callback knows which row to
	// attach tokens to. It must be a live destination of this workspace for this
	// platform: otherwise Google tokens could be stored on a Meta destination
	// (and sent to graph.facebook.com), or the popup said "Connected" for a row
	// that did not exist.
	if ok, err := addelivery.DestinationIs(ctx, workspaceID, destID, platform); err != nil {
		logger.Error("oauth start: load destination", zap.Error(err))
		errorResponse(w, "Could not start the connection", 500)
		return
	} else if !ok {
		errorResponse(w, "Destination not found", 404)
		return
	}
	state, err := addelivery.SignState(workspaceID+"|"+destID, platform, userID)
	if err != nil {
		logger.Error("oauth sign state", zap.Error(err))
		errorResponse(w, "Could not start the connection", 500)
		return
	}
	url, err := addelivery.AuthorizeURL(platform, state)
	if err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	jsonResponse(w, map[string]any{"url": url}, 200)
}

// GET /api/ad-destinations/oauth/callback?code=...&state=...
//
// Not behind RequireAuth, so a missing cookie gets the result page instead of a bare
// 401 JSON body. The signed state proves this flow was started by this user for this
// workspace, but not that it is finishing in that user's browser: an attacker could
// start a connection on their own workspace and send the consent link to a victim,
// whose Google Ads or LinkedIn account would then be attached to the attacker's
// destination. So the callback also requires the auth_token cookie (SameSite=Lax,
// which a top-level redirect from the provider carries) to belong to the state's user,
// and that user to still be an editor of the workspace.
func adOAuthCallbackHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// The provider reports user denial as an error parameter, not an HTTP error.
	// This route needs no session, so anyone can send a link to it: show the
	// error code only when it looks like one (OAuth codes are short snake_case),
	// never free text, or the TRIMS page would display attacker-written wording.
	if e := strings.TrimSpace(q.Get("error")); e != "" {
		detail := "The connection was not completed."
		if oauthErrorCodeRe.MatchString(e) {
			detail += " (" + e + ")"
		}
		oauthResultPage(w, false, "Connection cancelled", detail)
		return
	}
	code := strings.TrimSpace(q.Get("code"))
	state := strings.TrimSpace(q.Get("state"))
	if code == "" || state == "" {
		oauthResultPage(w, false, "Connection failed", "The response from the ad platform was incomplete.")
		return
	}

	st, err := addelivery.VerifyStateValues(state)
	if err != nil {
		oauthResultPage(w, false, "Connection failed", err.Error())
		return
	}
	// WorkspaceID carries "<workspace>|<destination>" as packed in the start handler.
	parts := strings.SplitN(st.WorkspaceID, "|", 2)
	if len(parts) != 2 {
		oauthResultPage(w, false, "Connection failed", "The connection request was malformed.")
		return
	}
	workspaceID, destID := parts[0], parts[1]

	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	if uid := auth.PeekUserID(r); st.UserID == "" || uid != st.UserID {
		oauthResultPage(w, false, "Connection failed",
			"This connection was started by a different TRIMS user. Sign in to TRIMS in this browser as that user, then start the connection again.")
		return
	}
	// The role was checked when the flow started; check it again, since the user
	// may have been removed or demoted in the meantime.
	if role, isMember, err := effectiveWorkspaceRole(ctx, workspaceID, st.UserID); err != nil || !isMember ||
		workspaceRoleRank[role] < workspaceRoleRank["editor"] {
		oauthResultPage(w, false, "Connection failed", "You no longer have permission to connect ad accounts in this workspace.")
		return
	}
	tok, err := addelivery.ExchangeCode(ctx, st.Platform, code)
	if err != nil {
		logger.Warn("oauth exchange", zap.String("platform", st.Platform), zap.Error(err))
		oauthResultPage(w, false, "Connection failed", err.Error())
		return
	}
	if err := addelivery.SaveOAuthTokens(ctx, workspaceID, destID, st.Platform, tok); err != nil {
		if errors.Is(err, addelivery.ErrDestinationGone) {
			oauthResultPage(w, false, "Connection failed", "This destination no longer exists. Add it again, then connect.")
			return
		}
		logger.Error("oauth save tokens", zap.Error(err))
		oauthResultPage(w, false, "Connection failed", "Couldn't save the connection. Please try again.")
		return
	}
	oauthResultPage(w, true, "Connected", "You can close this window and return to TRIMS.")
}

// oauthErrorCodeRe matches OAuth error codes such as access_denied.
var oauthErrorCodeRe = regexp.MustCompile(`^[a-z_]{1,40}$`)

// oauthResultPage renders the small self-closing page the OAuth popup lands on.
//
// A page rather than a redirect because the popup has no SPA route of its own, and
// postMessage lets the opener refresh immediately instead of the user wondering
// whether it worked. All interpolated values are escaped: they include provider
// error text, which is attacker-influencable in principle.
func oauthResultPage(w http.ResponseWriter, ok bool, title, detail string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// Never cache a page that reflects a one-time credential exchange.
	w.Header().Set("Cache-Control", "no-store")
	status := "error"
	if ok {
		status = "success"
	}
	body := `<!doctype html><html><head><meta charset="utf-8"><title>` +
		html.EscapeString(title) + `</title><style>
body{font-family:ui-sans-serif,system-ui,-apple-system,sans-serif;background:#0b0b0f;color:#e8e8ea;
display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
.card{max-width:26rem;padding:2rem;text-align:center}
h1{font-size:1.05rem;margin:0 0 .5rem}p{font-size:.85rem;color:#a0a0a8;margin:0;line-height:1.5}
</style></head><body><div class="card"><h1>` + html.EscapeString(title) + `</h1><p>` +
		html.EscapeString(detail) + `</p></div><script>
try{window.opener&&window.opener.postMessage({source:"trims-ad-oauth",status:"` + status + `"},"*");}catch(e){}
` + func() string {
		if ok {
			return `setTimeout(function(){window.close();},1200);`
		}
		return ""
	}() + `
</script></body></html>`
	_, _ = w.Write([]byte(body))
}
