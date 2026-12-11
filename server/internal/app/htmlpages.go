package app

// htmlpages.go centralises every server-rendered HTML page.
//
// These pages are reachable unauthenticated and interpolate request-controlled
// values (short codes, flagged destination URLs, threat reasons). They are
// rendered with html/template rather than fmt.Fprintf so that every
// interpolated value is contextually auto-escaped: HTML text context for body
// content, and the URL filter for href attributes (which neutralises
// javascript:/data: URIs by rewriting them to #ZgotmplZ).
//
// Do not reintroduce fmt.Fprintf/fmt.Sprintf for HTML here.

import (
	"html/template"
	"net/http"
	"strings"

	"go.uber.org/zap"
)

// Shared page chrome

// Palette, kept in sync with src/app/globals.css by hand. These pages are
// rendered by the Go binary and are the only surfaces that cannot import the
// design tokens, so the literals below are duplicated:
//
//	--bg-base #050507   --bg-elevated #0A0A0C   --bg-overlay #141416
//	--text-100 #F4F4F5  --text-200 #A1A1AA      --text-300 #71717A
//	--brand #6366F1     --brand-hover #4F51E8   danger #F87171
//
// src/app/link/not-found/route.ts expresses the same values in HSL; all three
// interstitials should read as one system.
//
// No wordmark on either page on purpose. Both are reachable on customers' custom
// domains: the edge proxies /password/{code} and /warning through whatever
// hostname the visitor arrived on, and stamping Trims branding into a customer's
// namespace is the same leak serveLinkNotFound avoids by keeping custom-domain
// misses neutral.

const passwordPageCSS = `
:root { color-scheme: dark; }
* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px;
  background: #050507; color: #F4F4F5;
  font: 16px/1.6 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
.card {
  width: 100%; max-width: 25rem; padding: 32px;
  background: #0A0A0C; border: 1px solid rgba(255,255,255,0.09); border-radius: 14px;
}
.mark {
  width: 44px; height: 44px; margin-bottom: 20px; border-radius: 12px;
  display: flex; align-items: center; justify-content: center;
  background: rgba(99,102,241,0.12); border: 1px solid rgba(99,102,241,0.3);
}
h1 { font-size: 1.25rem; line-height: 1.3; font-weight: 600; letter-spacing: -0.01em; margin-bottom: 6px; }
.sub { font-size: 0.9375rem; color: #A1A1AA; margin-bottom: 24px; }
label { display: block; font-size: 0.8125rem; font-weight: 500; color: #A1A1AA; margin-bottom: 8px; }
input {
  width: 100%; padding: 11px 13px; font: inherit; font-size: 0.9375rem;
  background: #141416; color: #F4F4F5;
  border: 1px solid rgba(255,255,255,0.09); border-radius: 9px; outline: none;
  transition: border-color .15s ease, box-shadow .15s ease;
}
input::placeholder { color: #52525B; }
input:hover { border-color: rgba(255,255,255,0.15); }
input:focus { border-color: #6366F1; box-shadow: 0 0 0 3px rgba(99,102,241,0.25); }
/* Chrome paints autofilled fields near-white, which is unreadable here. */
input:-webkit-autofill, input:-webkit-autofill:hover, input:-webkit-autofill:focus {
  -webkit-text-fill-color: #F4F4F5; -webkit-box-shadow: 0 0 0 1000px #141416 inset; caret-color: #F4F4F5;
}
button {
  width: 100%; margin-top: 16px; padding: 11px 16px; font: inherit;
  font-size: 0.9375rem; font-weight: 500;
  background: #6366F1; color: #fff; border: 0; border-radius: 9px; cursor: pointer;
  transition: background .15s ease;
}
button:hover { background: #4F51E8; }
button:focus-visible { outline: 2px solid #6366F1; outline-offset: 3px; }
.error {
  display: flex; gap: 8px; align-items: flex-start;
  margin-bottom: 20px; padding: 10px 12px;
  background: rgba(248,113,113,0.1); border: 1px solid rgba(248,113,113,0.25);
  border-radius: 9px; font-size: 0.8125rem; line-height: 1.5; color: #FCA5A5;
}
.error svg { flex: 0 0 auto; margin-top: 3px; }
.hint { margin-top: 20px; font-size: 0.75rem; color: #52525B; text-align: center; }
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
`

