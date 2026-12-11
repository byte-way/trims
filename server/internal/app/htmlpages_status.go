package app

import (
	"html/template"
	"net/http"

	"go.uber.org/zap"
)

// linkStatusData drives the generic visitor-facing status page used for
// expired links (410) and redirect failures (500). Visitors must never see a
// JSON error body on a short URL.
type linkStatusData struct {
	Title   string
	Message string
	CSS     template.CSS
}

var linkStatusTmpl = template.Must(template.New("linkStatus").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>{{.Title}}</title>
<style>{{.CSS}}</style>
</head>
<body>
<div class="card">
  <div class="mark" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="#71717A" stroke-width="2" stroke-linecap="round">
      <circle cx="12" cy="12" r="9"></circle>
      <path d="M12 7v5l3 2"></path>
    </svg>
  </div>
  <h1>{{.Title}}</h1>
  <p>{{.Message}}</p>
</div>
</body>
</html>`))

// renderLinkStatusPage writes a neutral (unbranded, safe on custom domains)
// HTML status page.
func renderLinkStatusPage(w http.ResponseWriter, status int, title, message string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	if err := linkStatusTmpl.Execute(w, linkStatusData{Title: title, Message: message, CSS: template.CSS(linkNotFoundCSS)}); err != nil {
		zap.L().Warn("render link status page", zap.Error(err))
	}
}

func renderLinkExpiredPage(w http.ResponseWriter) {
	renderLinkStatusPage(w, http.StatusGone, "This link has expired",
		"The owner of this link set it to stop working after a certain date.")
}

func renderLinkErrorPage(w http.ResponseWriter) {
	renderLinkStatusPage(w, http.StatusInternalServerError, "Something went wrong",
		"We couldn't open this link right now. Please try again in a moment.")
}

// renderLinkUnavailablePage is the redirect path's answer to a database error:
// a temporary outage (503 + Retry-After), not a broken link.
func renderLinkUnavailablePage(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "30")
	renderLinkStatusPage(w, http.StatusServiceUnavailable, "Temporarily unavailable",
		"We couldn't open this link right now. Please try again in a moment.")
}
