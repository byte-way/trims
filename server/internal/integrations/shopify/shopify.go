// Package shopifyintegration implements the TRIMS Shopify integration:
//
//   - PATCH  /api/integrations/shopify: connect / disconnect a store
//   - POST   /api/integrations/shopify/pixel: storefront beacon that
//     captures the dub click id during checkout for later attribution.
//   - POST   /api/integrations/shopify/webhook: Shopify Admin webhook
//     receiver, HMAC-signed; handles orders/paid + GDPR compliance topics.
//
// Mirrors the design of Dub's
// `reference/dub/apps/web/app/(ee)/api/shopify/integration/{callback,pixel,webhook}/`.
package shopifyintegration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/conversions"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/events"
	"github.com/byte-way/trims/server/internal/httpjson"
	"github.com/byte-way/trims/server/internal/integrations"
	"github.com/byte-way/trims/server/internal/security"
	"github.com/byte-way/trims/server/internal/wsauth"
)

// IntegrationSlug uniquely identifies the Shopify integration.
const IntegrationSlug = "shopify"

const checkoutClickKeyPrefix = "shopify:checkout:"

// shopifyWebhookSecret returns the HMAC secret used by Shopify Admin to sign
// webhook payloads. Configure via env: `SHOPIFY_WEBHOOK_SECRET`.
func shopifyWebhookSecret() string { return os.Getenv("SHOPIFY_WEBHOOK_SECRET") }

// Connect / Disconnect

// shopDomainRe is the shape of a store's permanent domain, the value Shopify
// sends in X-Shopify-Shop-Domain. Pinning the suffix also keeps the
// verification request below on Shopify's own hosts.
var shopDomainRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.myshopify\.com$`)

// Package variables so tests can point the check at a local server.
var (
	shopifyGraphQLURL = func(shop string) string {
		return "https://" + shop + "/admin/api/2024-10/graphql.json"
	}
	shopifyVerifyClient = security.NewSafeHTTPClient(10 * time.Second)
)

// verifyShopToken checks that accessToken is an Admin API token of shop, by
// asking the store which shop the token belongs to.
func verifyShopToken(ctx context.Context, shop, accessToken string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, shopifyGraphQLURL(shop),
		strings.NewReader(`{"query":"{ shop { myshopifyDomain } }"}`))
	if err != nil {
		return errors.New("invalid store domain")
	}
	req.Header.Set("X-Shopify-Access-Token", accessToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := shopifyVerifyClient.Do(req)
	if err != nil {
		return errors.New("Shopify could not be reached")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Shopify rejected the token (HTTP %d)", resp.StatusCode)
	}
	var out struct {
		Data struct {
			Shop struct {
				MyshopifyDomain string `json:"myshopifyDomain"`
			} `json:"shop"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return errors.New("unexpected response from Shopify")
	}
	if !strings.EqualFold(strings.TrimSpace(out.Data.Shop.MyshopifyDomain), shop) {
		return errors.New("the token belongs to a different store")
	}
	return nil
}

type connectRequest struct {
	Action         string `json:"action"`
	ShopifyStoreID string `json:"shopifyStoreId"`
	AccessToken    string `json:"accessToken,omitempty"`
	Scope          string `json:"scope,omitempty"`
}

