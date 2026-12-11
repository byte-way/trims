// Package slackintegration is the TRIMS Slack integration:
//
//   - OAuth install: `/api/integrations/slack/install?workspaceId=...` ->
//     302 to slack.com/oauth/v2/authorize. State is signed and bound to the
//     caller's workspace + a CSRF nonce so callbacks can't be forged.
//
//   - Callback: `/api/integrations/slack/callback?code=...&state=...` ->
//     exchanges the code for an `incoming_webhook` and persists:
//
//   - an `installed_integrations` row (slug=slack, credentials=auth json)
//
//   - a `webhook_configs` row pointing at the incoming webhook URL with
//     `receiver=slack` so events.Dispatch routes Block-Kit-formatted
//     payloads to the team's channel.
//
//   - Slash command: `POST /api/integrations/slack/command` ->
//     `/trims shorten <url>` returns a fresh short link in the channel.
//
// Mirrors the design of `reference/dub/apps/web/app/api/slack/callback/route.ts`
// but ported to the TRIMS Go runtime / Postgres schema.
package slackintegration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/integrations/oauthstate"
	"github.com/byte-way/trims/server/internal/links"
	"github.com/byte-way/trims/server/internal/platformflags"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// IntegrationSlug identifies the Slack integration row.
const IntegrationSlug = "slack"

// Config returns the Slack OAuth configuration. Read each request so dev /
// prod can override via env without a restart-shaped dependency injection.
type config struct {
	clientID     string
	clientSecret string
	redirectURI  string
	signingKey   string // SLACK_SIGNING_SECRET, used by the slash command
	stateSecret  string // signs OAuth state
}

func loadConfig() config {
	c := config{
		clientID:     os.Getenv("SLACK_CLIENT_ID"),
		clientSecret: os.Getenv("SLACK_CLIENT_SECRET"),
		redirectURI:  os.Getenv("SLACK_REDIRECT_URI"),
		signingKey:   os.Getenv("SLACK_SIGNING_SECRET"),
		// Prefers INTEGRATIONS_STATE_SECRET, else a key derived from JWT_SECRET
		// (never JWT_SECRET verbatim). See oauthstate.Secret.
		stateSecret: oauthstate.MustSecret(),
	}
	if c.redirectURI == "" {
		c.redirectURI = strings.TrimRight(os.Getenv("APP_BASE_URL"), "/") + "/api/integrations/slack/callback"
	}
	return c
}

// Scopes requested. Mirrors Dub's set: post messages, run slash command,
// open IMs with users, customise the bot identity, write incoming webhooks.
const slackScopes = "chat:write,commands,im:write,channels:join,chat:write.customize,links:write,users.profile:read,users:read.email,users:read,incoming-webhook"

// OAuth install

// HandleInstall starts the OAuth dance. Requires the caller to be signed in
// and a member of the workspace they're installing for.
func HandleInstall(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" {
		http.Error(w, "Slack integration is not configured (SLACK_CLIENT_ID missing)", http.StatusServiceUnavailable)
		return
	}

	wsID := wsauth.TrustedWorkspace(r)
	if wsID == "" {
		wsID = r.URL.Query().Get("workspaceId")
	}
	if wsID == "" {
		wsID, _ = r.Context().Value(auth.WorkspaceIDKey).(string)
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if wsID == "" || userID == "" {
		http.Error(w, "workspace and authentication required", http.StatusBadRequest)
		return
	}
	// The signed state is trusted by the callback, so membership must be
	// proven here: connecting an integration is an admin action.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	state, err := oauthstate.Issue(cfg.stateSecret, wsID, userID)
	if err != nil {
		http.Error(w, "failed to issue state", http.StatusInternalServerError)
		return
	}

	q := url.Values{}
	q.Set("client_id", cfg.clientID)
	q.Set("scope", slackScopes)
	q.Set("redirect_uri", cfg.redirectURI)
	q.Set("state", state)

	http.Redirect(w, r, "https://slack.com/oauth/v2/authorize?"+q.Encode(), http.StatusFound)
}

