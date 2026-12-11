// Package mobilepostback hosts the postback receivers for mobile-attribution
// integrations: AppsFlyer and Singular.
//
// Both vendors push conversion events as `GET /...?param=value` requests
// signed by source-IP allowlists rather than HMAC. They differ in:
//
//   - **AppsFlyer**: `appId` query param is keyed against
//     `installed_integrations.settings.appIds` to find the workspace.
//     `partnerEventId=lead|sale` distinguishes events.
//   - **Singular**: `dub_workspace_id` query param identifies the workspace
//     directly. `event_name` maps to lead/sale via a vendor-specific table.
//
// Mirrors `reference/dub/apps/web/app/(ee)/api/{appsflyer,singular}/webhook/`.
package mobilepostback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/conversions"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
)

// AppsFlyer integration slug, used to look up `installed_integrations` rows.
const (
	AppsFlyerSlug = "appsflyer"
	SingularSlug  = "singular"
)

// IP allowlists. Both vendors publish their server IP ranges and require
// integrators to validate inbound requests against them.
//
//	AppsFlyer: https://support.appsflyer.com/hc/en-us/articles/207447093
//	Singular:  https://support.singular.net/hc/en-us/articles/360021522272
var (
	appsFlyerCIDRs = mustParseCIDRs("45.92.116.0/22", "194.28.46.0/23")
	singularCIDRs  = mustParseCIDRs(
		"34.83.146.0/24",
		"34.105.121.0/24",
		"34.83.41.0/24",
		"34.83.244.0/24",
	)
)

// Ownership

// postbacksEnabled keeps both receivers off until a postback carries proof of
// which workspace it belongs to.
//
// The IP allowlist only proves a request came FROM AppsFlyer or Singular, not
// whose app it is about. Workspaces declare their AppsFlyer app ids themselves,
// with no check and no uniqueness (workspaceForAppsFlyerApp takes the first
// match), and Singular names the workspace by its id in the URL. So any workspace
// could claim another company's public app id and receive its leads and sales,
// and any Singular account could post invented sales into any workspace whose id
// it knew: sales that then flow on to ad platforms.
//
// To turn this back on: issue a random secret per installation, require it as a
// query parameter on both routes, and match it together with the app id or
// workspace id. The integrations UI is not released, so nothing legitimate
// depends on these receivers yet.
const postbacksEnabled = false

func writePostbacksDisabled(w http.ResponseWriter) {
	http.Error(w, "this integration is not available yet", http.StatusNotFound)
}

// AppsFlyer

// HandleAppsFlyer accepts `GET /api/integrations/appsflyer/webhook` postbacks.
// Required query params: `appId`, `partnerEventId` (lead|sale), and the
// standard tracking fields.
//
// We look up the workspace from `installed_integrations.settings.appIds`
// (a JSON array of AppsFlyer app ids the workspace declared in their settings).
func HandleAppsFlyer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !postbacksEnabled {
		writePostbacksDisabled(w)
		return
	}
	if !ipAllowed(r, appsFlyerCIDRs) {
		http.Error(w, "ip not allowed", http.StatusForbidden)
		return
	}

	q := r.URL.Query()
	appID := q.Get("appId")
	eventID := q.Get("partnerEventId")
	if appID == "" || eventID == "" {
		http.Error(w, "appId and partnerEventId required", http.StatusBadRequest)
		return
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	wsID, err := workspaceForAppsFlyerApp(ctx, appID)
	if err != nil || wsID == "" {
		httpjson.Write(w, http.StatusNotFound, map[string]string{
			"response": "no workspace bound to this AppsFlyer app",
		})
		return
	}

	switch strings.ToLower(eventID) {
	case "lead":
		recordPostbackLead(w, r, wsID, q, AppsFlyerSlug)
	case "sale":
		recordPostbackSale(w, r, wsID, q, "custom", AppsFlyerSlug)
	default:
		httpjson.Write(w, http.StatusOK, map[string]string{
			"response": "unsupported partnerEventId, skipped",
		})
	}
}

func workspaceForAppsFlyerApp(ctx context.Context, appID string) (string, error) {
	var wsID string
	err := db.Pool.QueryRow(ctx, `
		SELECT ii.workspace_id::text
		  FROM installed_integrations ii
		  JOIN integrations i ON i.id = ii.integration_id
		 WHERE i.slug = $1
		   AND ii.settings->'appIds' @> to_jsonb($2::text)
		 LIMIT 1
	`, AppsFlyerSlug, appID).Scan(&wsID)
	return wsID, err
}

