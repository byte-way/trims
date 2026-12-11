package publicapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/auth"
)

// requireWriteScope gates mutating methods behind a .write scope.
//
// The read routes below authenticate with a .read scope via RequireAPIKey, but
// their underlying handlers also serve POST/PATCH/DELETE. Without this, a token
// holding only tags.read could create or modify tags. GET/HEAD/OPTIONS pass
// straight through, and every other method must carry the corresponding .write
// scope; listing the write methods instead would let a method it did not name
// skip the check.
func requireWriteScope(writeScope string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			info, _ := r.Context().Value(TokenInfoKey).(*apitokens.TokenInfo)
			if info == nil || !info.HasScope(writeScope) {
				errorJSON(w, "Insufficient permissions. Required scope: "+writeScope, 403)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// bridgeAuthContext injects the auth.* context keys (and a ?workspace= query
// param) from the API-token context so shared internal handlers, which read
// auth.UserIDKey / auth.WorkspaceIDKey: work under API-key auth too.
func bridgeAuthContext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, BridgeAuth(r))
	})
}

// BridgeAuth gives a request authenticated by RequireAPIKey the same auth
// context a dashboard route gets for an API key: auth.UserIDKey,
// auth.WorkspaceIDKey and auth.AuthMethodKey = api_key. internal/app's /api/v1
// adapters use it too, so the two bridges cannot drift apart.
//
// AuthMethodKey is what sets wsauth.TrustedWorkspace on /api/v1. Without it
// wsauth.Require would authorize whichever workspace a handler named by the key
// creator's membership, instead of holding the key to its own workspace, and
// audit entries would not be marked as made with an API key.
func BridgeAuth(r *http.Request) *http.Request {
	ctx := r.Context()
	if _, ok := ctx.Value(TokenInfoKey).(*apitokens.TokenInfo); !ok {
		return r // not an API-key request: nothing to bridge
	}
	if uid, ok := ctx.Value(UserIDKey).(string); ok && uid != "" {
		ctx = context.WithValue(ctx, auth.UserIDKey, uid)
	}
	ctx = context.WithValue(ctx, auth.AuthMethodKey, auth.AuthMethodAPIKey)
	if wsID, ok := ctx.Value(WorkspaceKey).(string); ok && wsID != "" {
		ctx = context.WithValue(ctx, auth.WorkspaceIDKey, wsID)
		q := r.URL.Query()
		q.Set("workspace", wsID)
		q.Set("workspaceId", wsID)
		r.URL.RawQuery = q.Encode()
	}
	return r.WithContext(ctx)
}

// Router handles all /api/v1/* public API routes. Each route is protected by
// RequireAPIKey with appropriate scopes.
//
// analyticsHandler and qrHandler are supplied by internal/app: the analytics one
// forwards to the real summary handler, and the QR one renders a PNG for a URL.
func Router(mux *http.ServeMux, linksHandler, tagsHandler, domainsHandler, foldersHandler, analyticsHandler, qrHandler http.HandlerFunc) {
	// Links
	mux.Handle("/api/v1/links", WithAPILogging(
		RequireAPIKey("links.read", requireWriteScope("links.write", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.Method {
			case http.MethodGet, http.MethodPost:
				linksHandler(w, r)
			default:
				errorJSON(w, "Method not allowed", http.StatusMethodNotAllowed)
			}
		}))),
	))

	// Tags
	// tagsHandler serves GET (list) and POST (create); the write path is gated.
	mux.Handle("/api/v1/tags", WithAPILogging(
		RequireAPIKey("tags.read", requireWriteScope("tags.write", http.HandlerFunc(tagsHandler))),
	))

	// Domains
	// domainsHandler serves GET, POST and PATCH; mutating methods need the write scope.
	mux.Handle("/api/v1/domains", WithAPILogging(
		RequireAPIKey("domains.read", requireWriteScope("domains.write", http.HandlerFunc(domainsHandler))),
	))

	// Folders
	// foldersHandler serves GET and POST; the write path is gated.
	mux.Handle("/api/v1/folders", WithAPILogging(
		RequireAPIKey("folders.read", requireWriteScope("folders.write", http.HandlerFunc(foldersHandler))),
	))

	// Analytics. bridgeAuthContext injects the workspace and user the shared
	// summary handler reads.
	//
	// Analytics aggregates over the events table and is by far the most expensive
	// read here, so it carries a tighter per-minute ceiling of its own on top of
	// the plan's burst limit. That is the alternative to weighting requests into
	// "API units": the expensive thing is limited directly, and billing stays
	// one-request-is-one-request.
	mux.Handle("/api/v1/analytics", WithAPILogging(
		RequireAPIKeyWithEndpointLimit("analytics.read", "analytics", 10,
			bridgeAuthContext(analyticsHandler)),
	))

	// QR Code (public API)
	// qrHandler renders a PNG for ?url= directly. (It only encodes the string
	// into an image; it does not fetch the URL, so there is no SSRF surface.)
	// PNG encoding is CPU-bound, hence its own ceiling.
	mux.Handle("/api/v1/qr", WithAPILogging(
		RequireAPIKeyWithEndpointLimit("links.read", "qr", 30, http.HandlerFunc(qrHandler)),
	))

	// OpenAPI spec endpoint
	mux.HandleFunc("/api/v1/openapi.json", HandleOpenAPISpec)
}