// HandleCallback finishes the OAuth dance.
func HandleCallback(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" || cfg.clientSecret == "" {
		http.Error(w, "Slack integration is not configured", http.StatusServiceUnavailable)
		return
	}

	q := r.URL.Query()
	if errCode := q.Get("error"); errCode != "" {
		// User declined or Slack rejected. Bounce back to the integration page.
		http.Redirect(w, r, "/integrations/slack?error="+url.QueryEscape(errCode), http.StatusFound)
		return
	}

	wsID, userID, err := oauthstate.Parse(cfg.stateSecret, q.Get("state"))
	if err != nil {
		http.Error(w, "invalid or expired state: "+err.Error(), http.StatusBadRequest)
		return
	}
	// The state must come back to the browser of the user who started the
	// install, or a victim's Slack could be linked into an attacker's workspace.
	if !oauthstate.SameUser(r, userID) {
		http.Error(w, oauthstate.ErrOtherBrowser.Error(), http.StatusForbidden)
		return
	}

	tokenResp, err := exchangeCode(r.Context(), cfg, q.Get("code"))
	if err != nil {
		zap.L().Error("slack oauth exchange", zap.Error(err))
		http.Error(w, "Slack returned: "+err.Error(), http.StatusBadGateway)
		return
	}
	if tokenResp.IncomingWebhook.URL == "" {
		http.Error(w, "Slack did not return an incoming_webhook URL", http.StatusBadGateway)
		return
	}

	// Persist the install + the routed webhook in a transaction-ish flow.
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	credsJSON, _ := json.Marshal(map[string]any{
		"team":            tokenResp.Team,
		"authedUser":      tokenResp.AuthedUser,
		"botUserId":       tokenResp.BotUserID,
		"appId":           tokenResp.AppID,
		"scope":           tokenResp.Scope,
		"tokenType":       tokenResp.TokenType,
		"accessToken":     tokenResp.AccessToken, // encrypted at rest by integrations.Install
		"incomingWebhook": tokenResp.IncomingWebhook,
	})

	settingsJSON, _ := json.Marshal(map[string]any{
		"channel":   tokenResp.IncomingWebhook.Channel,
		"channelId": tokenResp.IncomingWebhook.ChannelID,
		"team":      tokenResp.Team.Name,
	})

	installation, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            IntegrationSlug,
		Credentials:     credsJSON,
		Settings:        settingsJSON,
		AllowComingSoon: true, // we just shipped this, the seed row may still flag coming_soon
	})
	if err != nil {
		zap.L().Error("slack install: persist installation", zap.Error(err))
		http.Error(w, "failed to record installation", http.StatusInternalServerError)
		return
	}

	// Wire a workspace-level webhook so events.Dispatch fires Slack templates
	// at the team's incoming hook. We use the bot token as the secret so
	// signatures are still computed even though Slack ignores them: receivers
	// who later move to a custom Slack endpoint will benefit.
	if err := upsertSlackWebhook(ctx, wsID, installation.ID, tokenResp.AccessToken,
		tokenResp.IncomingWebhook.URL); err != nil {
		zap.L().Error("slack install: create webhook config", zap.Error(err))
		http.Error(w, "failed to wire workspace webhook", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/integrations/slack?installed=1", http.StatusFound)
}

func upsertSlackWebhook(ctx context.Context, workspaceID, installationID, secret, hookURL string) error {
	// One Slack hook per workspace: drop prior ones for this install id so
	// re-installs don't accumulate orphan rows.
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM webhook_configs WHERE workspace_id = $1 AND receiver = 'slack' AND installation_id = $2`,
		workspaceID, installationID); err != nil {
		return err
	}
	_, err := db.Pool.Exec(ctx, `
		INSERT INTO webhook_configs (
			workspace_id, url, secret, enabled, events,
			receiver, installation_id
		)
		VALUES ($1, $2, $3, TRUE, $4, 'slack', $5)
	`, workspaceID, hookURL, cryptobox.EncryptOrSelf(secret),
		[]string{"link.created", "link.clicked", "lead.created", "sale.created"},
		installationID)
	return err
}

// Slack OAuth response shape

type slackOAuthResponse struct {
	OK              bool              `json:"ok"`
	Error           string            `json:"error"`
	AccessToken     string            `json:"access_token"`
	TokenType       string            `json:"token_type"`
	Scope           string            `json:"scope"`
	BotUserID       string            `json:"bot_user_id"`
	AppID           string            `json:"app_id"`
	Team            slackTeam         `json:"team"`
	AuthedUser      slackAuthedUser   `json:"authed_user"`
	IncomingWebhook slackIncomingHook `json:"incoming_webhook"`
}

type slackTeam struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type slackAuthedUser struct {
	ID string `json:"id"`
}

type slackIncomingHook struct {
	Channel          string `json:"channel"`
	ChannelID        string `json:"channel_id"`
	ConfigurationURL string `json:"configuration_url"`
	URL              string `json:"url"`
}

func exchangeCode(ctx context.Context, cfg config, code string) (*slackOAuthResponse, error) {
	if code == "" {
		return nil, errors.New("missing code")
	}
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", cfg.clientID)
	form.Set("client_secret", cfg.clientSecret)
	form.Set("redirect_uri", cfg.redirectURI)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://slack.com/api/oauth.v2.access",
		bytes.NewBufferString(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var out slackOAuthResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode oauth response: %w", err)
	}
	if !out.OK {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, errors.New("oauth response not ok")
	}
	return &out, nil
}

// Slash command receiver

// HandleSlashCommand parses Slack's slash-command POST and shortens a URL
// using the workspace's API key. Format: `/trims shorten <url>`.
func HandleSlashCommand(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := loadConfig()
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "unable to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// Fail closed. Without SLACK_SIGNING_SECRET nothing is verified, so anyone
	// could POST a guessed team_id and create links in that team's TRIMS
	// workspace.
	if cfg.signingKey == "" {
		http.Error(w, "Slack slash commands are not configured (SLACK_SIGNING_SECRET missing)", http.StatusServiceUnavailable)
		return
	}
	if err := verifySlackSignature(cfg.signingKey, r.Header, body); err != nil {
		http.Error(w, "signature verification failed: "+err.Error(), http.StatusUnauthorized)
		return
	}

	values, err := url.ParseQuery(string(body))
	if err != nil {
		http.Error(w, "invalid form body", http.StatusBadRequest)
		return
	}
	teamID := values.Get("team_id")
	text := strings.TrimSpace(values.Get("text"))

	// Locate the workspace via team_id stored in installed_integrations.credentials
	wsID, err := workspaceForTeam(r.Context(), teamID)
	if err != nil || wsID == "" {
		respondEphemeral(w, ":warning: This Slack workspace is not connected to a TRIMS workspace. Reinstall the app from the Trims marketplace to fix this.")
		return
	}

	args := strings.Fields(text)
	if len(args) == 0 || args[0] == "help" {
		respondEphemeral(w, "*Trims slash commands*\n• `/trims shorten <url>`: create a short link\n• `/trims help`: show this message")
		return
	}

	if args[0] == "shorten" {
		if len(args) < 2 {
			respondEphemeral(w, ":warning: Usage: `/trims shorten <url>`")
			return
		}
		long := strings.TrimSpace(args[1])
		short, err := shortenForWorkspace(r.Context(), wsID, long)
		if err != nil {
			respondEphemeral(w, ":x: Could not create short link: "+err.Error())
			return
		}
		// Escaped, or "<!channel>" inside the URL would ping the whole channel
		// through the app (Slack's escaping rules: & < >).
		respondInChannel(w, fmt.Sprintf("🔗 <%s|%s> → %s", short, short, slackEscaper.Replace(long)))
		return
	}

	respondEphemeral(w, ":warning: Unknown command. Try `/trims help`.")
}

func respondEphemeral(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"response_type": "ephemeral",
		"text":          text,
	})
}

func respondInChannel(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"response_type": "in_channel",
		"text":          text,
	})
}

// Slack signature verification

// verifySlackSignature implements Slack's request-signing scheme:
//
//	signature_basestring = `v0:` + ts + `:` + body
//	expected = "v0=" + hex(hmacsha256(signing_secret, basestring))
//	provided header X-Slack-Signature must equal expected
//
// Requests older than 5 minutes are rejected.
func verifySlackSignature(secret string, headers http.Header, body []byte) error {
	ts := headers.Get("X-Slack-Request-Timestamp")
	sig := headers.Get("X-Slack-Signature")
	if ts == "" || sig == "" {
		return errors.New("missing slack signature headers")
	}
	// Slack's rule is the absolute difference, so a future timestamp is
	// rejected too. A non-numeric value parses as 0 (1970) and is rejected.
	if d := time.Since(time.Unix(parseInt64(ts), 0)); d > 5*time.Minute || d < -5*time.Minute {
		return errors.New("timestamp outside the 5 minute window")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + ts + ":"))
	mac.Write(body)
	expected := "v0=" + hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return errors.New("signature mismatch")
	}
	return nil
}

func parseInt64(s string) int64 {
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}

func workspaceForTeam(ctx context.Context, teamID string) (string, error) {
	if teamID == "" {
		return "", errors.New("missing team_id")
	}
	var wsID string
	err := db.Pool.QueryRow(ctx, `
		SELECT ii.workspace_id::text
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE i.slug = $1
		   AND ii.credentials->'team'->>'id' = $2
		 LIMIT 1
	`, IntegrationSlug, teamID).Scan(&wsID)
	if err != nil {
		return "", err
	}
	return wsID, nil
}

// slackEscaper applies Slack's text escaping, so user input cannot form
// <!channel>-style mentions or links in a message the app posts.
var slackEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// errCreateFailed is what the Slack user sees for an internal failure; the
// cause is logged instead of being echoed into the channel.
var errCreateFailed = errors.New("something went wrong on our side, please try again")

func shortenForWorkspace(ctx context.Context, workspaceID, longURL string) (string, error) {
	if longURL == "" || (!strings.HasPrefix(longURL, "http://") && !strings.HasPrefix(longURL, "https://")) {
		return "", errors.New("invalid URL")
	}
	// The dashboard's create path honours the operator's creation pause and
	// validates and scans every destination. This path stored whatever was typed,
	// so a member of the connected Slack team could publish a phishing or
	// private-network URL under the workspace.
	if platformflags.Get(ctx, platformflags.KeyLinkCreationPaused).Enabled {
		return "", errors.New("link creation is temporarily paused")
	}
	dest, cerr := links.CheckDestination(ctx, longURL)
	if cerr != nil {
		return "", cerr
	}
	longURL = dest
	// S3's version of the same gate, kept alongside S4's when both PRs merged:
	// the operator's pause message and the shared integration destination checks.
	if msg, paused := integrations.CreationPaused(ctx); paused {
		return "", errors.New(msg)
	}
	if err := integrations.CheckDestination(ctx, longURL, true); err != nil {
		return "", err
	}
	// Pick the integration installer's user id so the link has a valid owner.
	var userID string
	if err := db.Pool.QueryRow(ctx, `
		SELECT ii.user_id::text
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE i.slug = $1 AND ii.workspace_id = $2
		 LIMIT 1
	`, IntegrationSlug, workspaceID).Scan(&userID); err != nil {
		zap.L().Error("slack shorten: locate installer", zap.String("workspace", workspaceID), zap.Error(err))
		return "", errCreateFailed
	}
	// Insert a links row directly. We bypass the public createLinkHandler so
	// the slash-command flow doesn't require a user JWT in the request.
	var shortCode string
	err := db.Pool.QueryRow(ctx, `
		INSERT INTO links (user_id, workspace_id, original_url, short_code, alias, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $4, NOW(), NOW())
		RETURNING short_code
	`, userID, workspaceID, longURL, randomShortCode()).Scan(&shortCode)
	if err != nil {
		zap.L().Error("slack shorten: insert link", zap.String("workspace", workspaceID), zap.Error(err))
		return "", errCreateFailed
	}
	base := os.Getenv("APP_BASE_URL")
	if base == "" {
		base = "https://trims.app"
	}
	return strings.TrimRight(base, "/") + "/" + shortCode, nil
}

// randomShortCode returns a 7-character code from crypto/rand, so codes are not
// guessable and two commands in the same instant do not collide.
func randomShortCode() string {
	const alphabet = "abcdefghijkmnopqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	out := make([]byte, 7)
	buf := make([]byte, len(out))
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand does not fail on supported platforms; keep the old
		// clock-based fallback rather than panicking.
		now := time.Now().UnixNano()
		for i := range out {
			out[i] = alphabet[(now>>(i*5))%int64(len(alphabet))]
		}
		return string(out)
	}
	for i := range out {
		out[i] = alphabet[int(buf[i])%len(alphabet)]
	}
	return string(out)
}