// HandleConnect replaces Dub's PATCH /api/shopify/integration/callback. The
// embedded Shopify app calls this once OAuth is done on Shopify's side,
// passing the access token + scope. We persist `workspaces.shopify_store_id`
// and the encrypted access token in `installed_integrations.credentials`.
func HandleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	wsID, _ := r.Context().Value(auth.WorkspaceIDKey).(string)
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if wsID == "" || userID == "" {
		http.Error(w, "workspace required", http.StatusBadRequest)
		return
	}
	// Same rule as the other installs. Today wsID only comes from an API key,
	// for which this is a no-op; it keeps the route safe if that ever changes.
	if !wsauth.Require(w, r, wsID, "admin") {
		return
	}

	var body connectRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	body.Action = strings.ToLower(strings.TrimSpace(body.Action))
	if body.Action == "" {
		body.Action = "connect"
	}

	ctx, cancel := db.WithTimeout(r.Context())
	defer cancel()

	switch body.Action {
	case "disconnect":
		if _, err := db.Pool.Exec(ctx,
			`UPDATE workspaces SET shopify_store_id = NULL, updated_at = NOW() WHERE id = $1`,
			wsID); err != nil {
			http.Error(w, "failed to disconnect", http.StatusInternalServerError)
			return
		}
		_, _ = integrations.Uninstall(ctx, integrations.UninstallRequest{
			WorkspaceID: wsID, UserID: userID, Slug: IntegrationSlug,
		})
		httpjson.Write(w, http.StatusOK, map[string]any{"shopifyStoreId": nil})
		return

	case "connect":
		body.ShopifyStoreID = strings.ToLower(strings.TrimSpace(body.ShopifyStoreID))
		if body.ShopifyStoreID == "" || body.AccessToken == "" {
			http.Error(w, "shopifyStoreId and accessToken required", http.StatusBadRequest)
			return
		}
		// The store domain is what HandleWebhook routes on, and the column is
		// first-claim-wins. Without proof, any workspace could claim another
		// merchant's store: its order webhooks (customer names, emails,
		// amounts) would land in the claimer's workspace and the real owner
		// could never connect. The store's Admin API names itself only for a
		// valid token of that very store, so that is the proof.
		if !shopDomainRe.MatchString(body.ShopifyStoreID) {
			http.Error(w, "shopifyStoreId must be the store's .myshopify.com domain", http.StatusBadRequest)
			return
		}
		if err := verifyShopToken(ctx, body.ShopifyStoreID, body.AccessToken); err != nil {
			zap.L().Warn("shopify connect: token not valid for store",
				zap.String("shop", body.ShopifyStoreID), zap.Error(err))
			http.Error(w, "could not verify the access token with Shopify: "+err.Error(), http.StatusForbidden)
			return
		}
		if _, err := db.Pool.Exec(ctx,
			`UPDATE workspaces SET shopify_store_id = $1, updated_at = NOW() WHERE id = $2`,
			body.ShopifyStoreID, wsID); err != nil {
			http.Error(w, "failed to connect (store may already be linked to another workspace)", http.StatusConflict)
			return
		}
		credentials, _ := json.Marshal(map[string]any{
			"accessToken": body.AccessToken, // encrypted at rest by integrations.Install
			"scope":       body.Scope,
		})
		settings, _ := json.Marshal(map[string]any{
			"shopDomain": body.ShopifyStoreID,
		})
		if _, err := integrations.Install(ctx, integrations.InstallRequest{
			WorkspaceID:     wsID,
			UserID:          userID,
			Slug:            IntegrationSlug,
			Credentials:     credentials,
			Settings:        settings,
			AllowComingSoon: true,
		}); err != nil {
			zap.L().Warn("install shopify row", zap.Error(err))
		}
		httpjson.Write(w, http.StatusOK, map[string]any{"shopifyStoreId": body.ShopifyStoreID})
		return

	default:
		http.Error(w, "unsupported action", http.StatusBadRequest)
	}
}

// Storefront pixel