const warningPageCSS = `
:root { color-scheme: dark; }
* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px;
  background: #050507; color: #F4F4F5;
  font: 16px/1.6 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
.card {
  width: 100%; max-width: 33rem; padding: 32px;
  background: #0A0A0C; border: 1px solid rgba(255,255,255,0.09); border-radius: 14px;
}
.mark {
  width: 44px; height: 44px; margin-bottom: 20px; border-radius: 12px;
  display: flex; align-items: center; justify-content: center;
  background: rgba(248,113,113,0.1); border: 1px solid rgba(248,113,113,0.25);
}
h1 { font-size: 1.375rem; line-height: 1.3; font-weight: 600; letter-spacing: -0.01em; margin-bottom: 8px; }
p { font-size: 0.9375rem; color: #A1A1AA; }
.reason {
  display: flex; gap: 8px; align-items: flex-start;
  margin-top: 20px; padding: 10px 12px;
  background: rgba(248,113,113,0.1); border: 1px solid rgba(248,113,113,0.25);
  border-radius: 9px; font-size: 0.8125rem; line-height: 1.5; color: #FCA5A5;
}
.reason svg { flex: 0 0 auto; margin-top: 3px; }
.field { margin-top: 12px; }
.field-label {
  font-size: 0.6875rem; font-weight: 600; letter-spacing: 0.06em;
  text-transform: uppercase; color: #52525B; margin-bottom: 6px;
}
.url {
  padding: 10px 12px; background: #141416;
  border: 1px solid rgba(255,255,255,0.06); border-radius: 9px;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 0.8125rem; line-height: 1.5; color: #A1A1AA; overflow-wrap: anywhere;
}
.actions { display: flex; flex-wrap: wrap; gap: 12px; margin-top: 24px; }
a {
  display: inline-block; padding: 10px 18px; border-radius: 9px; text-decoration: none;
  font-size: 0.9375rem; font-weight: 500;
  transition: background .15s ease, border-color .15s ease, color .15s ease;
}
a.safe { background: #6366F1; color: #fff; }
a.safe:hover { background: #4F51E8; }
a.proceed { border: 1px solid rgba(255,255,255,0.09); color: #71717A; }
a.proceed:hover { border-color: rgba(248,113,113,0.4); color: #FCA5A5; }
a:focus-visible { outline: 2px solid #6366F1; outline-offset: 3px; }
a.proceed:focus-visible { outline-color: #F87171; }
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
`

// Templates

// passwordPageData drives the password-protected link gate.
type passwordPageData struct {
	Code string // already validated against aliasRegex by the caller
	// Domain is the custom-domain hint (__d) carried through the form POST so
	// the alias resolves in the same namespace. Empty on the platform domain.
	Domain    string
	ShowError bool
	ErrorText string
	CSS       template.CSS
}

// warningPageData drives the flagged-destination interstitial.
type warningPageData struct {
	Reason     string // free-form threat label; escaped as HTML text
	URL        string // flagged destination; escaped as HTML text
	ProceedURL string // empty when the destination failed validation
	CSS        template.CSS
}

var passwordPageTmpl = template.Must(template.New("passwordPage").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<meta name="robots" content="noindex, nofollow">
<title>Protected link</title>
<style>{{.CSS}}</style>
</head>
<body>
<div class="card">
  <div class="mark" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="#818CF8" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
      <rect x="4" y="10" width="16" height="11" rx="2"></rect>
      <path d="M8 10V7a4 4 0 0 1 8 0v3"></path>
    </svg>
  </div>
  <h1>This link is protected</h1>
  <p class="sub">Enter the password you were given to continue.</p>
  {{if .ShowError}}<div class="error" role="alert">
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true">
      <circle cx="12" cy="12" r="9"></circle>
      <path d="M12 8v4"></path>
      <path d="M12 16h.01"></path>
    </svg>
    <span>{{.ErrorText}}</span>
  </div>{{end}}
  <form method="POST" action="/password/{{.Code}}{{if .Domain}}?__d={{.Domain}}{{end}}">
    <label for="password">Password</label>
    <input type="password" id="password" name="password" required autofocus
           autocomplete="current-password" placeholder="Enter password" />
    <button type="submit">Continue</button>
  </form>
  <p class="hint">Only the person who shared this link can give you the password.</p>
</div>
</body>
</html>`))

var warningPageTmpl = template.Must(template.New("warningPage").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Security warning</title>
<style>{{.CSS}}</style>
</head>
<body>
<div class="card">
  <div class="mark" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="#F87171" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
      <path d="M12 3l8 4v5c0 4.4-3.2 8.2-8 9-4.8-.8-8-4.6-8-9V7l8-4z"></path>
      <path d="M12 9v3.5"></path>
      <path d="M12 16h.01"></path>
    </svg>
  </div>
  <h1>This link may be dangerous</h1>
  <p>Our security systems flagged the destination as potentially harmful. It may
     host malware, attempt to steal your credentials, or impersonate a site you trust.</p>
  {{if .Reason}}<div class="reason" role="alert">
    <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" aria-hidden="true">
      <circle cx="12" cy="12" r="9"></circle>
      <path d="M12 8v4"></path>
      <path d="M12 16h.01"></path>
    </svg>
    <span>Detected threat: {{.Reason}}</span>
  </div>{{end}}
  {{if .URL}}<div class="field">
    <div class="field-label">Destination</div>
    <div class="url">{{.URL}}</div>
  </div>{{end}}
  <div class="actions">
    <a href="/" class="safe">Back to safety</a>
    {{if .ProceedURL}}<a href="{{.ProceedURL}}" class="proceed" rel="nofollow noopener noreferrer">Proceed Anyway</a>{{end}}
  </div>
</div>
</body>
</html>`))

