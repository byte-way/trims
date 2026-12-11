package app

// Automated white-label dashboard custom domains via the Cloudflare Pages API.
//
// The public dashboard UI is a Next.js route served by Cloudflare Pages, so a
// customer's own domain (e.g. dashboards.acme.com) is attached to the Pages
// project programmatically: no one has to click around the Cloudflare
// dashboard. The customer's only step is adding a single CNAME record in their
// own DNS (unavoidable for any bring-your-own-domain product).
//
// Flow:
//  1. Customer saves `dashboards.acme.com` in branding settings.
//  2. We POST it to the Pages project's custom-domains API -> Cloudflare begins
//     validation + issues a TLS certificate automatically.
//  3. We show them one CNAME line (dashboards -> <project>.pages.dev) and poll
//     the domain status (pending → active).
//  4. Once active, share links switch to their domain automatically.
//
// Everything here is a graceful no-op until CF_API_TOKEN, CF_ACCOUNT_ID and
// CF_PAGES_PROJECT are set, so the build/deploy is safe before credentials
// exist: the UI then falls back to manual CNAME instructions.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
)

var cfHTTPClient = &http.Client{Timeout: 8 * time.Second}

func cfAPIToken() string  { return strings.TrimSpace(os.Getenv("CF_API_TOKEN")) }
func cfAccountID() string { return strings.TrimSpace(os.Getenv("CF_ACCOUNT_ID")) }
func cfPagesProject() string {
	if v := strings.TrimSpace(os.Getenv("CF_PAGES_PROJECT")); v != "" {
		return v
	}
	return "trims-frontend"
}

// dashboardCNAMETarget is the value customers point their CNAME at. Defaults to
// the Pages project's *.pages.dev hostname; override with DASHBOARD_CNAME_TARGET.
func dashboardCNAMETarget() string {
	if v := strings.TrimSpace(os.Getenv("DASHBOARD_CNAME_TARGET")); v != "" {
		return v
	}
	return cfPagesProject() + ".pages.dev"
}

// cfPagesConfigured reports whether automated provisioning is wired up.
func cfPagesConfigured() bool {
	return cfAPIToken() != "" && cfAccountID() != ""
}

type cfDomainStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "active", "pending", "initializing", "deactivated"
	// Verification/validation detail when a cert is still being issued.
	VerificationErrors []string `json:"verification_errors,omitempty"`
}

func cfPagesDomainsURL() string {
	return fmt.Sprintf("https://api.cloudflare.com/client/v4/accounts/%s/pages/projects/%s/domains",
		cfAccountID(), cfPagesProject())
}

// registerPagesDomain attaches host to the Pages project. Idempotent: an
// already-registered domain returns a benign error we ignore. Best-effort:
// callers log and continue.
func registerPagesDomain(ctx context.Context, host string) error {
	if !cfPagesConfigured() {
		return nil
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || !isValidHostname(host) {
		return fmt.Errorf("invalid host")
	}
	body, _ := json.Marshal(map[string]string{"name": host})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfPagesDomainsURL(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+cfAPIToken())
	req.Header.Set("Content-Type", "application/json")
	resp, err := cfHTTPClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	// 409 / "already exists" is fine: the domain is already attached.
	if resp.StatusCode == http.StatusConflict || strings.Contains(strings.ToLower(string(raw)), "already") {
		return nil
	}
	return fmt.Errorf("cloudflare pages domain add failed (%d): %s", resp.StatusCode, string(raw))
}

// getPagesDomainStatus returns Cloudflare's current view of the custom domain.
func getPagesDomainStatus(ctx context.Context, host string) (cfDomainStatus, error) {
	var out cfDomainStatus
	if !cfPagesConfigured() {
		return out, fmt.Errorf("not configured")
	}
	host = strings.ToLower(strings.TrimSpace(host))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfPagesDomainsURL()+"/"+host, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+cfAPIToken())
	resp, err := cfHTTPClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode == http.StatusNotFound {
		out.Status = "not_found"
		return out, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("cloudflare status %d", resp.StatusCode)
	}
	var parsed struct {
		Result cfDomainStatus `json:"result"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return out, err
	}
	return parsed.Result, nil
}

// ensureDashboardDomain registers a workspace's custom dashboard domain with
// Cloudflare Pages in the background (best-effort). Safe to call on every save.
func ensureDashboardDomain(host string) {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" || !cfPagesConfigured() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := registerPagesDomain(ctx, host); err != nil {
			logger.Warn("custom dashboard domain provisioning failed", zap.String("host", host), zap.Error(err))
		} else {
			logger.Info("custom dashboard domain registered with Cloudflare Pages", zap.String("host", host))
		}
	}()
}

// cnameLabel returns the record name a customer adds in their DNS zone. For
// "dashboards.acme.com" this is "dashboards"; for an apex it's "@".
func cnameLabel(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return "@"
	}
	return parts[0]
}

// dashboardDomainStatusHandler reports the provisioning state of a workspace's
// white-label dashboard domain plus the exact CNAME the customer must add.
// Route: GET /api/branding/domain-status?workspace=<id>
func dashboardDomainStatusHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	userID, _ := r.Context().Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
	if wsID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, wsID, userID) {
		return
	}

	var domain string
	dbCtx, cancel := db.WithTimeout(r.Context())
	defer cancel()
	_ = db.Pool.QueryRow(dbCtx,
		`SELECT COALESCE(custom_dashboard_domain,'') FROM workspaces WHERE id = $1 AND deleted_at IS NULL`,
		wsID).Scan(&domain)
	domain = strings.ToLower(strings.TrimSpace(domain))

	target := dashboardCNAMETarget()
	resp := map[string]any{
		"configured":   domain != "",
		"domain":       domain,
		"cname_name":   "",
		"cname_target": target,
		"automated":    cfPagesConfigured(),
		"status":       "",
		"active":       false,
	}
	if domain == "" {
		jsonResponse(w, resp, 200)
		return
	}
	resp["cname_name"] = cnameLabel(domain)

	if !cfPagesConfigured() {
		// No API creds -> manual mode. UI shows the CNAME line and asks the user
		// to add the domain in Cloudflare Pages once.
		resp["status"] = "manual"
		jsonResponse(w, resp, 200)
		return
	}

	st, err := getPagesDomainStatus(dbCtx, domain)
	if err != nil {
		resp["status"] = "unknown"
		jsonResponse(w, resp, 200)
		return
	}
	// If Cloudflare hasn't seen it yet, register it now (self-healing).
	if st.Status == "" || st.Status == "not_found" {
		ensureDashboardDomain(domain)
		resp["status"] = "pending"
		jsonResponse(w, resp, 200)
		return
	}
	resp["status"] = st.Status
	resp["active"] = st.Status == "active"
	jsonResponse(w, resp, 200)
}