// HandlePixel is the storefront beacon. The Trims pixel embedded on the
// merchant's Shopify storefront posts `{ clickId, checkoutToken }` so we can
// remember the attribution before the order webhook arrives.
//
// Mirrors `reference/dub/apps/web/app/(ee)/api/shopify/pixel/route.ts`.
func HandlePixel(w http.ResponseWriter, r *http.Request) {
	setCORS(w)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var body struct {
		ClickID       string `json:"clickId"`
		CheckoutToken string `json:"checkoutToken"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	body.CheckoutToken = strings.TrimSpace(body.CheckoutToken)
	if body.CheckoutToken == "" {
		http.Error(w, "checkoutToken required", http.StatusBadRequest)
		return
	}

	// Stash for 24 hours so the order webhook can pick it up. Even if the
	// click id is empty we store the marker so the order handler knows
	// the checkout came from a Shopify pixel call (vs. organic).
	_ = cache.SetEx(r.Context(), checkoutClickKeyPrefix+body.CheckoutToken,
		body.ClickID, 24*time.Hour)

	httpjson.Write(w, http.StatusOK, map[string]string{"status": "ok"})
}

// Webhook receiver

const (
	topicOrdersPaid           = "orders/paid"
	topicAppUninstalled       = "app/uninstalled"
	topicCustomersDataRequest = "customers/data_request"
	topicCustomersRedact      = "customers/redact"
	topicShopRedact           = "shop/redact"
)

// HandleWebhook receives every Shopify Admin webhook the merchant has
// subscribed Trims to. We verify the HMAC-SHA256 signature in
// `X-Shopify-Hmac-Sha256` (base64-encoded) before processing.
func HandleWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		http.Error(w, "unable to read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	secret := shopifyWebhookSecret()
	if secret == "" {
		http.Error(w, "shopify webhook receiver not configured", http.StatusServiceUnavailable)
		return
	}
	provided := r.Header.Get("X-Shopify-Hmac-Sha256")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if provided == "" || !hmac.Equal([]byte(provided), []byte(expected)) {
		http.Error(w, "signature verification failed", http.StatusUnauthorized)
		return
	}

	topic := r.Header.Get("X-Shopify-Topic")
	shop := r.Header.Get("X-Shopify-Shop-Domain")
	ctx := r.Context()

	wsID, err := workspaceForShop(ctx, shop)
	if err != nil || wsID == "" {
		// Always 200 to Shopify so they don't retry indefinitely.
		httpjson.Write(w, http.StatusOK, map[string]string{"response": "workspace not found, skipping"})
		return
	}

	var response string
	switch topic {
	case topicOrdersPaid:
		response = handleOrdersPaid(ctx, wsID, body)
	case topicAppUninstalled:
		response = handleAppUninstalled(ctx, wsID, shop)
	case topicCustomersDataRequest, topicCustomersRedact, topicShopRedact:
		// GDPR compliance topics: we just acknowledge them; redaction is
		// handled by the dashboard's existing data-export / deletion flows.
		response = "compliance topic acknowledged"
	default:
		response = "unsupported topic, skipped"
	}

	integrations.LogWebhookEvent(ctx, wsID, IntegrationSlug, topic,
		r.Header.Get("X-Shopify-Webhook-Id"), http.StatusOK, response, body)

	httpjson.Write(w, http.StatusOK, map[string]string{
		"topic":    topic,
		"response": response,
	})
}

// orders/paid

type shopifyOrder struct {
	ID                 int64  `json:"id"`
	ConfirmationNumber string `json:"confirmation_number"`
	CheckoutToken      string `json:"checkout_token"`
	Currency           string `json:"currency"`
	Customer           *struct {
		ID        int64  `json:"id"`
		Email     string `json:"email"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
	} `json:"customer"`
	CurrentSubtotalPriceSet *struct {
		ShopMoney struct {
			Amount       string `json:"amount"`
			CurrencyCode string `json:"currency_code"`
		} `json:"shop_money"`
	} `json:"current_subtotal_price_set"`
	TotalPrice string `json:"total_price"`
	Note       string `json:"note"`
}

