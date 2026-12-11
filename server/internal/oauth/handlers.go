package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// Authorize endpoint: /oauth/authorize

// HandleAuthorize serves /oauth/authorize.
//
//	GET  checks the request and shows a consent page. It never issues a code.
//	POST is that page's form. It issues the code only when the form carries a
//	     valid consent token for this user and these exact parameters.
//
// Only the POST issues a code, so a signed-in admin who opens a crafted link sees
// the consent page instead of granting the named app an API token.
func HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	var p url.Values
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		p = r.URL.Query()
	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			httpjson.Error(w, "invalid form body", 400)
			return
		}
		p = r.PostForm
	default:
		w.Header().Set("Allow", "GET, POST")
		httpjson.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		if r.Method == http.MethodPost {
			httpjson.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, loginURL(r), http.StatusFound)
		return
	}
	// Approving an app is a person's decision in a browser. An API key could
	// otherwise approve a grant for itself and mint a second, separate
	// credential; an operator signed in as the user must not hand out access
	// either (auth.ImpersonationBlocked keeps them off /api/tokens for the same
	// reason).
	if !auth.IsSessionAuth(r.Context()) || auth.ImpersonatorFrom(r.Context()) != "" {
		httpjson.Error(w, "authorizing an app requires your own signed-in browser session", http.StatusForbidden)
		return
	}

	if p.Get("response_type") != "code" || p.Get("client_id") == "" || p.Get("redirect_uri") == "" {
		httpjson.Error(w, "invalid request: client_id, redirect_uri, and response_type=code are required", 400)
		return
	}
	a := authzRequest{
		ClientID:            p.Get("client_id"),
		RedirectURI:         p.Get("redirect_uri"),
		State:               p.Get("state"),
		CodeChallenge:       p.Get("code_challenge"),
		CodeChallengeMethod: p.Get("code_challenge_method"),
		WorkspaceID:         strings.TrimSpace(p.Get("workspace_id")),
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	app, err := loadApp(ctx, a.ClientID)
	if err != nil {
		httpjson.Error(w, "invalid client_id", 400)
		return
	}
	if !app.allowsRedirect(a.RedirectURI) {
		httpjson.Error(w, "redirect_uri not registered", 400)
		return
	}

	// PKCE. Only S256 is accepted: "plain" puts the verifier itself in the
	// authorization URL, which is the thing PKCE exists to keep secret.
	if app.PKCE || a.CodeChallenge != "" {
		if a.CodeChallenge == "" {
			httpjson.Error(w, "PKCE required: code_challenge missing", 400)
			return
		}
		if a.CodeChallengeMethod != "S256" {
			httpjson.Error(w, "code_challenge_method must be S256", 400)
			return
		}
		if !validPKCEValue(a.CodeChallenge) {
			httpjson.Error(w, "invalid code_challenge", 400)
			return
		}
	} else {
		a.CodeChallengeMethod = ""
	}

	scope, err := normalizeScopes(p.Get("scope"), apitokens.ValidScopes)
	if err != nil {
		httpjson.Error(w, err.Error(), 400)
		return
	}
	a.Scope = scope

	if a.WorkspaceID == "" {
		a.WorkspaceID = defaultAdminWorkspace(ctx, userID)
	}
	// The code is exchanged for an API token on this workspace, so granting it
	// is a credential action: admin, same as minting a token in /api/tokens.
	if !wsauth.Require(w, r, a.WorkspaceID, "admin") {
		return
	}

	if r.Method != http.MethodPost {
		renderConsent(ctx, w, userID, app, a)
		return
	}

	if !verifyConsentToken(consentKey(), p.Get("consent_token"), userID, a, time.Now()) {
		httpjson.Error(w, "this approval page has expired or is not valid; start the authorization again", http.StatusForbidden)
		return
	}

	if p.Get("decision") != "allow" {
		// RFC 6749 4.1.2.1: tell the client the user said no.
		v := url.Values{"error": {"access_denied"}}
		if a.State != "" {
			v.Set("state", a.State)
		}
		redirectToClient(w, r, a.RedirectURI, v)
		return
	}

	codeBytes := make([]byte, 32)
	if _, err := rand.Read(codeBytes); err != nil {
		httpjson.Error(w, "failed to generate authorization code", 500)
		return
	}
	code := base64.RawURLEncoding.EncodeToString(codeBytes)
	expiresAt := time.Now().Add(10 * time.Minute)

	// oauth_codes.code holds a hash of the code (see codeHash), so read access
	// to the table does not yield redeemable codes.
	_, err = db.Pool.Exec(ctx, `
		INSERT INTO oauth_codes (client_id, user_id, workspace_id, code, scopes, redirect_uri, code_challenge, code_challenge_method, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7,''), NULLIF($8,''), $9)
	`, a.ClientID, userID, a.WorkspaceID, codeHash(code), a.Scope, a.RedirectURI, a.CodeChallenge, a.CodeChallengeMethod, expiresAt)
	if err != nil {
		zap.L().Error("create oauth code", zap.Error(err))
		httpjson.Error(w, "failed to generate authorization code", 500)
		return
	}

	v := url.Values{"code": {code}}
	if a.State != "" {
		v.Set("state", a.State)
	}
	redirectToClient(w, r, a.RedirectURI, v)
}

