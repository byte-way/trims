// Package hubspotintegration implements the TRIMS HubSpot integration:
//
//   - GET    /api/integrations/hubspot/install: start OAuth (302).
//   - GET    /api/integrations/hubspot/callback: finish OAuth, persist creds.
//   - POST   /api/integrations/hubspot/webhook: receive signed events
//     (`X-HubSpot-Signature-v3` with a five-minute timestamp window).
//
// Mirrors `reference/dub/apps/web/lib/integrations/hubspot/oauth.ts` and
// `reference/dub/apps/web/app/(ee)/api/hubspot/{callback,webhook}/route.ts`.
package hubspotintegration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/conversions"
	"github.com/byte-way/trims/server/internal/cryptobox"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/integrations/oauthstate"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// IntegrationSlug uniquely identifies the HubSpot integration row.
const IntegrationSlug = "hubspot"

const hubspotScopes = "oauth crm.objects.contacts.read crm.objects.contacts.write crm.objects.deals.read crm.schemas.contacts.write"

type config struct {
	clientID     string
	clientSecret string
	redirectURI  string
	stateSecret  string
}

func loadConfig() config {
	c := config{
		clientID:     os.Getenv("HUBSPOT_CLIENT_ID"),
		clientSecret: os.Getenv("HUBSPOT_CLIENT_SECRET"),
		redirectURI:  os.Getenv("HUBSPOT_REDIRECT_URI"),
		// Prefers INTEGRATIONS_STATE_SECRET, else a key derived from JWT_SECRET
		// (never JWT_SECRET verbatim). See oauthstate.Secret.
		stateSecret: oauthstate.MustSecret(),
	}
	if c.redirectURI == "" {
		c.redirectURI = strings.TrimRight(os.Getenv("APP_BASE_URL"), "/") + "/api/integrations/hubspot/callback"
	}
	return c
}

// OAuth install

// HandleInstall starts the OAuth dance. Mirrors the Slack install flow.
func HandleInstall(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" {
		http.Error(w, "HubSpot integration is not configured (HUBSPOT_CLIENT_ID missing)", http.StatusServiceUnavailable)
		return
	}
	// Same resolution as the Slack install: an API key's own workspace wins,
	// otherwise the ?workspaceId= claim, which wsauth.Require then verifies.
	// This read only the API-key context and never checked the caller's role.
	wsID := wsauth.TrustedWorkspace(r)
	if wsID == "" {
		wsID = strings.TrimSpace(r.URL.Query().Get("workspaceId"))
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if wsID == "" || userID == "" {
		http.Error(w, "workspace and authentication required", http.StatusBadRequest)
		return
	}
	// The signed state is trusted by the callback, so the role is checked
	// here: connecting an integration is an admin action.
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
	q.Set("scope", hubspotScopes)
	q.Set("redirect_uri", cfg.redirectURI)
	q.Set("state", state)

	http.Redirect(w, r, "https://app.hubspot.com/oauth/authorize?"+q.Encode(), http.StatusFound)
}