func handleOrdersPaid(ctx context.Context, workspaceID string, body []byte) string {
	var order shopifyOrder
	if err := json.Unmarshal(body, &order); err != nil {
		return fmt.Sprintf("invalid order JSON: %v", err)
	}
	if order.ID == 0 {
		return "order missing id, skipping"
	}

	// Resolve click id: pixel-stored under checkout token wins; if absent
	// and customer already exists in TRIMS we attribute via stored click_id.
	var clickID string
	if order.CheckoutToken != "" {
		clickID, _ = cache.GetString(ctx, checkoutClickKeyPrefix+order.CheckoutToken)
	}

	// Compute the sale amount in cents.
	amount := parseShopifyAmount(order)
	if amount <= 0 {
		return fmt.Sprintf("order %d has zero amount, skipping", order.ID)
	}
	currency := strings.ToLower(order.Currency)
	if currency == "" && order.CurrentSubtotalPriceSet != nil {
		currency = strings.ToLower(order.CurrentSubtotalPriceSet.ShopMoney.CurrencyCode)
	}

	customerExternalID := ""
	if order.Customer != nil && order.Customer.ID > 0 {
		customerExternalID = strconv.FormatInt(order.Customer.ID, 10)
	}

	// Two attribution paths:
	//   (a) pixel beacon stored a click id -> record a lead first, then sale.
	//   (b) customer with this externalId already exists -> record sale only.
	if clickID != "" && customerExternalID != "" {
		var name *string
		var email *string
		if order.Customer != nil {
			full := strings.TrimSpace(order.Customer.FirstName + " " + order.Customer.LastName)
			if full != "" {
				name = &full
			}
			if order.Customer.Email != "" {
				e := order.Customer.Email
				email = &e
			}
		}
		_, _ = conversions.RecordLead(ctx, conversions.LeadInput{
			WorkspaceID: workspaceID,
			ExternalID:  customerExternalID,
			ClickID:     clickID,
			Name:        name,
			Email:       email,
			Source:      "shopify",
			EventName:   "Account created",
		})
	}

	saleRes, err := conversions.RecordSale(ctx, conversions.SaleInput{
		WorkspaceID:      workspaceID,
		ExternalID:       customerExternalID,
		Amount:           amount,
		Currency:         currency,
		PaymentProcessor: "shopify",
		InvoiceID:        order.ConfirmationNumber,
		// The Shopify order id is unique and always present (checked above);
		// ConfirmationNumber can be blank, so key on the order id to guarantee a
		// redelivered orders/paid webhook is a no-op rather than a duplicate sale.
		EventID:   "shopify_order_" + strconv.FormatInt(order.ID, 10),
		Source:    "shopify",
		EventName: "Purchase",
	})
	if err != nil {
		if errors.Is(err, conversions.ErrCustomerNotFound) {
			return fmt.Sprintf("order %d: no matching customer, skipping", order.ID)
		}
		return fmt.Sprintf("order %d: failed to record sale: %v", order.ID, err)
	}

	// Webhooks, workflows and postbacks, once per order.
	if !saleRes.Duplicate {
		go events.Dispatch(workspaceID, "sale.created", map[string]any{
			"saleId":           saleRes.SaleID,
			"customerId":       customerExternalID,
			"amount":           amount,
			"currency":         currency,
			"paymentProcessor": "shopify",
			"invoiceId":        order.ConfirmationNumber,
		})
	}

	// Clear the cached click id; one beacon -> one order.
	if order.CheckoutToken != "" {
		_ = cache.DeleteKey(ctx, checkoutClickKeyPrefix+order.CheckoutToken)
	}

	return fmt.Sprintf("sale %s recorded for shopify order %d", saleRes.SaleID, order.ID)
}

func parseShopifyAmount(order shopifyOrder) int64 {
	var raw string
	if order.CurrentSubtotalPriceSet != nil {
		raw = order.CurrentSubtotalPriceSet.ShopMoney.Amount
	}
	if raw == "" {
		raw = order.TotalPrice
	}
	if raw == "" {
		return 0
	}
	// Shopify amounts are decimal strings ("19.99"). Multiply by 100 with
	// 2-decimal precision to get cents.
	dot := strings.Index(raw, ".")
	if dot < 0 {
		// integer dollars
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

// app/uninstalled

func handleAppUninstalled(ctx context.Context, workspaceID, shop string) string {
	if _, err := db.Pool.Exec(ctx,
		`UPDATE workspaces SET shopify_store_id = NULL, updated_at = NOW() WHERE id = $1`,
		workspaceID); err != nil {
		return fmt.Sprintf("failed to clear shopify_store_id: %v", err)
	}
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM installed_integrations ii
		   USING integrations i
		   WHERE ii.integration_id = i.id
		     AND ii.workspace_id = $1
		     AND i.slug = $2`,
		workspaceID, IntegrationSlug); err != nil {
		return fmt.Sprintf("failed to delete installation: %v", err)
	}
	return fmt.Sprintf("shopify uninstalled for %s", shop)
}

func workspaceForShop(ctx context.Context, shop string) (string, error) {
	if shop == "" {
		return "", errors.New("missing shop")
	}
	var wsID string
	err := db.Pool.QueryRow(ctx,
		`SELECT id::text FROM workspaces WHERE shopify_store_id = $1 LIMIT 1`,
		shop).Scan(&wsID)
	return wsID, err
}

func setCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}
