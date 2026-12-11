package addelivery

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
)

// OAuth for ad platforms that do not issue pasteable tokens.
//
// Meta and TikTok let a business generate a long-lived token in its own ads UI, which
// is why they work today with nothing but a paste. Google Ads and LinkedIn do not:
// the only durable credential is a refresh token obtained through a redirect flow,
// and it has to be exchanged for a short-lived access token before every use.
//
// What is ours vs what is theirs. This file is entirely ours and complete. What is
// not ours:
//
//   * Google: a developer token, which Google approves per-application (not
//     per-customer), plus an OAuth client. Until both are set in the server
//     environment, Google destinations refuse to send with a clear reason rather than
//     failing obscurely at the API boundary.
//   * LinkedIn: an app with r_ads_conversions / w_conversions, granted on review.
//
// Both are surfaced through Capability.RequiresExternalApproval and checked by
// OAuthConfigured, so the product can say "built, waiting on approval"
// instead of showing a form that cannot succeed.
//
// Security model.
//   * The state parameter is HMAC-signed with the server's own key and carries the
//     workspace, platform and an expiry. It is verified on callback, so a forged or
//     replayed callback cannot attach someone else's ad account to a workspace. This
//     is CSRF protection for the connect flow, and it is stateless: no server-side
//     session to lose across a restart or a second instance.
//   * Refresh tokens are encrypted at rest via cryptobox before they touch a column.
//   * Neither token is ever logged, returned by an API read, or written to the
//     delivery-response column.

// OAuthServerConfig is the per-deployment credential set, loaded from the
// environment at startup. These belong to TRIMS, not to a customer.
type OAuthServerConfig struct {
	GoogleClientID     string
	GoogleClientSecret string
	// GoogleDeveloperToken is the credential Google must approve. Without it the
	// Google Ads API rejects every request regardless of how valid the OAuth token
	// is, so its absence is checked up front and reported as a configuration state
	// rather than a delivery failure.
	GoogleDeveloperToken string

	LinkedInClientID     string
	LinkedInClientSecret string

	// RedirectBaseURL is the public origin OAuth callbacks return to. Must match the
	// redirect URI registered with each provider exactly.
	RedirectBaseURL string
	// StateSecret signs the state parameter.
	StateSecret []byte
}

var (
	oauthCfgMu sync.RWMutex
	oauthCfg   OAuthServerConfig
)

// ConfigureOAuth installs the server's OAuth credentials. Called once at startup.
func ConfigureOAuth(c OAuthServerConfig) {
	oauthCfgMu.Lock()
	oauthCfg = c
	oauthCfgMu.Unlock()
}

func oauthConfig() OAuthServerConfig {
	oauthCfgMu.RLock()
	defer oauthCfgMu.RUnlock()
	return oauthCfg
}

// OAuthConfigured reports whether a platform's OAuth flow can run on this
// deployment, and if not, what is missing.
//
// The reason string is shown to the user. It names the missing environment variable
// because the person who sees it is usually the operator, and "not configured" with
// no detail is the least useful error message available.
func OAuthConfigured(platform string) (bool, string) {
	c := oauthConfig()
	if strings.TrimSpace(c.RedirectBaseURL) == "" {
		return false, "server is missing AD_OAUTH_REDIRECT_BASE_URL"
	}
	if len(c.StateSecret) == 0 {
		return false, "server is missing a signing key for the OAuth state parameter"
	}
	switch platform {
	case PlatformGoogle:
		var missing []string
		if strings.TrimSpace(c.GoogleClientID) == "" {
			missing = append(missing, "GOOGLE_ADS_CLIENT_ID")
		}
		if strings.TrimSpace(c.GoogleClientSecret) == "" {
			missing = append(missing, "GOOGLE_ADS_CLIENT_SECRET")
		}
		if strings.TrimSpace(c.GoogleDeveloperToken) == "" {
			// Called out separately because this is the one that needs Google's
			// approval rather than just a copy-paste from a console.
			missing = append(missing, "GOOGLE_ADS_DEVELOPER_TOKEN (requires approval from Google)")
		}
		if len(missing) > 0 {
			return false, "server is missing " + strings.Join(missing, ", ")
		}
		return true, ""
	case PlatformLinkedIn:
		var missing []string
		if strings.TrimSpace(c.LinkedInClientID) == "" {
			missing = append(missing, "LINKEDIN_CLIENT_ID")
		}
		if strings.TrimSpace(c.LinkedInClientSecret) == "" {
			missing = append(missing, "LINKEDIN_CLIENT_SECRET")
		}
		if len(missing) > 0 {
			return false, "server is missing " + strings.Join(missing, ", ")
		}
		return true, ""
	}
	return false, "platform does not use OAuth"
}