// RegisterCampaigns exposes campaigns on the public API.
//
// Campaigns were the one dashboard object with no API, which is the first integration
// an enterprise customer builds: creating a campaign per launch from their own tooling,
// and pulling its numbers into a BI tool. The handlers are the dashboard's own, behind
// API-key auth; bridgeAuthContext supplies the workspace and user they read.
//
// Scoped under links.* rather than a new campaigns.* scope on purpose. A campaign is a
// grouping of links, and every key that can manage links can already see them; a new
// scope would lock out every key issued before this existed.
func RegisterCampaigns(mux *http.ServeMux, collection, item http.HandlerFunc) {
	mux.Handle("/api/v1/campaigns", WithAPILogging(
		RequireAPIKey("links.read", requireWriteScope("links.write", bridgeAuthContext(collection))),
	))
	// pinCampaign: the item handlers authorize by the campaign's own workspace,
	// so without it a key reached campaigns in its creator's other workspaces.
	mux.Handle("/api/v1/campaigns/", WithAPILogging(
		RequireAPIKey("links.read", requireWriteScope("links.write", pinCampaign(bridgeAuthContext(item)))),
	))
}

// HandleOpenAPISpec returns the canonical OpenAPI 3.0 specification.
func HandleOpenAPISpec(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		errorJSONDetailed(w, "method_not_allowed", "Only GET and HEAD are supported for the OpenAPI document.", "Request the document with GET or HEAD.", http.StatusMethodNotAllowed)
		return
	}

	paths := buildOpenAPIPaths()
	ensureOpenAPIResponses(paths)
	spec := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			"title":       "Trims API",
			"description": "Trims is the modern link management platform for short links and analytics.",
			"version":     "1.0.0",
			"contact": map[string]string{
				"name":  "Trims Support",
				"email": "support@trims.app",
				"url":   "https://trims.app/docs",
			},
		},
		"servers": []map[string]string{
			{"url": "https://api.trims.app", "description": "Production API"},
		},
		"paths": paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "API key authentication. Use 'Bearer trims_xxx'.",
				},
			},
			"schemas": map[string]any{
				"Error": map[string]any{
					"type":     "object",
					"required": []string{"code", "message", "resolution", "status"},
					"properties": map[string]any{
						"code":       map[string]string{"type": "string"},
						"message":    map[string]string{"type": "string"},
						"resolution": map[string]string{"type": "string"},
						"status":     map[string]string{"type": "integer"},
					},
				},
			},
		},
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_ = json.NewEncoder(w).Encode(spec)
}

// OpenAPI requires every operation to define a responses object. Keeping this
// normalization beside the generated path map prevents a newly added operation
// from publishing a document that parses as JSON but fails OpenAPI validation.
func ensureOpenAPIResponses(paths map[string]any) {
	for _, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOperation := range item {
			switch method {
			case "get", "post", "put", "patch", "delete", "head", "options":
			default:
				continue
			}
			operation, ok := rawOperation.(map[string]any)
			if !ok {
				continue
			}
			if _, exists := operation["responses"]; !exists {
				operation["responses"] = map[string]any{
					"200": map[string]string{"description": "Successful response"},
					"400": map[string]string{"description": "Invalid request"},
					"401": map[string]string{"description": "Authentication required"},
					"403": map[string]string{"description": "Insufficient permissions"},
					"429": map[string]string{"description": "Rate limit exceeded"},
				}
			}
		}
	}
}

