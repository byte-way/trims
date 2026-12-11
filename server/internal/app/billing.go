package app

import (
	"net/http"
	"strings"

	"github.com/byte-way/trims/server/internal/billing"
)

func billingRouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	switch path {
	case "/api/billing":
		billing.HandleGetBilling(w, r)
	case "/api/billing/checkout":
		billing.HandleCheckout(w, r)
	case "/api/billing/portal":
		billing.HandlePortal(w, r)
	case "/api/billing/invoices":
		billing.HandleInvoices(w, r)
	case "/api/billing/manage":
		if r.Method != http.MethodPost {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		billing.HandleManage(w, r)
	case "/api/billing/cancel":
		if r.Method != http.MethodPost {
			errorResponse(w, "Method not allowed", 405)
			return
		}
		billing.HandleCancel(w, r)
	case "/api/billing/change-plan":
		// Upgrades a live subscription in place, so no second checkout starts.
		billing.HandleChangePlan(w, r)
	default:
		errorResponse(w, "Not found", 404)
	}
}