// Singular

// singularEventToDub maps Singular event names to TRIMS event types.
// Mirrors Dub's `singularToDubEvent` table.
var singularEventToDub = map[string]string{
	"activated":                 "lead",
	"sng_complete_registration": "lead",
	"Copy GAID":                 "lead",
	"copy IDFA":                 "lead",
	"sng_subscribe":             "sale",
	"sng_ecommerce_purchase":    "sale",
	"__iap__":                   "sale",
}

// HandleSingular accepts `GET /api/integrations/singular/webhook?dub_workspace_id=...`.
// The advertiser configures Singular postbacks pointing at this URL with the
// workspace id baked in; events arrive as query-string parameters.
func HandleSingular(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !postbacksEnabled {
		writePostbacksDisabled(w)
		return
	}
	if !ipAllowed(r, singularCIDRs) {
		http.Error(w, "ip not allowed", http.StatusForbidden)
		return
	}

	q := r.URL.Query()
	wsID := strings.TrimSpace(q.Get("dub_workspace_id"))
	wsID = strings.TrimSpace(strings.TrimPrefix(wsID, "ws_"))
	if wsID == "" {
		http.Error(w, "dub_workspace_id required", http.StatusBadRequest)
		return
	}
	// Reject obvious garbage (non-UUID workspace ids) before we hit the DB.
	if !looksLikeUUID(wsID) {
		http.Error(w, "dub_workspace_id is not a valid workspace UUID", http.StatusBadRequest)
		return
	}
	eventName := q.Get("event_name")
	if eventName == "" {
		http.Error(w, "event_name required", http.StatusBadRequest)
		return
	}
	mapped, ok := singularEventToDub[eventName]
	if !ok {
		httpjson.Write(w, http.StatusOK, map[string]string{
			"response": "unsupported event_name, skipped",
		})
		return
	}

	// Singular sometimes passes attributes as a JSON-encoded blob in
	// `event_attributes`; flatten so the rest of the handler reads them
	// the same way it does for AppsFlyer's flat query params.
	if attrs := q.Get("event_attributes"); attrs != "" {
		var blob map[string]any
		if err := json.Unmarshal([]byte(attrs), &blob); err == nil {
			for k, v := range blob {
				if s, ok := v.(string); ok {
					q.Set(k, s)
				}
			}
		}
	}

	switch mapped {
	case "lead":
		recordPostbackLead(w, r, wsID, q, SingularSlug)
	case "sale":
		recordPostbackSale(w, r, wsID, q, "custom", SingularSlug)
	}
}

// Shared lead / sale recording

func recordPostbackLead(w http.ResponseWriter, r *http.Request, workspaceID string, q map[string][]string, slug string) {
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	clickID := firstValue(q, "clickId", "click_id", "clickid", "dub_id")
	externalID := firstValue(q, "customerExternalId", "customer_external_id", "external_id")
	if externalID == "" {
		externalID = clickID
	}
	eventName := firstValue(q, "eventName", "event_name")
	if eventName == "" {
		eventName = "Sign up"
	}

	in := conversions.LeadInput{
		WorkspaceID: workspaceID,
		ExternalID:  externalID,
		ClickID:     clickID,
		Name:        ptrIfNotEmpty(firstValue(q, "customerName", "customer_name")),
		Email:       ptrIfNotEmpty(firstValue(q, "customerEmail", "customer_email")),
		Avatar:      ptrIfNotEmpty(firstValue(q, "customerAvatar", "customer_avatar")),
		Source:      slug,
		EventName:   eventName,
	}
	res, err := conversions.RecordLead(ctx, in)
	if err != nil {
		zap.L().Error("postback record lead", zap.String("slug", slug), zap.Error(err))
		integrations.LogWebhookEvent(ctx, workspaceID, slug, "lead", "",
			http.StatusInternalServerError, err.Error(), nil)
		http.Error(w, "failed to record lead", http.StatusInternalServerError)
		return
	}
	if !res.Duplicate {
		go events.Dispatch(workspaceID, "lead.created", map[string]any{
			"leadId":        res.LeadID,
			"customerId":    externalID,
			"customerEmail": firstValue(q, "customerEmail", "customer_email"),
			"clickId":       clickID,
			"eventName":     eventName,
		})
	}
	integrations.LogWebhookEvent(ctx, workspaceID, slug, "lead", res.LeadID,
		http.StatusOK, "lead recorded", nil)
	httpjson.Write(w, http.StatusOK, map[string]string{"response": "ok", "leadId": res.LeadID})
}