// GoogleDeveloperToken returns the configured developer token.
func GoogleDeveloperToken() string {
	return strings.TrimSpace(oauthConfig().GoogleDeveloperToken)
}

// State signing

// oauthState is what the state parameter carries, signed.
type oauthState struct {
	WorkspaceID string `json:"w"`
	Platform    string `json:"p"`
	UserID      string `json:"u"`
	ExpiresAt   int64  `json:"e"`
	Nonce       string `json:"n"`
}

// SignState encodes and signs the OAuth state parameter.
//
// Stateless on purpose: a server-side pending-connection table would have to survive
// a restart and be shared between instances, and would need its own expiry sweep. An
// HMAC over the payload gives the same guarantee (only we could have produced this)
// with none of that.
func SignState(workspaceID, platform, userID string) (string, error) {
	c := oauthConfig()
	if len(c.StateSecret) == 0 {
		return "", errors.New("oauth state secret not configured")
	}
	nonce := make([]byte, 8)
	if _, err := io.ReadFull(randReader(), nonce); err != nil {
		return "", err
	}
	st := oauthState{
		WorkspaceID: workspaceID,
		Platform:    platform,
		UserID:      userID,
		// Short window: this only has to survive a user clicking through a consent
		// screen. A long-lived state token is a replay window for no benefit.
		ExpiresAt: time.Now().Add(15 * time.Minute).Unix(),
		Nonce:     hex.EncodeToString(nonce),
	}
	body, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, c.StateSecret)
	mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return payload + "." + sig, nil
}

// StateValues is the exported view of a verified state parameter, for the HTTP layer.
type StateValues struct {
	WorkspaceID string
	Platform    string
	UserID      string
}

// VerifyStateValues verifies a state parameter and returns its carried values.
func VerifyStateValues(raw string) (StateValues, error) {
	st, err := verifyState(raw)
	if err != nil {
		return StateValues{}, err
	}
	return StateValues{WorkspaceID: st.WorkspaceID, Platform: st.Platform, UserID: st.UserID}, nil
}

// verifyState checks the signature and expiry, returning the carried values.
func verifyState(raw string) (oauthState, error) {
	var zero oauthState
	c := oauthConfig()
	if len(c.StateSecret) == 0 {
		return zero, errors.New("oauth state secret not configured")
	}
	parts := strings.SplitN(strings.TrimSpace(raw), ".", 2)
	if len(parts) != 2 {
		return zero, errors.New("malformed state")
	}
	mac := hmac.New(sha256.New, c.StateSecret)
	mac.Write([]byte(parts[0]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	// Constant-time compare: a byte-by-byte comparison here would leak the expected
	// signature through timing.
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return zero, errors.New("state signature mismatch")
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, errors.New("malformed state payload")
	}
	var st oauthState
	if err := json.Unmarshal(body, &st); err != nil {
		return zero, errors.New("malformed state payload")
	}
	if time.Now().Unix() > st.ExpiresAt {
		return zero, errors.New("state expired, please start the connection again")
	}
	if st.WorkspaceID == "" || st.Platform == "" {
		return zero, errors.New("incomplete state")
	}
	return st, nil
}

// Authorization URLs

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	// The Google Ads API scope. Covers both conversion upload and reporting (spend),
	// so one grant serves delivery and ROI.
	googleAdsScope = "https://www.googleapis.com/auth/adwords"

	linkedInAuthURL  = "https://www.linkedin.com/oauth/v2/authorization"
	linkedInTokenURL = "https://www.linkedin.com/oauth/v2/accessToken"
	// Conversions API write + ads reporting read. Both require LinkedIn's approval.
	linkedInScopes = "r_ads_conversions w_conversions r_ads_reporting"
)