func buildOpenAPIPaths() map[string]any {
	return map[string]any{
		"/api/v1/links": map[string]any{
			"get": map[string]any{
				"operationId": "getLinks",
				"summary":     "List links",
				"description": "Retrieve a list of links for the authenticated workspace.",
				"tags":        []string{"Links"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters": []map[string]any{
					{"name": "page", "in": "query", "schema": map[string]string{"type": "integer"}},
					{"name": "limit", "in": "query", "schema": map[string]string{"type": "integer"}},
				},
			},
			"post": map[string]any{
				"operationId": "createLink",
				"summary":     "Create a link",
				"description": "Create a new short link.",
				"tags":        []string{"Links"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
			},
		},
		"/api/v1/campaigns": map[string]any{
			"get": map[string]any{
				"operationId": "listCampaigns",
				"summary":     "List campaigns",
				"description": "List campaigns with link count, human clicks, sales and revenue per currency.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters": []map[string]any{
					{"name": "days", "in": "query", "schema": map[string]any{"type": "string", "enum": []string{"7", "30", "90", "365", "all"}}},
				},
			},
			"post": map[string]any{
				"operationId": "createCampaign",
				"summary":     "Create a campaign",
				"description": "Create a campaign with UTMs, schedule, budget, owner, parent and inactive behaviour.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
			},
		},
		"/api/v1/campaigns/{id}": map[string]any{
			"get": map[string]any{
				"operationId": "getCampaign",
				"summary":     "Get a campaign",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam(), {"name": "days", "in": "query", "schema": map[string]string{"type": "string"}}},
			},
			"patch": map[string]any{
				"operationId": "updateCampaign",
				"summary":     "Update a campaign",
				"description": "UTM changes are applied to member links that still carry the previous value.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam()},
			},
			"delete": map[string]any{
				"operationId": "deleteCampaign",
				"summary":     "Delete a campaign",
				"description": "Links are released, not deleted.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam()},
			},
		},
		"/api/v1/campaigns/{id}/links": map[string]any{
			"get": map[string]any{
				"operationId": "listCampaignLinks",
				"summary":     "List a campaign's links",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters": []map[string]any{
					campaignIDParam(),
					{"name": "page", "in": "query", "schema": map[string]string{"type": "integer"}},
					{"name": "limit", "in": "query", "schema": map[string]string{"type": "integer"}},
					{"name": "q", "in": "query", "schema": map[string]string{"type": "string"}},
				},
			},
			"post": map[string]any{
				"operationId": "attachCampaignLinks",
				"summary":     "Add links to a campaign",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam()},
			},
			"delete": map[string]any{
				"operationId": "detachCampaignLinks",
				"summary":     "Remove links from a campaign",
				"description": "Body: {\"link_ids\": [...]}.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam()},
			},
		},
		"/api/v1/campaigns/{id}/analytics": map[string]any{
			"get": map[string]any{
				"operationId": "getCampaignAnalytics",
				"summary":     "Campaign breakdowns",
				"description": "Countries, devices, referrers, channels and conversions over time.",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam(), {"name": "days", "in": "query", "schema": map[string]string{"type": "string"}}},
			},
		},
		"/api/v1/campaigns/{id}/export": map[string]any{
			"get": map[string]any{
				"operationId": "exportCampaign",
				"summary":     "Export a campaign's links as CSV",
				"tags":        []string{"Campaigns"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters":  []map[string]any{campaignIDParam(), {"name": "days", "in": "query", "schema": map[string]string{"type": "string"}}},
				"responses": map[string]any{
					"200": map[string]any{"description": "CSV file", "content": map[string]any{"text/csv": map[string]any{}}},
				},
			},
		},
		"/api/v1/tags": map[string]any{
			"get": map[string]any{
				"operationId": "getTags",
				"summary":     "List tags",
				"tags":        []string{"Tags"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
			},
		},
		"/api/v1/domains": map[string]any{
			"get": map[string]any{
				"operationId": "getDomains",
				"summary":     "List domains",
				"tags":        []string{"Domains"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
			},
		},
		"/api/v1/analytics": map[string]any{
			"get": map[string]any{
				"operationId": "getAnalytics",
				"summary":     "Get analytics",
				"tags":        []string{"Analytics"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
			},
		},
		"/api/v1/qr": map[string]any{
			"get": map[string]any{
				"operationId": "getQRCode",
				"summary":     "Generate QR code",
				"tags":        []string{"QR Codes"},
				"security":    []map[string]any{{"bearerAuth": []string{}}},
				"parameters": []map[string]any{
					{"name": "url", "in": "query", "required": true, "schema": map[string]string{"type": "string"}},
				},
			},
		},
	}
}

func campaignIDParam() map[string]any {
	return map[string]any{"name": "id", "in": "path", "required": true, "schema": map[string]string{"type": "string", "format": "uuid"}}
}