// Renderers

// renderPasswordPageForDomain is renderPasswordPage with the __d domain hint
// preserved in the form action.
func renderPasswordPageForDomain(w http.ResponseWriter, code, domain string, status int, errText string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(status)
	data := passwordPageData{
		Code:      code,
		Domain:    domain,
		ShowError: errText != "",
		ErrorText: errText,
		CSS:       template.CSS(passwordPageCSS),
	}
	if err := passwordPageTmpl.Execute(w, data); err != nil {
		// zap.L() rather than the package logger: these renderers run in tests and
		// early in startup where the package logger may not be wired up yet.
		zap.L().Warn("render password page", zap.Error(err))
	}
}

// renderWarningPage writes the flagged-destination interstitial.
func renderWarningPage(w http.ResponseWriter, destURL, proceedURL, reason string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.WriteHeader(http.StatusOK)
	data := warningPageData{
		Reason:     reason,
		URL:        destURL,
		ProceedURL: proceedURL,
		CSS:        template.CSS(warningPageCSS),
	}
	if err := warningPageTmpl.Execute(w, data); err != nil {
		zap.L().Warn("render warning page", zap.Error(err))
	}
}

// Dead short link.
//
// A miss answers 404 here, on the first response, rather than redirecting to the
// frontend's /link/not-found. A probe that does not follow redirects would
// otherwise see a 302 and conclude the site has no real 404, and agent crawlers
// read the first response. Answering in place also keeps <host>/<code> in the
// address bar, because the edge proxies short links, and saves a round trip.
//
// The frontend route stays. It is still linked from elsewhere and is still what a
// direct hit on /link/not-found renders.
//
// Custom domains get a neutral body with no TRIMS branding and no recovery links,
// for the reason given at the top of this file: a customer's visitor must not be
// shown our marketing inside their namespace. Their own not_found_url is honoured
// before this is reached.

const linkNotFoundCSS = `
:root { color-scheme: dark; }
* { box-sizing: border-box; margin: 0; padding: 0; }
body {
  min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px;
  background: #050507; color: #F4F4F5;
  font: 16px/1.6 ui-sans-serif, system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
  -webkit-font-smoothing: antialiased;
}
.card { width: 100%; max-width: 30rem; text-align: center; }
.mark {
  width: 44px; height: 44px; margin: 0 auto 20px; border-radius: 9999px;
  display: flex; align-items: center; justify-content: center;
  border: 1px solid rgba(255,255,255,0.09);
}
h1 { font-size: 1.375rem; line-height: 1.3; font-weight: 600; letter-spacing: -0.01em; margin-bottom: 8px; }
p { font-size: 0.9375rem; color: #A1A1AA; }
p + p { margin-top: 6px; }
.code {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  color: #F4F4F5; overflow-wrap: anywhere;
}
.actions { display: flex; flex-wrap: wrap; gap: 12px; justify-content: center; margin-top: 26px; }
a.btn {
  display: inline-block; padding: 10px 18px; border-radius: 9px; text-decoration: none;
  font-size: 0.9375rem; font-weight: 500;
  transition: background .15s ease, border-color .15s ease, color .15s ease;
}
a.primary { background: #6366F1; color: #fff; }
a.primary:hover { background: #4F51E8; }
a.secondary { border: 1px solid rgba(255,255,255,0.09); color: #F4F4F5; }
a.secondary:hover { border-color: rgba(255,255,255,0.24); }
a.btn:focus-visible { outline: 2px solid #6366F1; outline-offset: 3px; }
/* Machine-readable recovery routes, kept quiet so they do not compete with the
   two actions a person actually wants. */
.discover { margin-top: 22px; font-size: 0.75rem; color: #52525B; }
.discover a { color: #71717A; }
@media (prefers-reduced-motion: reduce) { * { transition: none !important; } }
`