// AuthorizeURL builds the provider consent URL for a platform.
func AuthorizeURL(platform, state string) (string, error) {
	c := oauthConfig()
	if ok, reason := OAuthConfigured(platform); !ok {
		return "", errors.New(reason)
	}
	redirect := strings.TrimRight(c.RedirectBaseURL, "/") + "/api/ad-destinations/oauth/callback"

	switch platform {
	case PlatformGoogle:
		q := url.Values{}
		q.Set("client_id", c.GoogleClientID)
		q.Set("redirect_uri", redirect)
		q.Set("response_type", "code")
		q.Set("scope", googleAdsScope)
		// offline + consent is what guarantees a refresh token comes back. Without
		// access_type=offline Google returns only an access token, and the connection
		// dies an hour later; without prompt=consent a user who has already
		// authorised once gets no refresh token on reconnect.
		q.Set("access_type", "offline")
		q.Set("prompt", "consent")
		q.Set("include_granted_scopes", "true")
		q.Set("state", state)
		return googleAuthURL + "?" + q.Encode(), nil

	case PlatformLinkedIn:
		q := url.Values{}
		q.Set("response_type", "code")
		q.Set("client_id", c.LinkedInClientID)
		q.Set("redirect_uri", redirect)
		q.Set("scope", linkedInScopes)
		q.Set("state", state)
		return linkedInAuthURL + "?" + q.Encode(), nil
	}
	return "", fmt.Errorf("platform %s does not use OAuth", platform)
}

// Token exchange and refresh

var oauthClient = &http.Client{Timeout: 20 * time.Second}

// tokenResponse is the common shape of both providers' token endpoints.
type tokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	ExpiresIn        int64  `json:"expires_in"`
	Scope            string `json:"scope"`
	TokenType        string `json:"token_type"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

// ExchangeCode swaps an authorization code for tokens.
func ExchangeCode(ctx context.Context, platform, code string) (tokenResponse, error) {
	c := oauthConfig()
	var zero tokenResponse
	if ok, reason := OAuthConfigured(platform); !ok {
		return zero, errors.New(reason)
	}
	redirect := strings.TrimRight(c.RedirectBaseURL, "/") + "/api/ad-destinations/oauth/callback"

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirect)

	var endpoint string
	switch platform {
	case PlatformGoogle:
		endpoint = googleTokenURL
		form.Set("client_id", c.GoogleClientID)
		form.Set("client_secret", c.GoogleClientSecret)
	case PlatformLinkedIn:
		endpoint = linkedInTokenURL
		form.Set("client_id", c.LinkedInClientID)
		form.Set("client_secret", c.LinkedInClientSecret)
	default:
		return zero, fmt.Errorf("platform %s does not use OAuth", platform)
	}
	return postToken(ctx, endpoint, form)
}

// RefreshAccessToken renews an expired access token from a stored refresh token, and
// persists the new value so concurrent workers do not each refresh separately.
func RefreshAccessToken(ctx context.Context, dest *Destination) error {
	if dest == nil {
		return errors.New("nil destination")
	}
	if dest.RefreshToken == "" {
		return Permanent(errors.New("no refresh token; reconnect this destination"))
	}
	c := oauthConfig()
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", dest.RefreshToken)

	var endpoint string
	switch dest.Platform {
	case PlatformGoogle:
		endpoint = googleTokenURL
		form.Set("client_id", c.GoogleClientID)
		form.Set("client_secret", c.GoogleClientSecret)
	case PlatformLinkedIn:
		endpoint = linkedInTokenURL
		form.Set("client_id", c.LinkedInClientID)
		form.Set("client_secret", c.LinkedInClientSecret)
	default:
		return nil // token-auth platform; nothing to refresh
	}

	tok, err := postToken(ctx, endpoint, form)
	if err != nil {
		return err
	}
	if tok.AccessToken == "" {
		return Permanent(errors.New("refresh returned no access token; reconnect this destination"))
	}

	expires := time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	if tok.ExpiresIn <= 0 {
		// Provider omitted expires_in. Assume the common one hour rather than
		// treating the token as permanent, so a stale token is refreshed instead of
		// failing every delivery.
		expires = time.Now().Add(time.Hour)
	}
	dest.AccessToken = tok.AccessToken
	dest.TokenExpiresAt = &expires

	// Persist so the next worker tick reuses this token instead of refreshing again.
	// A rotated refresh token (Google sometimes issues one) is stored too, otherwise
	// the old one would eventually stop working.
	if db.Pool != nil {
		if tok.RefreshToken != "" && tok.RefreshToken != dest.RefreshToken {
			dest.RefreshToken = tok.RefreshToken
			_, _ = db.Pool.Exec(ctx,
				`UPDATE ad_destinations SET access_token=$2, refresh_token=$3, token_expires_at=$4, updated_at=NOW() WHERE id=$1::uuid`,
				dest.ID, cryptobox.EncryptOrSelf(tok.AccessToken), cryptobox.EncryptOrSelf(tok.RefreshToken), expires)
		} else {
			_, _ = db.Pool.Exec(ctx,
				`UPDATE ad_destinations SET access_token=$2, token_expires_at=$3, updated_at=NOW() WHERE id=$1::uuid`,
				dest.ID, cryptobox.EncryptOrSelf(tok.AccessToken), expires)
		}
	}
	return nil
}

// postToken performs a token-endpoint request and classifies the outcome.
func postToken(ctx context.Context, endpoint string, form url.Values) (tokenResponse, error) {
	var out tokenResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := oauthClient.Do(req)
	if err != nil {
		return out, fmt.Errorf("oauth token request: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("oauth token response unparseable (http %d)", resp.StatusCode)
	}
	if out.Error != "" {
		msg := out.Error
		if out.ErrorDescription != "" {
			msg += ": " + out.ErrorDescription
		}
		// invalid_grant means the refresh token has been revoked or expired. That
		// will never self-heal, so mark it permanent and let the UI ask for a
		// reconnect rather than retrying forever.
		if out.Error == "invalid_grant" || out.Error == "invalid_client" {
			return out, Permanent(errors.New("oauth: " + msg + ", reconnect this destination"))
		}
		return out, errors.New("oauth: " + msg)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if resp.StatusCode >= 500 || resp.StatusCode == 429 {
			return out, fmt.Errorf("oauth token endpoint http %d", resp.StatusCode)
		}
		return out, Permanent(fmt.Errorf("oauth token endpoint http %d", resp.StatusCode))
	}
	return out, nil
}

// DestinationIs reports whether destID is a live destination of workspaceID
// for platform. The OAuth start checks it before signing a state for it.
func DestinationIs(ctx context.Context, workspaceID, destID, platform string) (bool, error) {
	if db.Pool == nil {
		return false, errors.New("database unavailable")
	}
	var ok bool
	err := db.Pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM ad_destinations
		               WHERE id::text = $1 AND workspace_id::text = $2 AND platform = $3 AND deleted_at IS NULL)`,
		destID, workspaceID, platform).Scan(&ok)
	return ok, err
}