// HandleCallback finishes the OAuth dance.
func HandleCallback(w http.ResponseWriter, r *http.Request) {
	cfg := loadConfig()
	if cfg.clientID == "" || cfg.clientSecret == "" {
		http.Error(w, "HubSpot integration is not configured", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	if errCode := q.Get("error"); errCode != "" {
		http.Redirect(w, r, "/integrations/hubspot?error="+url.QueryEscape(errCode), http.StatusFound)
		return
	}
	wsID, userID, err := oauthstate.Parse(cfg.stateSecret, q.Get("state"))
	if err != nil {
		http.Error(w, "invalid or expired state: "+err.Error(), http.StatusBadRequest)
		return
	}
	// Tie the callback to the browser of the user who started the install, so a
	// consent link sent to a victim cannot link their portal into another workspace.
	if !oauthstate.SameUser(r, userID) {
		http.Error(w, oauthstate.ErrOtherBrowser.Error(), http.StatusForbidden)
		return
	}

	tok, err := exchangeCode(r.Context(), cfg, q.Get("code"))
	if err != nil {
		zap.L().Error("hubspot oauth exchange", zap.Error(err))
		http.Error(w, "HubSpot exchange failed: "+err.Error(), http.StatusBadGateway)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	creds, _ := json.Marshal(map[string]any{
		"access_token":  tok.AccessToken, // encrypted at rest by integrations.Install
		"refresh_token": tok.RefreshToken,
		"expires_in":    tok.ExpiresIn,
		"token_type":    tok.TokenType,
		"hub_id":        tok.HubID,
		"created_at":    time.Now().UnixMilli(),
	})
	settings, _ := json.Marshal(map[string]any{
		"leadTriggerEvent":     "dealCreated",
		"closedWonDealStageId": "closedwon",
	})

	if _, err := db.Pool.Exec(ctx,
		`UPDATE workspaces SET hubspot_portal_id = $1, updated_at = NOW() WHERE id = $2`,
		tok.HubID, wsID); err != nil {
		zap.L().Warn("set hubspot_portal_id", zap.Error(err))
	}

	if _, err := integrations.Install(ctx, integrations.InstallRequest{
		WorkspaceID:     wsID,
		UserID:          userID,
		Slug:            IntegrationSlug,
		Credentials:     creds,
		Settings:        settings,
		AllowComingSoon: true,
	}); err != nil {
		zap.L().Error("hubspot install row", zap.Error(err))
		http.Error(w, "failed to record installation", http.StatusInternalServerError)
		return
	}

	// Best-effort: register the Trims contact properties on the HubSpot side
	// so the merchant can capture click ids on their forms.
	go bootstrapContactProperties(tok.AccessToken)

	http.Redirect(w, r, "/integrations/hubspot?installed=1", http.StatusFound)
}

// OAuth exchange

type hubspotTokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
	HubID        int64  `json:"hub_id"`
}

func exchangeCode(ctx context.Context, cfg config, code string) (*hubspotTokenResponse, error) {
	if code == "" {
		return nil, errors.New("missing code")
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("client_id", cfg.clientID)
	form.Set("client_secret", cfg.clientSecret)
	form.Set("redirect_uri", cfg.redirectURI)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.hubapi.com/oauth/v1/token",
		bytes.NewBufferString(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hubspot token endpoint returned %d: %s", resp.StatusCode, string(body))
	}
	var out hubspotTokenResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// bootstrapContactProperties creates the `dub_id`, `dub_link`, and
// `dub_partner_email` contact properties on the HubSpot side so merchants can
// capture click ids in their forms. Best-effort; logs but never blocks
// the install on failure.
func bootstrapContactProperties(accessToken string) {
	if accessToken == "" {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"inputs": []map[string]any{
			{"name": "dub_id", "label": "Dub Click ID", "type": "string", "fieldType": "text", "groupName": "contactinformation", "formField": true},
			{"name": "dub_link", "label": "Dub Link", "type": "string", "fieldType": "text", "groupName": "contactinformation"},
			{"name": "dub_partner_email", "label": "Dub Partner Email", "type": "string", "fieldType": "text", "groupName": "contactinformation"},
		},
	})
	req, _ := http.NewRequest(http.MethodPost,
		"https://api.hubapi.com/crm/v3/properties/0-1/batch/create",
		bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		zap.L().Warn("hubspot bootstrap properties", zap.Error(err))
		return
	}
	resp.Body.Close()
}

// Webhook receiver

// HandleWebhook receives `POST /api/integrations/hubspot/webhook`. HubSpot
// signs each request with `X-HubSpot-Signature-v3` (see verifyHubSpotV3).
// One request can carry multiple events; we dispatch each independently.
func HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cfg := loadConfig()
	if cfg.clientSecret == "" {
		http.Error(w, "HubSpot webhook receiver not configured", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		http.Error(w, "unable to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	// v3 only. The v1 header (sha256(secret + body)) has no timestamp, so a
	// captured request stayed valid forever; HubSpot still sends it alongside v3
	// for old receivers, and accepting it as a fallback would keep that replay open.
	if err := verifyHubSpotV3(cfg.clientSecret, r, body, time.Now()); err != nil {
		http.Error(w, "signature verification failed: "+err.Error(), http.StatusUnauthorized)
		return
	}

	// HubSpot may send a JSON object or a JSON array of events. Normalise.
	var batch []hubspotEvent
	if err := json.Unmarshal(body, &batch); err != nil {
		var single hubspotEvent
		if err2 := json.Unmarshal(body, &single); err2 != nil {
			http.Error(w, "invalid webhook body", http.StatusBadRequest)
			return
		}
		batch = []hubspotEvent{single}
	}

	ctx := r.Context()
	processed := 0
	for _, evt := range batch {
		// The 5-minute window still lets a captured request be replayed within
		// it, and HubSpot itself redelivers on timeouts; each event id is applied
		// once. Without Redis this is skipped and the window still applies.
		if key := hubspotEventKey(evt); key != "" {
			if seen, _ := cache.GetString(ctx, key); seen != "" {
				continue
			}
			_ = cache.SetEx(ctx, key, "1", hubspotEventSeenTTL)
		}
		dispatchEvent(ctx, evt, body)
		processed++
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"processed": processed})
}

// hubspotEventSeenTTL outlives the signature window and HubSpot's retries.
const hubspotEventSeenTTL = 24 * time.Hour

// hubspotEventKey is the dedupe key for one event, or "" when it carries no id.
func hubspotEventKey(evt hubspotEvent) string {
	if evt.EventID == 0 {
		return ""
	}
	return fmt.Sprintf("hubspot:webhook:event:%d:%d", evt.PortalID, evt.EventID)
}

// hubspotSignatureMaxAge is HubSpot's own limit on X-HubSpot-Request-Timestamp.
const hubspotSignatureMaxAge = 5 * time.Minute

// verifyHubSpotV3 checks the v3 request signature:
//
//	X-HubSpot-Signature-v3 = base64(HMAC-SHA256(client_secret,
//	                                method + uri + body + timestamp))
//
// uri is the full https URL HubSpot called and timestamp is the
// X-HubSpot-Request-Timestamp header (Unix milliseconds) exactly as sent.
// Requests outside a five-minute window are rejected, so a captured request
// cannot be replayed later.
func verifyHubSpotV3(secret string, r *http.Request, body []byte, now time.Time) error {
	sig := strings.TrimSpace(r.Header.Get("X-HubSpot-Signature-v3"))
	tsRaw := strings.TrimSpace(r.Header.Get("X-HubSpot-Request-Timestamp"))
	if secret == "" || sig == "" || tsRaw == "" {
		return errors.New("missing X-HubSpot-Signature-v3 or X-HubSpot-Request-Timestamp")
	}
	tsMillis, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return errors.New("malformed X-HubSpot-Request-Timestamp")
	}
	if age := now.Sub(time.UnixMilli(tsMillis)); age > hubspotSignatureMaxAge || age < -hubspotSignatureMaxAge {
		return errors.New("request timestamp outside the 5 minute window")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(r.Method + hubspotSignedURI(r)))
	mac.Write(body)
	mac.Write([]byte(tsRaw))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return errors.New("signature mismatch")
	}
	return nil
}

// hubspotURIDecoder undoes the percent-encodings HubSpot decodes before
// signing (its v3 validation rules list exactly these characters).
var hubspotURIDecoder = strings.NewReplacer(
	"%3A", ":", "%2F", "/", "%3F", "?", "%40", "@", "%21", "!", "%24", "$",
	"%27", "'", "%28", "(", "%29", ")", "%2A", "*", "%2C", ",", "%3B", ";",
	"%3a", ":", "%2f", "/", "%3f", "?", "%2a", "*", "%2c", ",", "%3b", ";",
)

// hubspotSignedURI rebuilds the URL HubSpot signed. HubSpot only calls https
// targets; TLS ends at Caddy/nginx, which forward the original Host header.
func hubspotSignedURI(r *http.Request) string {
	return "https://" + r.Host + hubspotURIDecoder.Replace(r.URL.RequestURI())
}

type hubspotEvent struct {
	EventID          int64  `json:"eventId"`
	PortalID         int64  `json:"portalId"`
	ObjectTypeID     string `json:"objectTypeId"`
	SubscriptionType string `json:"subscriptionType"`
	ObjectID         int64  `json:"objectId"`
	PropertyName     string `json:"propertyName"`
	PropertyValue    string `json:"propertyValue"`
}

func dispatchEvent(ctx context.Context, evt hubspotEvent, raw []byte) {
	wsID, settings, accessToken, err := lookupWorkspaceForPortal(ctx, evt.PortalID)
	if err != nil || wsID == "" {
		return
	}

	switch evt.ObjectTypeID {
	case "0-1": // contact
		if shouldRecordLeadFromContact(settings, evt) {
			recordContactLead(ctx, wsID, accessToken, evt, raw)
		}
	case "0-3": // deal
		if shouldRecordLeadFromDeal(settings, evt) {
			recordDealLead(ctx, wsID, accessToken, evt, raw)
		}
		if shouldRecordSale(settings, evt) {
			recordDealSale(ctx, wsID, accessToken, evt, raw)
		}
	}
}

func shouldRecordLeadFromContact(settings hubspotSettings, evt hubspotEvent) bool {
	if evt.SubscriptionType == "object.creation" {
		return true
	}
	return evt.SubscriptionType == "object.propertyChange" &&
		settings.LeadTriggerEvent == "lifecycleStageReached" &&
		evt.PropertyName == "lifecyclestage"
}

func shouldRecordLeadFromDeal(settings hubspotSettings, evt hubspotEvent) bool {
	return evt.SubscriptionType == "object.creation" && settings.LeadTriggerEvent == "dealCreated"
}

func shouldRecordSale(settings hubspotSettings, evt hubspotEvent) bool {
	if evt.SubscriptionType != "object.propertyChange" || evt.PropertyName != "dealstage" {
		return false
	}
	closedWon := settings.ClosedWonDealStageID
	if closedWon == "" {
		closedWon = "closedwon"
	}
	return strings.EqualFold(evt.PropertyValue, closedWon)
}

type hubspotSettings struct {
	LeadTriggerEvent     string `json:"leadTriggerEvent"`
	LeadLifecycleStageID string `json:"leadLifecycleStageId"`
	ClosedWonDealStageID string `json:"closedWonDealStageId"`
}

func lookupWorkspaceForPortal(ctx context.Context, portalID int64) (string, hubspotSettings, string, error) {
	var (
		wsID   string
		stRaw  []byte
		credBy []byte
	)
	err := db.Pool.QueryRow(ctx, `
		SELECT ii.workspace_id::text,
		       COALESCE(ii.settings, '{}'::jsonb),
		       COALESCE(ii.credentials, '{}'::jsonb)
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE i.slug = $1
		   AND (ii.credentials->>'hub_id')::bigint = $2
		 LIMIT 1
	`, IntegrationSlug, portalID).Scan(&wsID, &stRaw, &credBy)
	if err != nil {
		return "", hubspotSettings{}, "", err
	}
	var s hubspotSettings
	_ = json.Unmarshal(stRaw, &s)
	var cred struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(credBy, &cred)
	// access_token is encrypted at rest; decrypt (tolerant of legacy plaintext).
	return wsID, s, cryptobox.MaybeDecrypt(cred.AccessToken), nil
}

// Lead / sale recording

type hubspotContact struct {
	ID         string `json:"id"`
	Properties struct {
		Email     string `json:"email"`
		FirstName string `json:"firstname"`
		LastName  string `json:"lastname"`
		DubID     string `json:"dub_id"`
	} `json:"properties"`
}

type hubspotDeal struct {
	ID         string `json:"id"`
	Properties struct {
		Name      string `json:"dealname"`
		Amount    string `json:"amount"`
		DealStage string `json:"dealstage"`
	} `json:"properties"`
	Associations struct {
		Contacts struct {
			Results []struct {
				ID string `json:"id"`
			} `json:"results"`
		} `json:"contacts"`
	} `json:"associations"`
}

func recordContactLead(ctx context.Context, workspaceID, accessToken string, evt hubspotEvent, _ []byte) {
	contact, err := fetchContact(ctx, accessToken, evt.ObjectID)
	if err != nil || contact == nil {
		return
	}
	if contact.Properties.DubID == "" {
		// Without a click id we can't attribute. Skip (matches Dub's behaviour).
		return
	}

	full := strings.TrimSpace(contact.Properties.FirstName + " " + contact.Properties.LastName)
	var name *string
	if full != "" {
		name = &full
	}
	var email *string
	if contact.Properties.Email != "" {
		e := contact.Properties.Email
		email = &e
	}
	res, err := conversions.RecordLead(ctx, conversions.LeadInput{
		WorkspaceID: workspaceID,
		ExternalID:  contact.ID,
		ClickID:     contact.Properties.DubID,
		Name:        name,
		Email:       email,
		Source:      "hubspot",
		EventName:   "Sign up",
	})
	if err != nil {
		integrations.LogWebhookEvent(ctx, workspaceID, IntegrationSlug,
			"contact.lead", strconv.FormatInt(evt.EventID, 10),
			http.StatusInternalServerError, err.Error(), nil)
		return
	}
	if !res.Duplicate {
		go events.Dispatch(workspaceID, "lead.created", map[string]any{
			"leadId":        res.LeadID,
			"customerId":    contact.ID,
			"customerEmail": contact.Properties.Email,
			"customerName":  full,
			"clickId":       contact.Properties.DubID,
		})
	}
	integrations.LogWebhookEvent(ctx, workspaceID, IntegrationSlug,
		"lead.created", strconv.FormatInt(evt.EventID, 10),
		http.StatusOK, "lead recorded", nil)
}

func recordDealLead(ctx context.Context, workspaceID, accessToken string, evt hubspotEvent, _ []byte) {
	deal, err := fetchDeal(ctx, accessToken, evt.ObjectID)
	if err != nil || deal == nil || len(deal.Associations.Contacts.Results) == 0 {
		return
	}
	contact, err := fetchContact(ctx, accessToken, mustParseInt64(deal.Associations.Contacts.Results[0].ID))
	if err != nil || contact == nil || contact.Properties.DubID == "" {
		return
	}
	res, err := conversions.RecordLead(ctx, conversions.LeadInput{
		WorkspaceID: workspaceID,
		ExternalID:  contact.ID,
		ClickID:     contact.Properties.DubID,
		Source:      "hubspot",
		EventName:   "Deal created",
	})
	if err != nil {
		return
	}
	if !res.Duplicate {
		go events.Dispatch(workspaceID, "lead.created", map[string]any{
			"leadId":     res.LeadID,
			"customerId": contact.ID,
			"clickId":    contact.Properties.DubID,
			"eventName":  "Deal created",
		})
	}
}

func recordDealSale(ctx context.Context, workspaceID, accessToken string, evt hubspotEvent, _ []byte) {
	deal, err := fetchDeal(ctx, accessToken, evt.ObjectID)
	if err != nil || deal == nil || len(deal.Associations.Contacts.Results) == 0 {
		return
	}
	amount := parseAmountToCents(deal.Properties.Amount)
	if amount <= 0 {
		return
	}
	contactID := deal.Associations.Contacts.Results[0].ID
	res, err := conversions.RecordSale(ctx, conversions.SaleInput{
		WorkspaceID:      workspaceID,
		ExternalID:       contactID,
		Amount:           amount,
		Currency:         "usd",
		PaymentProcessor: "custom",
		InvoiceID:        deal.ID,
		Source:           "hubspot",
		EventName:        "Deal closed",
	})
	if err != nil {
		if errors.Is(err, conversions.ErrCustomerNotFound) {
			return
		}
		return
	}
	if !res.Duplicate {
		go events.Dispatch(workspaceID, "sale.created", map[string]any{
			"saleId":     res.SaleID,
			"customerId": contactID,
			"amount":     amount,
			"currency":   "usd",
			"invoiceId":  deal.ID,
		})
	}
}

func fetchContact(ctx context.Context, accessToken string, id int64) (*hubspotContact, error) {
	if accessToken == "" {
		return nil, errors.New("no access token")
	}
	u := fmt.Sprintf("https://api.hubapi.com/crm/v3/objects/contacts/%d?properties=email,firstname,lastname,dub_id", id)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hubspot contact %d: %d", id, resp.StatusCode)
	}
	var c hubspotContact
	return &c, json.NewDecoder(resp.Body).Decode(&c)
}

func fetchDeal(ctx context.Context, accessToken string, id int64) (*hubspotDeal, error) {
	if accessToken == "" {
		return nil, errors.New("no access token")
	}
	u := fmt.Sprintf("https://api.hubapi.com/crm/v3/objects/deals/%d?properties=dealname,amount,dealstage&associations=contacts", id)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("hubspot deal %d: %d", id, resp.StatusCode)
	}
	var d hubspotDeal
	return &d, json.NewDecoder(resp.Body).Decode(&d)
}

func parseAmountToCents(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	dot := strings.Index(raw, ".")
	if dot < 0 {
		n, _ := strconv.ParseInt(raw, 10, 64)
		return n * 100
	}
	whole, _ := strconv.ParseInt(raw[:dot], 10, 64)
	fracStr := raw[dot+1:]
	if len(fracStr) > 2 {
		fracStr = fracStr[:2]
	}
	for len(fracStr) < 2 {
		fracStr += "0"
	}
	frac, _ := strconv.ParseInt(fracStr, 10, 64)
	return whole*100 + frac
}

func mustParseInt64(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}