// linkNotFoundData drives the dead-link 404.
type linkNotFoundData struct {
	// Alias is attacker-supplied and bounded by the caller. Rendered in HTML text
	// context, so html/template escapes it.
	Alias string
	// Branded is false on a customer's custom domain, which suppresses our name and
	// our recovery links.
	Branded bool
	CSS     template.CSS
}

var linkNotFoundTmpl = template.Must(template.New("linkNotFound").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex, nofollow">
<title>Link not found</title>
<style>{{.CSS}}</style>
</head>
<body>
<div class="card">
  <div class="mark" aria-hidden="true">
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="#71717A" stroke-width="2" stroke-linecap="round">
      <path d="M9 15l6-6"></path>
      <path d="M11 6l.5-.5a4.95 4.95 0 017 7l-.5.5"></path>
      <path d="M13 18l-.5.5a4.95 4.95 0 01-7-7l.5-.5"></path>
    </svg>
  </div>
  <h1>This link doesn&#39;t exist</h1>
  {{if .Alias}}<p>No link was found for <span class="code">/{{.Alias}}</span>.</p>
  {{else}}<p>We couldn&#39;t find that link.</p>{{end}}
  <p>It may have been deleted, or the address may have a typo.</p>
  {{if .Branded}}<div class="actions">
    <a class="btn primary" href="/">Go to TRIMS</a>
    <a class="btn secondary" href="/signup">Create your own short links</a>
  </div>
  <p class="discover">
    Looking for something specific? Try the
    <a href="/docs">documentation</a>, the <a href="/sitemap.xml">sitemap</a>, or
    <a href="/llms.txt">llms.txt</a>.
  </p>{{end}}
</div>
</body>
</html>`))

// linkNotFoundMarkdown is the text/markdown representation of the same response.
//
// Built as a string rather than a template because markdown has no escaping context
// to get right: the alias is already constrained to [A-Za-z0-9_-] by the caller, and
// it is wrapped in a code span.
func linkNotFoundMarkdown(alias string, branded bool) string {
	var b strings.Builder
	b.WriteString("# 404: Link not found\n\n")
	if alias != "" {
		b.WriteString("No short link exists for `/" + alias + "`. ")
	} else {
		b.WriteString("That short link does not exist. ")
	}
	b.WriteString("It may have been deleted or the address may contain a typo.\n")
	if branded {
		b.WriteString("\n## Where to look next\n\n")
		b.WriteString("- [TRIMS home](https://trims.app/)\n")
		b.WriteString("- [Documentation](https://trims.app/docs)\n")
		b.WriteString("- [Sitemap](https://trims.app/sitemap.xml)\n")
		b.WriteString("- [LLM discovery](https://trims.app/llms.txt)\n")
		b.WriteString("- [OpenAPI specification](https://trims.app/openapi.json)\n")
	}
	return b.String()
}

// renderLinkNotFound writes the 404 for an unresolvable short code.
//
// Negotiates markdown so an agent gets a parseable body from the same URL a browser
// gets the page from, and sets Vary: Accept so a shared cache cannot serve one
// representation to a client that asked for the other.
func renderLinkNotFound(w http.ResponseWriter, r *http.Request, alias string, branded bool) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Add("Vary", "Accept")

	if prefersMarkdown(r.Header.Get("Accept")) {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		if _, err := w.Write([]byte(linkNotFoundMarkdown(alias, branded))); err != nil {
			zap.L().Warn("write link-not-found markdown", zap.Error(err))
		}
		return
	}

	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	data := linkNotFoundData{Alias: alias, Branded: branded, CSS: template.CSS(linkNotFoundCSS)}
	if err := linkNotFoundTmpl.Execute(w, data); err != nil {
		zap.L().Warn("render link-not-found page", zap.Error(err))
	}
}