// ErrDestinationGone is returned when the destination an OAuth flow was started
// for no longer exists (or no longer has that platform) when the tokens arrive.
var ErrDestinationGone = errors.New("destination not found")

// SaveOAuthTokens stores the result of a successful authorization on a destination.
// Both tokens are encrypted before write. The platform must match the
// destination's, and a missing row is an error rather than a silent success.
func SaveOAuthTokens(ctx context.Context, workspaceID, destID, platform string, tok tokenResponse) error {
	if db.Pool == nil {
		return errors.New("database unavailable")
	}
	var expires any
	if tok.ExpiresIn > 0 {
		expires = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	}
	var refresh any
	if tok.RefreshToken != "" {
		refresh = cryptobox.EncryptOrSelf(tok.RefreshToken)
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE ad_destinations
		   SET access_token = $3,
		       refresh_token = COALESCE($4, refresh_token),
		       token_expires_at = $5,
		       oauth_scopes = NULLIF($6,''),
		       updated_at = NOW()
		 WHERE id = $1::uuid AND workspace_id = $2::uuid AND platform = $7 AND deleted_at IS NULL
	`, destID, workspaceID, cryptobox.EncryptOrSelf(tok.AccessToken), refresh, expires, tok.Scope, platform)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrDestinationGone
	}
	return nil
}

// randReader is indirected so the state nonce source is explicit and swappable in a
// test without reaching into crypto/rand globally.
func randReader() io.Reader { return cryptoRand{} }

type cryptoRand struct{}

func (cryptoRand) Read(p []byte) (int, error) { return rand.Read(p) }