func recordPostbackSale(w http.ResponseWriter, r *http.Request, workspaceID string, q map[string][]string, processor, slug string) {
	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	externalID := firstValue(q, "customerExternalId", "customer_external_id", "external_id")
	clickID := firstValue(q, "clickId", "click_id", "clickid", "dub_id")
	currency := strings.ToLower(firstValue(q, "currency"))
	if currency == "" {
		currency = "usd"
	}
	amount := parseAmountToCents(
		firstValue(q, "amount", "revenue", "eventValue", "event_value"),
	)
	if amount <= 0 {
		httpjson.Write(w, http.StatusOK, map[string]string{"response": "no amount, skipped"})
		return
	}
	res, err := conversions.RecordSale(ctx, conversions.SaleInput{
		WorkspaceID:      workspaceID,
		ExternalID:       externalID,
		Amount:           amount,
		Currency:         currency,
		PaymentProcessor: processor,
		InvoiceID:        firstValue(q, "invoiceId", "invoice_id"),
		Source:           slug,
		EventName:        firstValueOr(q, "Purchase", "eventName", "event_name"),
	})
	if err != nil {
		if errors.Is(err, conversions.ErrCustomerNotFound) {
			// No matching click: accept and ignore.
			httpjson.Write(w, http.StatusOK, map[string]string{
				"response": "no matching customer, skipped",
			})
			return
		}
		zap.L().Error("postback record sale",
			zap.String("slug", slug),
			zap.Error(err))
		http.Error(w, "failed to record sale", http.StatusInternalServerError)
		return
	}
	if !res.Duplicate {
		go events.Dispatch(workspaceID, "sale.created", map[string]any{
			"saleId":           res.SaleID,
			"customerId":       externalID,
			"amount":           amount,
			"currency":         currency,
			"paymentProcessor": processor,
			"clickId":          clickID,
		})
	}
	integrations.LogWebhookEvent(ctx, workspaceID, slug, "sale", res.SaleID,
		http.StatusOK, "sale recorded", nil)
	httpjson.Write(w, http.StatusOK, map[string]string{"response": "ok", "saleId": res.SaleID})
}

func mustParseCIDRs(raws ...string) []*net.IPNet {
	out := make([]*net.IPNet, 0, len(raws))
	for _, raw := range raws {
		_, n, err := net.ParseCIDR(raw)
		if err != nil {
			panic(fmt.Sprintf("invalid CIDR %q: %v", raw, err))
		}
		out = append(out, n)
	}
	return out
}

func ipAllowed(r *http.Request, cidrs []*net.IPNet) bool {
	// Skip the check entirely in dev so local cURL requests aren't blocked.
	// In production we expect a trusted proxy in front; X-Forwarded-For is
	// validated by the same proxy stack the rest of TRIMS depends on.
	if isDev() {
		return true
	}
	ip := clientip.From(r)
	if ip == "" {
		return false
	}
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return false
	}
	for _, n := range cidrs {
		if n.Contains(parsed) {
			return true
		}
	}
	return false
}

func isDev() bool {
	env := strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV")))
	return env == "" || env == "development" || env == "dev" || env == "test"
}

// firstValue returns the first non-empty value among the supplied keys from
// the query string map.
func firstValue(q map[string][]string, keys ...string) string {
	for _, k := range keys {
		if vs, ok := q[k]; ok && len(vs) > 0 {
			if strings.TrimSpace(vs[0]) != "" {
				return vs[0]
			}
		}
	}
	return ""
}

func firstValueOr(q map[string][]string, fallback string, keys ...string) string {
	if v := firstValue(q, keys...); v != "" {
		return v
	}
	return fallback
}

func ptrIfNotEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// parseAmountToCents accepts "19.99", "1999", or empty. Returns cents.
func parseAmountToCents(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	dot := strings.Index(raw, ".")
	if dot < 0 {
		n, _ := strconv.ParseInt(raw, 10, 64)
		// Convention from AppsFlyer: amount is decimal dollars unless
		// integer; assume integer-valued raw is also dollars to mirror Dub's
		// `appsflyerAmountToDubCents` behaviour.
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

// looksLikeUUID returns true for Postgres-style UUIDs (8-4-4-4-12 hex). We
// don't pull the uuid package here just for one check.
func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}
	return true
}