// oauthApp is the part of an oauth_apps row the authorize step needs.
type oauthApp struct {
	RedirectURIs []string
	PKCE         bool
	Name         string
	Verified     bool
}

func loadApp(ctx context.Context, clientID string) (*oauthApp, error) {
	var raw json.RawMessage
	app := &oauthApp{}
	err := db.Pool.QueryRow(ctx, `
		SELECT a.redirect_uris, a.pkce, COALESCE(i.name, ''), COALESCE(i.verified, FALSE)
		  FROM oauth_apps a
		  LEFT JOIN integrations i ON i.id::text = a.integration_id
		 WHERE a.client_id = $1`, clientID,
	).Scan(&raw, &app.PKCE, &app.Name, &app.Verified)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &app.RedirectURIs)
	if app.Name == "" {
		app.Name = clientID
	}
	return app, nil
}

// allowsRedirect is an exact match against the registered URIs.
func (a *oauthApp) allowsRedirect(uri string) bool {
	for _, u := range a.RedirectURIs {
		if u == uri {
			return true
		}
	}
	return false
}

// defaultAdminWorkspace picks a workspace the user can grant access to when
// the request names none: owner or admin, newest first, as the dashboard does.
// The old fallback took any membership row, including viewer ones, which then
// failed the admin check below.
func defaultAdminWorkspace(ctx context.Context, userID string) string {
	var wsID string
	_ = db.Pool.QueryRow(ctx, `
		SELECT w.id::text
		  FROM workspaces w
		  LEFT JOIN workspace_members wm ON wm.workspace_id = w.id AND wm.user_id::text = $1
		 WHERE w.deleted_at IS NULL
		   AND (w.owner_id::text = $1 OR wm.role IN ('owner', 'admin'))
		 ORDER BY w.created_at DESC
		 LIMIT 1`, userID).Scan(&wsID)
	return wsID
}

// redirectToClient sends the browser back to the client's registered URI.
func redirectToClient(w http.ResponseWriter, r *http.Request, redirectURI string, params url.Values) {
	location, err := redirectWith(redirectURI, params)
	if err != nil {
		httpjson.Error(w, "redirect_uri is not a valid URL", 400)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, location, http.StatusFound)
}

// consentKey derives the consent-form signing key from JWT_SECRET with its own
// label, the same way internal/auth derives its OAuth-state key, so the session
// signing secret is never used directly for a second purpose.
func consentKey() []byte {
	m := hmac.New(sha256.New, auth.JWTSecret())
	m.Write([]byte("oauth-provider-consent-v1"))
	return m.Sum(nil)
}

// loginURL is the web app's sign-in page, set to come back here afterwards. The
// login page reads ?next= (a same-site path, see web/src/lib/safe-next.ts), and
// the URL is absolute because a relative "/login" would point at the API host.
func loginURL(r *http.Request) string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_URL")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(os.Getenv("BASE_URL")), "/")
	}
	return base + "/login?next=" + url.QueryEscape(r.URL.RequestURI())
}

