package app

import (
	"errors"
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/publicapi"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/wsauth"
	"github.com/jackc/pgx/v5"
	qrcode "github.com/skip2/go-qrcode"
)

// The public API (/api/v1) reuses the dashboard handlers. Those read the user
// and workspace from auth.UserIDKey, auth.WorkspaceIDKey and ?workspace=,
// while the public API middleware sets its own keys, so each adapter bridges
// them with publicapi.BridgeAuth first.

func linksAPIHandler(w http.ResponseWriter, r *http.Request) {
	r = publicapi.BridgeAuth(r)
	switch r.Method {
	case http.MethodGet:
		listLinksHandler(w, r)
	case http.MethodPost:
		createLinkHandler(w, r)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

func tagsAPIHandler(w http.ResponseWriter, r *http.Request) {
	r = publicapi.BridgeAuth(r)
	tagsHandler(w, r)
}

func domainsAPIHandler(w http.ResponseWriter, r *http.Request) {
	r = publicapi.BridgeAuth(r)
	// Custom domains are a Pro+ capability, and the internal POST /api/domains
	// route gates on it. The public route enforced only the domains.write
	// scope, so a free-plan token could add a custom domain the dashboard
	// would have refused: same paywall bypass as the customers/track routes.
	// The gate runs after injectAuthCtx so RequireFeature can resolve the user.
	gateFeatureOnWrite(saas.FeatureCustomDomain, http.HandlerFunc(domainsHandler)).ServeHTTP(w, r)
}

func foldersAPIHandler(w http.ResponseWriter, r *http.Request) {
	r = publicapi.BridgeAuth(r)
	foldersHandler(w, r)
}

// Public analytics: bridge the token's workspace/user into the shared summary
// handler. Replaces a stub that pointed at an unregistered /summary route.

func analyticsAPIHandler(w http.ResponseWriter, r *http.Request) {
	r = publicapi.BridgeAuth(r)
	analyticsSummaryHandler(w, r)
}

// Public QR: render a PNG for ?url= directly. qrcode.Encode only encodes the
// string into an image (it does not fetch the URL) so there is no SSRF
// surface. Replaces a broken forward into http.DefaultServeMux (the app runs
// on its own mux, so that forward reached nothing).

func qrAPIHandler(w http.ResponseWriter, r *http.Request) {
	// ?code=<short_code|alias>: render that link's saved QR Studio design
	// through the qr-service (same path as GET /api/qr/{code}). The link must
	// belong to the API key's workspace. Without code: plain PNG of ?url=.
	if code := strings.TrimSpace(r.URL.Query().Get("code")); code != "" {
		if !requireDB(w) {
			return
		}
		if len(code) > maxAliasLength || !aliasRegex.MatchString(code) {
			errorResponse(w, "Link not found", 404)
			return
		}
		link, err := lookupQRLink(r.Context(), code)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				errorResponse(w, "Link not found", 404)
				return
			}
			errorResponse(w, "Database error", 500)
			return
		}
		// The link must be in the key's own workspace (bridged by injectAuthCtx).
		trusted := wsauth.TrustedWorkspace(publicapi.BridgeAuth(r))
		if trusted == "" || link.WorkspaceID != trusted {
			errorResponse(w, "Link not found", 404)
			return
		}
		qrPublicImageHandler(w, r, link)
		return
	}
	target := strings.TrimSpace(r.URL.Query().Get("url"))
	if target == "" {
		errorResponse(w, "url or code parameter required", 400)
		return
	}
	if len(target) > 2048 {
		errorResponse(w, "url is too long", 400)
		return
	}
	png, err := qrcode.Encode(target, qrcode.Medium, 256)
	if err != nil {
		errorResponse(w, "Failed to generate QR code", 500)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	// private: a shared cache would otherwise serve this authenticated,
	// metered response to callers without a key.
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Write(png)
}