// RedirectToLogin wraps the authorize route so a browser with no valid session
// is sent to the sign-in page. Without it, auth.RequireAuth answered the
// top-level navigation with a JSON 401 and the handler's own login redirect
// could never run. Requests with an Authorization header, and every POST, go
// straight to next.
func RedirectToLogin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
			r.Header.Get("Authorization") == "" && auth.PeekUserID(r) == "" {
			w.Header().Set("Cache-Control", "no-store")
			http.Redirect(w, r, loginURL(r), http.StatusFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type consentPage struct {
	AppName       string
	Verified      bool
	WorkspaceName string
	Email         string
	Scopes        []string
	RedirectHost  string
	Req           authzRequest
	Token         string
}

// renderConsent shows what the app is asking for and posts the decision back
// to /oauth/authorize. Server-rendered with no script; html/template escapes
// every value, including the app name, which a workspace can choose.
func renderConsent(ctx context.Context, w http.ResponseWriter, userID string, app *oauthApp, a authzRequest) {
	page := consentPage{
		AppName:  app.Name,
		Verified: app.Verified,
		Scopes:   describeScopes(a.Scope),
		Req:      a,
		Token:    consentToken(consentKey(), userID, a, time.Now().Add(consentTTL)),
	}
	if u, err := url.Parse(a.RedirectURI); err == nil {
		page.RedirectHost = u.Host
		if page.RedirectHost == "" {
			page.RedirectHost = u.Scheme + ":"
		}
	}
	_ = db.Pool.QueryRow(ctx, `
		SELECT COALESCE((SELECT name FROM workspaces WHERE id::text = $1), ''),
		       COALESCE((SELECT email FROM users WHERE id::text = $2), '')`,
		a.WorkspaceID, userID).Scan(&page.WorkspaceName, &page.Email)
	if page.WorkspaceName == "" {
		page.WorkspaceName = "your workspace"
	}

	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	// No form-action: browsers apply it to the redirect after the POST, which
	// goes to the client's own origin.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	// same-origin, not no-referrer: no-referrer makes the browser send
	// "Origin: null" on the form POST, which the CSRF middleware rejects.
	h.Set("Referrer-Policy", "same-origin")
	if err := consentTmpl.Execute(w, page); err != nil {
		zap.L().Warn("render oauth consent page", zap.Error(err))
	}
}

// Palette matches the other server-rendered pages (see htmlpages.go).
var consentTmpl = template.Must(template.New("oauthConsent").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Allow {{.AppName}} access</title>
<style>
:root{color-scheme:dark}*{box-sizing:border-box;margin:0;padding:0}
body{min-height:100vh;display:flex;align-items:center;justify-content:center;padding:24px;background:#050507;color:#F4F4F5;font:16px/1.6 ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
main{width:100%;max-width:28rem;padding:32px;background:#0A0A0C;border:1px solid rgba(255,255,255,.09);border-radius:14px}
h1{font-size:1.25rem;line-height:1.3;font-weight:600;margin-bottom:8px}
p{font-size:.9375rem;color:#A1A1AA;margin-bottom:12px}strong{color:#F4F4F5;font-weight:600}
ul{margin:4px 0 16px 20px;font-size:.9375rem}li{margin:2px 0}
.warn{padding:10px 12px;background:rgba(248,113,113,.1);border:1px solid rgba(248,113,113,.25);border-radius:9px;font-size:.8125rem;color:#FCA5A5}
.small{font-size:.8125rem}
.row{display:flex;gap:12px;margin-top:20px}
button{flex:1;padding:11px 16px;font:inherit;font-size:.9375rem;font-weight:500;border-radius:9px;cursor:pointer;border:1px solid rgba(255,255,255,.09);background:#141416;color:#F4F4F5}
button.allow{background:#6366F1;border-color:#6366F1;color:#fff}
button:focus-visible{outline:2px solid #6366F1;outline-offset:3px}
</style></head><body><main>
<h1>Allow {{.AppName}} to access {{.WorkspaceName}}?</h1>
{{if not .Verified}}<p class="warn">TRIMS has not verified this app. Only allow it if you trust it.</p>{{end}}
<p>{{if .Email}}You are signed in as <strong>{{.Email}}</strong>. {{end}}If you allow it, {{.AppName}} gets an API token for <strong>{{.WorkspaceName}}</strong> that can:</p>
<ul>{{range .Scopes}}<li>{{.}}</li>{{end}}</ul>
<p class="small">You will then be sent to {{.RedirectHost}}. You can revoke the token at any time from your API tokens page.</p>
<form method="post" action="/oauth/authorize">
<input type="hidden" name="response_type" value="code">
<input type="hidden" name="client_id" value="{{.Req.ClientID}}">
<input type="hidden" name="redirect_uri" value="{{.Req.RedirectURI}}">
<input type="hidden" name="scope" value="{{.Req.Scope}}">
<input type="hidden" name="state" value="{{.Req.State}}">
<input type="hidden" name="code_challenge" value="{{.Req.CodeChallenge}}">
<input type="hidden" name="code_challenge_method" value="{{.Req.CodeChallengeMethod}}">
<input type="hidden" name="workspace_id" value="{{.Req.WorkspaceID}}">
<input type="hidden" name="consent_token" value="{{.Token}}">
<div class="row">
<button type="submit" name="decision" value="deny">Cancel</button>
<button type="submit" name="decision" value="allow" class="allow">Allow access</button>
</div>
</form>
</main></body></html>`))

// Token endpoint: POST /oauth/token

type TokenRequest struct {
	GrantType    string `json:"grant_type"`
	Code         string `json:"code"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RedirectURI  string `json:"redirect_uri"`
	CodeVerifier string `json:"code_verifier"`
}

func HandleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpjson.Error(w, "method not allowed", 405)
		return
	}

	var req TokenRequest
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/x-www-form-urlencoded") {
		// Body only (RFC 6749 4.1.3). FormValue also read the URL query, so a
		// client_secret or code sent in the URL was accepted, and URLs end up in
		// proxy and access logs.
		_ = r.ParseForm()
		req = TokenRequest{
			GrantType:    r.PostFormValue("grant_type"),
			Code:         r.PostFormValue("code"),
			ClientID:     r.PostFormValue("client_id"),
			ClientSecret: r.PostFormValue("client_secret"),
			RedirectURI:  r.PostFormValue("redirect_uri"),
			CodeVerifier: r.PostFormValue("code_verifier"),
		}
	} else {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			httpjson.Error(w, "invalid request body", 400)
			return
		}
	}

	if req.GrantType != "authorization_code" {
		httpjson.Error(w, "unsupported grant_type", 400)
		return
	}
	if req.Code == "" || req.ClientID == "" {
		httpjson.Error(w, "code and client_id required", 400)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	// Validate client credentials
	var hashedSecret string
	var pkce bool
	err := db.Pool.QueryRow(ctx,
		`SELECT hashed_client_secret, pkce FROM oauth_apps WHERE client_id = $1`, req.ClientID,
	).Scan(&hashedSecret, &pkce)
	if err != nil {
		httpjson.Error(w, "invalid client_id", 401)
		return
	}

	// Verify client secret (unless PKCE). Constant time: the old != on the hex
	// strings returned earlier the sooner the first byte differed.
	if !pkce {
		hash := sha256.Sum256([]byte(req.ClientSecret))
		if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(hash[:])), []byte(hashedSecret)) != 1 {
			httpjson.Error(w, "invalid client_secret", 401)
			return
		}
	}

	// Exchange code. One DELETE ... RETURNING claims the code, so of two
	// parallel requests with the same code only one gets the row. The old
	// SELECT-then-DELETE let both read it before either deleted it, and both
	// got a token. The code is spent even if a check below fails, so a wrong
	// PKCE verifier cannot be retried against the same code.
	var userID, wsID, scopes, redirectURI string
	var codeChallenge, codeChallengeMethod *string
	var expiresAt time.Time
	err = db.Pool.QueryRow(ctx, `
		DELETE FROM oauth_codes WHERE code = $1 AND client_id = $2
		RETURNING user_id, workspace_id, COALESCE(scopes,''), redirect_uri, code_challenge, code_challenge_method, expires_at
	`, codeHash(req.Code), req.ClientID).Scan(&userID, &wsID, &scopes, &redirectURI, &codeChallenge, &codeChallengeMethod, &expiresAt)
	if err != nil {
		httpjson.Error(w, "invalid or expired authorization code", 400)
		return
	}

	if time.Now().After(expiresAt) {
		httpjson.Error(w, "authorization code expired", 400)
		return
	}

	if redirectURI != req.RedirectURI {
		httpjson.Error(w, "redirect_uri mismatch", 400)
		return
	}

	// PKCE verification. Checked whenever the code was issued with a challenge
	// (RFC 7636 4.6), not only for apps flagged pkce, and a pkce app's code must
	// have one: for those apps the challenge is the only client check.
	challenge := ""
	if codeChallenge != nil {
		challenge = *codeChallenge
	}
	if pkce && challenge == "" {
		httpjson.Error(w, "PKCE verification failed", 400)
		return
	}
	if challenge != "" {
		if codeChallengeMethod == nil || *codeChallengeMethod != "S256" ||
			!validPKCEValue(req.CodeVerifier) || !pkceS256Matches(req.CodeVerifier, challenge) {
			httpjson.Error(w, "PKCE verification failed", 400)
			return
		}
	}

	// Codes are only issued with checked scopes now; check again so a code
	// stored by older code (for example with "*") never becomes a token.
	scopes, err = normalizeScopes(scopes, apitokens.ValidScopes)
	if err != nil {
		httpjson.Error(w, "invalid scope on authorization code", 400)
		return
	}

	// Create a scoped API token for the integration
	rawBytes := make([]byte, 32)
	_, _ = rand.Read(rawBytes)
	rawKey := "trims_" + hex.EncodeToString(rawBytes)
	partialKey := rawKey[len(rawKey)-8:]
	hash := sha256.Sum256([]byte(rawKey))
	hashedKey := hex.EncodeToString(hash[:])

	// scopes is never blank here (normalizeScopes refuses that), and it is
	// passed as is: no insert relies on the column's '*' default.
	var tokenID string
	err = db.Pool.QueryRow(ctx, `
		INSERT INTO api_tokens (workspace_id, user_id, name, hashed_key, partial_key, scopes)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING id
	`, wsID, userID, fmt.Sprintf("OAuth: %s", req.ClientID), hashedKey, partialKey, scopes).Scan(&tokenID)
	if err != nil {
		zap.L().Error("create oauth access token", zap.Error(err))
		httpjson.Error(w, "failed to create access token", 500)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"access_token": rawKey,
		"token_type":   "Bearer",
		"scope":        scopes,
		"workspace_id": wsID,
	})
}

// Integration management

type Integration struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description *string   `json:"description"`
	Developer   string    `json:"developer"`
	Website     string    `json:"website"`
	Logo        *string   `json:"logo"`
	Category    *string   `json:"category"`
	Verified    bool      `json:"verified"`
	ComingSoon  bool      `json:"comingSoon"`
	InstallURL  *string   `json:"installUrl"`
	GuideURL    *string   `json:"guideUrl"`
	CreatedAt   time.Time `json:"createdAt"`
}

func HandleListIntegrations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpjson.Error(w, "method not allowed", 405)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	category := r.URL.Query().Get("category")
	wsID := extractWorkspaceID(r)
	// The marketplace is public, so a non-member naming a workspace
	// gets the global list only instead of that workspace's private apps.
	if wsID != "" && wsID != wsauth.TrustedWorkspace(r) {
		uid, _ := r.Context().Value(auth.UserIDKey).(string)
		if _, ok, _ := wsauth.Role(ctx, wsID, uid); !ok {
			wsID = ""
		}
	}

	// Show global (workspace_id is null) integrations plus any owned by the
	// caller's workspace. Global rows are seeded by migrations and form the
	// public marketplace; workspace-owned rows are user-published apps.
	query := `
		SELECT id, name, slug, description, developer, website, logo, category,
		       verified, coming_soon, install_url, guide_url, created_at
		FROM integrations
		WHERE (workspace_id IS NULL`
	args := []any{}
	if wsID != "" {
		query += ` OR workspace_id = $1`
		args = append(args, wsID)
	}
	query += `)`
	if category != "" {
		query += fmt.Sprintf(` AND category = $%d`, len(args)+1)
		args = append(args, category)
	}
	query += ` ORDER BY verified DESC, coming_soon ASC, name ASC`

	rows, err := db.Pool.Query(ctx, query, args...)
	if err != nil {
		httpjson.Error(w, "query failed", 500)
		return
	}
	defer rows.Close()

	var integrations []Integration
	for rows.Next() {
		var i Integration
		if err := rows.Scan(&i.ID, &i.Name, &i.Slug, &i.Description, &i.Developer, &i.Website,
			&i.Logo, &i.Category, &i.Verified, &i.ComingSoon, &i.InstallURL, &i.GuideURL, &i.CreatedAt); err == nil {
			integrations = append(integrations, i)
		}
	}
	if integrations == nil {
		integrations = []Integration{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"integrations": integrations})
}

// extractWorkspaceID prefers the API key's workspace; any other value is an
// unverified claim.
func extractWorkspaceID(r *http.Request) string {
	if v := wsauth.TrustedWorkspace(r); v != "" {
		return v
	}
	if v := r.URL.Query().Get("workspaceId"); v != "" {
		return v
	}
	v, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	return v
}
