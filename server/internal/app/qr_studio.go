package app

// QR Studio: styled QR rendering, per-link saved designs, presets and scan analytics.
//
// Rendering is done by the qr-service sidecar (qr-service/, Node, 127.0.0.1:8090),
// which uses the same qr-code-styling library as the dashboard preview and decodes
// every image with ZXing before returning it. This file owns everything the
// sidecar must not: authentication, plan gates, rate limits, link ownership, the
// encoded URL, remote logo fetching (through the SSRF-guarded client), persistence
// and the image cache.
//
// Routes (all under /api/qr/):
//
//   GET    /api/qr/presets                    preset catalogue (public)
//   GET    /api/qr/presets/custom?workspace=  saved workspace presets
//   POST   /api/qr/presets/custom             save a preset            (Pro)
//   DELETE /api/qr/presets/custom/{id}
//   GET    /api/qr/{code}                     saved design as an image (public, embeddable)
//   POST   /api/qr/{code}                     render a custom design   (owner, Pro)
//   GET    /api/qr/{code}/design              saved design JSON        (owner)
//   PUT    /api/qr/{code}/design              save the design          (editor, Pro)
//   DELETE /api/qr/{code}/design              back to default          (editor)
//   GET    /api/qr/{code}/analytics?days=     scans vs clicks, device, country, daily

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	qrcode "github.com/skip2/go-qrcode"
	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/byte-way/trims/server/internal/security"
)

const (
	qrStudioVersion       = "1"
	qrStudioMaxLogoBytes  = 2 * 1024 * 1024
	qrImageCacheTTL       = 24 * time.Hour
	qrImageCacheMaxBytes  = 1 << 20
	qrFreeRenderPerMinute = 60
	// Not unlimited: rendering is CPU-bound on a shared host, so one account must
	// not be able to starve everyone else. Generous enough for any real embed.
	qrPaidRenderPerMinute = 600
)

var (
	qrServiceURL   = strings.TrimRight(firstNonEmpty(os.Getenv("QR_SERVICE_URL"), "http://127.0.0.1:8090"), "/")
	qrServiceToken = os.Getenv("QR_SERVICE_TOKEN")
	qrServiceHTTP  = &http.Client{Timeout: 25 * time.Second}
	qrLogoHTTP     = security.NewSafeHTTPClient(8 * time.Second)

	qrPresetCacheMu sync.Mutex
	qrPresetCache   []byte
	qrPresetCacheAt time.Time
)

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// qrDesignKeys is the allow-list of design fields stored and forwarded. Anything
// else in a request body is dropped, so the sidecar never sees fields this
// backend has not reviewed, and `url` can never be chosen by the caller.
var qrDesignKeys = map[string]bool{
	"preset": true, "primary_color": true, "secondary_color": true,
	"size": true, "margin": true, "shape": true, "scale": true, "format": true,
	"error_correction": true,
	"dot_style":        true, "dot_color": true, "dot_gradient": true,
	"corner_square_style": true, "corner_square_color": true,
	"corner_dot_style": true, "corner_dot_color": true,
	"background_color": true, "background_gradient": true, "background_transparent": true,
	"logo_url": true, "brand_logo": true, "logo_size": true, "logo_margin": true, "logo_background": true,
}

func cleanQRDesign(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if qrDesignKeys[k] && v != nil {
			out[k] = v
		}
	}
	return out
}

// Link resolution

type qrLink struct {
	ID          string
	ShortCode   string
	Slug        string
	WorkspaceID string
	Host        string
}

// ScanURL is what the image encodes: the /q/ form, so every scan is recorded with
// channel='qr'. It is always the link's own host, so a code for a custom-domain
// link carries the customer's brand.
func (l *qrLink) ScanURL() string {
	if l.Host != "" {
		return fmt.Sprintf("https://%s/q/%s", l.Host, l.Slug)
	}
	return fmt.Sprintf("%s/q/%s", strings.TrimRight(cfg.BaseURL, "/"), l.Slug)
}

// lookupQRLink accepts the short_code, or the alias of a platform-domain link.
// Aliases on custom domains are not unique across domains, so they are not
// resolvable from a bare path segment; the dashboard always sends short_code.
func lookupQRLink(ctx context.Context, code string) (*qrLink, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	l := &qrLink{}
	err := db.Pool.QueryRow(dbCtx,
		`SELECT l.id::text, l.short_code, COALESCE(NULLIF(l.alias,''), l.short_code),
		        COALESCE(l.workspace_id::text,''), COALESCE(d.domain,'')
		   FROM links l
		   LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		  WHERE l.deleted_at IS NULL
		    AND (l.short_code = $1 OR (l.alias = $1 AND l.domain_id IS NULL))
		  ORDER BY (l.short_code = $1) DESC
		  LIMIT 1`, code).Scan(&l.ID, &l.ShortCode, &l.Slug, &l.WorkspaceID, &l.Host)
	if err != nil {
		return nil, err
	}
	return l, nil
}

// qrPlanAllows reports whether the link's workspace has the QR feature. Errors
// count as "no": a plan lookup failure must not unlock a paid feature.
func qrPlanAllows(ctx context.Context, l *qrLink, userID string) bool {
	var plan saas.Plan
	var err error
	if l.WorkspaceID != "" {
		plan, err = saas.GetWorkspacePlan(ctx, l.WorkspaceID)
	} else {
		plan, err = saas.GetUserPlan(ctx, userID)
	}
	return err == nil && saas.HasFeature(plan, saas.FeatureQRCode)
}

// requireQRLinkWrite authorises a state-changing call on a link's design:
// the caller must be able to access the link and hold editor+ in its workspace.
func requireQRLinkWrite(w http.ResponseWriter, r *http.Request, l *qrLink) (string, bool) {
	userID := verifyOwnership(w, r, l.ShortCode)
	if userID == "" {
		return "", false
	}
	if l.WorkspaceID != "" && !requireWorkspaceAccess(w, r, l.WorkspaceID, userID) {
		return "", false
	}
	return userID, true
}

// Sidecar client

type qrRenderError struct {
	Status  int
	Message string
	Code    string
}

func qrServiceRequest(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, qrServiceURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if qrServiceToken != "" {
		req.Header.Set("X-QR-Service-Token", qrServiceToken)
	}
	return qrServiceHTTP.Do(req)
}

// qrRender sends a fully-resolved payload to the sidecar. Validation errors from
// the sidecar (422: bad field, unscannable design, oversized logo) are returned
// with their message so the caller can show it; anything else is a 502/503.
func qrRender(ctx context.Context, payload map[string]any) ([]byte, string, *qrRenderError) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, "", &qrRenderError{500, "failed to encode design", "internal"}
	}
	resp, err := qrServiceRequest(ctx, http.MethodPost, "/render", body)
	if err != nil {
		logger.Warn("qr-service unreachable", zap.Error(err))
		return nil, "", &qrRenderError{503, "QR renderer is unavailable, try again shortly", "renderer_unavailable"}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, "", &qrRenderError{502, "QR renderer returned an incomplete image", "renderer_error"}
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		_ = json.Unmarshal(data, &e)
		switch resp.StatusCode {
		case 422:
			return nil, "", &qrRenderError{422, e.Error, e.Code}
		case 503, 504:
			return nil, "", &qrRenderError{503, "QR renderer is busy, try again shortly", "renderer_busy"}
		}
		logger.Error("qr-service error", zap.Int("status", resp.StatusCode), zap.String("body", e.Error))
		return nil, "", &qrRenderError{502, "QR renderer failed", "renderer_error"}
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func writeQRRenderError(w http.ResponseWriter, e *qrRenderError) {
	if e.Status == 503 {
		w.Header().Set("Retry-After", "5")
	}
	jsonResponse(w, map[string]any{"error": e.Message, "message": e.Message, "code": e.Code}, e.Status)
}

// Logos

var qrAllowedLogoTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/webp": true, "image/svg+xml": true}

// resolveQRLogo turns logo_url into a data URI the sidecar accepts.
//
//   - data: URIs are passed through (the sidecar validates type and size).
//   - https URLs are fetched once, here, through the SSRF-guarded client, and the
//     bytes are stored. Rendering never fetches remotely, so a saved code does not
//     break when the logo's host moves, and render cannot be used as a proxy.
func resolveQRLogo(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "data:") {
		if len(raw) > qrStudioMaxLogoBytes*4/3+128 {
			return "", errors.New("logo must be 2 MB or smaller")
		}
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("logo_url must be an https URL or an uploaded image")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", errors.New("logo_url is not a valid URL")
	}
	req.Header.Set("Accept", "image/png,image/jpeg,image/webp,image/svg+xml")
	req.Header.Set("User-Agent", "TrimsQR/1.0 (+https://trims.app)")
	resp, err := qrLogoHTTP.Do(req)
	if err != nil {
		return "", errors.New("could not download the logo")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("logo URL returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, qrStudioMaxLogoBytes+1))
	if err != nil {
		return "", errors.New("could not download the logo")
	}
	if len(data) > qrStudioMaxLogoBytes {
		return "", errors.New("logo must be 2 MB or smaller")
	}
	ct := strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))
	sniffed := http.DetectContentType(data)
	switch {
	case qrAllowedLogoTypes[sniffed]:
		ct = sniffed
	case ct == "image/svg+xml" && bytes.Contains(bytes.ToLower(data[:min(len(data), 1024)]), []byte("<svg")):
		// DetectContentType reports SVG as text/xml; trust the header only when the
		// body really starts like an SVG.
	default:
		return "", errors.New("logo must be a PNG, JPEG, WebP or SVG image")
	}
	return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(data), nil
}

// Persistence

// loadQRDesign returns the saved design with its logo re-attached, or nil when the
// link has none.
func loadQRDesign(ctx context.Context, linkID string) (map[string]any, time.Time, error) {
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	var raw []byte
	var logo *string
	var updated time.Time
	err := db.Pool.QueryRow(dbCtx,
		`SELECT design, logo_data, updated_at FROM link_qr_designs WHERE link_id = $1`, linkID).Scan(&raw, &logo, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	d := map[string]any{}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, time.Time{}, err
	}
	if logo != nil && *logo != "" {
		d["logo_url"] = *logo
	}
	return d, updated, nil
}

// Image cache

func qrPayloadHash(payload map[string]any) string {
	b, _ := json.Marshal(payload) // map keys marshal sorted, so this is stable
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func qrCacheGet(ctx context.Context, key string) ([]byte, string, bool) {
	v, err := cache.GetString(ctx, "qr:img:"+key)
	if err != nil || v == "" {
		return nil, "", false
	}
	ct, b64, ok := strings.Cut(v, "|")
	if !ok {
		return nil, "", false
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, "", false
	}
	return data, ct, true
}

func qrCacheSet(ctx context.Context, key, ct string, data []byte) {
	if len(data) > qrImageCacheMaxBytes {
		return
	}
	_ = cache.SetEx(ctx, "qr:img:"+key, ct+"|"+base64.StdEncoding.EncodeToString(data), qrImageCacheTTL)
}

func writeQRImage(w http.ResponseWriter, r *http.Request, data []byte, ct, etag string, public bool) {
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Trims-QR-Version", qrStudioVersion)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.HasPrefix(ct, "image/svg") {
		// An SVG served from the API origin must not be able to run anything if
		// opened directly.
		w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox")
	}
	if public {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		// securityHeaders sets same-origin globally, which would stop the image
		// loading in an <img> on any other site, which is what this route is for.
		// No Access-Control-Allow-Origin override: <img> embedding needs none, and
		// a "*" here would break the dashboard's credentialed fetches, which rely
		// on the CORS middleware echoing the exact frontend origin.
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	} else {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	if etag != "" {
		w.Header().Set("ETag", `"`+etag[:32]+`"`)
		if inm := r.Header.Get("If-None-Match"); inm != "" && strings.Contains(inm, etag[:32]) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

// Rate limiting

func qrRateLimited(w http.ResponseWriter, r *http.Request, key string, limit int) bool {
	if redisRateLimit(r.Context(), "qr:rl:"+key, limit, time.Minute) {
		return false
	}
	w.Header().Set("Retry-After", "60")
	errorResponse(w, "Too many QR requests, slow down", http.StatusTooManyRequests)
	return true
}

// Router

// qrStudioRouter is mounted with auth.OptionalAuth: the image GET and the preset
// catalogue are public; every other route checks the user itself.
func qrStudioRouter(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/qr/"), "/")
	parts := strings.Split(rest, "/")
	switch {
	case rest == "presets":
		qrPresetsHandler(w, r)
		return
	case rest == "presets/custom" || strings.HasPrefix(rest, "presets/custom/"):
		qrCustomPresetsHandler(w, r, strings.TrimPrefix(strings.TrimPrefix(rest, "presets/custom"), "/"))
		return
	case rest == "" || len(parts) > 2:
		errorResponse(w, "Not found", 404)
		return
	}
	code := parts[0]
	if !aliasRegex.MatchString(code) || len(code) > maxAliasLength {
		errorResponse(w, "Link not found", 404)
		return
	}
	link, err := lookupQRLink(r.Context(), code)
	if errors.Is(err, pgx.ErrNoRows) {
		errorResponse(w, "Link not found", 404)
		return
	}
	if err != nil {
		logger.Error("qr: resolve link", zap.String("code", code), zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	}
	switch sub {
	case "":
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			qrPublicImageHandler(w, r, link)
		case http.MethodPost:
			qrCustomRenderHandler(w, r, link)
		default:
			errorResponse(w, "Method not allowed", 405)
		}
	case "design":
		qrDesignHandler(w, r, link)
	case "analytics":
		qrAnalyticsHandler(w, r, link)
	default:
		errorResponse(w, "Not found", 404)
	}
}

// Output formats and the size range the QR sidecar renders (qr-service/render.mjs
// FORMATS and LIMITS.minSize/maxSize).
var qrPublicFormats = map[string]bool{"png": true, "svg": true, "webp": true, "jpeg": true}

const (
	qrPublicMinSize = 100
	qrPublicMaxSize = 2000
)

// applyQRPublicParams copies the public image's format and size query parameters into
// design, in canonical form.
//
// Both go into the image cache key, so they must be canonical: the renderer clamps
// size to 100..2000 and refuses other formats. Hashing raw values would make
// ?size=2001, 2002, ... each a cache miss and a full render of the same 2000 px image,
// so anyone holding a short code could keep the renderer busy and fill the image
// cache.
func applyQRPublicParams(design map[string]any, q url.Values) error {
	if f := strings.ToLower(strings.TrimSpace(q.Get("format"))); f != "" {
		if !qrPublicFormats[f] {
			return errors.New("format must be png, svg, webp or jpeg")
		}
		design["format"] = f
	}
	if s := q.Get("size"); s != "" {
		if n, err := strconv.Atoi(s); err == nil {
			design["size"] = min(qrPublicMaxSize, max(qrPublicMinSize, n))
		}
	}
	return nil
}

// GET /api/qr/{code}: the link's saved design (or the default) as an image.
//
// Public on purpose: it exists to be embedded in <img> tags, emails and print
// pipelines. It reveals nothing a scan of the code would not.
// Query: format=png|svg|webp|jpeg, size=100..2000.
func qrPublicImageHandler(w http.ResponseWriter, r *http.Request, link *qrLink) {
	ctx := r.Context()
	paid := qrPlanAllows(ctx, link, "")
	limit := qrFreeRenderPerMinute
	if paid {
		limit = qrPaidRenderPerMinute
	}
	if qrRateLimited(w, r, "pub:"+getClientIP(r), limit) {
		return
	}

	design := map[string]any{}
	// Saved styling is a paid feature; a downgraded workspace's codes still
	// render (and still scan) in the default style.
	if paid {
		saved, _, err := loadQRDesign(ctx, link.ID)
		if err != nil {
			logger.Error("qr: load design", zap.String("link", link.ID), zap.Error(err))
		} else if saved != nil {
			design = saved
		}
	}
	if err := applyQRPublicParams(design, r.URL.Query()); err != nil {
		errorResponse(w, err.Error(), 400)
		return
	}
	design["scale"] = 1
	if _, ok := design["format"]; !ok {
		design["format"] = "png"
	}
	design["url"] = link.ScanURL()

	key := qrPayloadHash(design)
	if data, ct, ok := qrCacheGet(ctx, key); ok {
		writeQRImage(w, r, data, ct, key, true)
		return
	}
	// A cache miss is what costs a sidecar render. Canonical parameters still leave
	// about 7,600 distinct (size, format) keys per link, and the per-IP limit above
	// does not stop many IPs, so misses are also capped per link. Past the cap the
	// embed gets the plain fallback PNG, which is local and cheap, instead of a render.
	if !redisRateLimit(ctx, "qr:miss:"+link.ID, qrPublicMissesPerMinute, time.Minute) {
		if writeQRFallbackPNG(w, link) {
			return
		}
		w.Header().Set("Retry-After", "60")
		errorResponse(w, "Too many QR requests, slow down", http.StatusTooManyRequests)
		return
	}
	data, ct, rerr := qrRender(ctx, design)
	if rerr != nil {
		// The embed must not go blank because the sidecar is restarting: fall back
		// to a plain, always-scannable PNG, briefly cached.
		if rerr.Status == 503 && writeQRFallbackPNG(w, link) {
			return
		}
		writeQRRenderError(w, rerr)
		return
	}
	qrCacheSet(ctx, key, ct, data)
	writeQRImage(w, r, data, ct, key, true)
}

// qrPublicMissesPerMinute caps sidecar renders per link on the public image route
// (cache misses only; cache hits are not counted). An embed asks for the same size
// again and again, so real traffic is almost all hits.
const qrPublicMissesPerMinute = 60

// writeQRFallbackPNG writes the plain, always-scannable default PNG for a link,
// briefly cached. Reports whether it wrote one.
func writeQRFallbackPNG(w http.ResponseWriter, link *qrLink) bool {
	png, err := qrcode.Encode(link.ScanURL(), qrcode.High, 512)
	if err != nil {
		return false
	}
	w.Header().Set("X-Trims-QR-Fallback", "1")
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Trims-QR-Version", qrStudioVersion)
	w.Header().Set("Cache-Control", "public, max-age=60")
	w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
	_, _ = w.Write(png)
	return true
}

// POST /api/qr/{code}: render an arbitrary design for this link. Used by the
// studio's preview and download. Does not save anything.
func qrCustomRenderHandler(w http.ResponseWriter, r *http.Request, link *qrLink) {
	ctx := r.Context()
	userID := verifyOwnership(w, r, link.ShortCode)
	if userID == "" {
		return
	}
	if !qrPlanAllows(ctx, link, userID) {
		saas.WriteUpgradeRequired(w, saas.FeatureQRCode, saas.UpgradeMessage(saas.FeatureQRCode, "Custom QR codes"))
		return
	}
	if qrRateLimited(w, r, "user:"+userID, qrPaidRenderPerMinute) {
		return
	}
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
		errorResponse(w, "Invalid JSON body", 400)
		return
	}
	design := cleanQRDesign(body)
	// The studio sends logo_url:"saved" to mean "the logo stored with this link",
	// so the preview loop does not re-upload a 2 MB image every 300 ms.
	if s, _ := design["logo_url"].(string); s == "saved" {
		delete(design, "logo_url")
		if saved, _, err := loadQRDesign(ctx, link.ID); err == nil && saved != nil {
			if l, ok := saved["logo_url"].(string); ok {
				design["logo_url"] = l
			}
		}
	}
	if s, _ := design["logo_url"].(string); s != "" {
		logo, err := resolveQRLogo(ctx, s)
		if err != nil {
			jsonResponse(w, map[string]any{"error": err.Error(), "message": err.Error(), "code": "invalid_logo"}, 422)
			return
		}
		design["logo_url"] = logo
	}
	design["url"] = link.ScanURL()
	data, ct, rerr := qrRender(ctx, design)
	if rerr != nil {
		writeQRRenderError(w, rerr)
		return
	}
	if r.URL.Query().Get("download") == "1" {
		ext := strings.TrimPrefix(strings.SplitN(ct, "+", 2)[0], "image/")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trims-%s.%s"`, link.Slug, ext))
	}
	writeQRImage(w, r, data, ct, "", false)
}

// /api/qr/{code}/design: GET (any member), PUT (editor+, Pro), DELETE (editor+).
func qrDesignHandler(w http.ResponseWriter, r *http.Request, link *qrLink) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		if verifyOwnership(w, r, link.ShortCode) == "" {
			return
		}
		d, updated, err := loadQRDesign(ctx, link.ID)
		if err != nil {
			logger.Error("qr: load design", zap.Error(err))
			errorResponse(w, "Database error", 500)
			return
		}
		hasLogo := false
		if d != nil {
			if l, _ := d["logo_url"].(string); strings.HasPrefix(l, "data:") {
				// The image itself is not echoed back on every load. The studio uses
				// logo_url:"saved" to refer to it.
				d["logo_url"] = "saved"
				hasLogo = true
			}
		}
		resp := map[string]any{
			"design":     d,
			"saved":      d != nil,
			"has_logo":   hasLogo,
			"scan_url":   link.ScanURL(),
			"short_code": link.ShortCode,
			"slug":       link.Slug,
			"image_url":  "/api/qr/" + link.ShortCode,
		}
		if d != nil {
			resp["updated_at"] = updated
		}
		jsonResponse(w, resp, 200)

	case http.MethodPut:
		userID, ok := requireQRLinkWrite(w, r, link)
		if !ok {
			return
		}
		if !qrPlanAllows(ctx, link, userID) {
			saas.WriteUpgradeRequired(w, saas.FeatureQRCode, saas.UpgradeMessage(saas.FeatureQRCode, "Custom QR codes"))
			return
		}
		var body map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		design := cleanQRDesign(body)
		delete(design, "format")
		delete(design, "scale")

		// Logo: keep, replace or remove.
		var logoData *string
		keepLogo := false
		if s, _ := design["logo_url"].(string); s == "saved" {
			keepLogo = true
		} else if s != "" {
			logo, err := resolveQRLogo(ctx, s)
			if err != nil {
				jsonResponse(w, map[string]any{"error": err.Error(), "message": err.Error(), "code": "invalid_logo"}, 422)
				return
			}
			logoData = &logo
		}
		delete(design, "logo_url")

		// A design is only stored if it scans. Verify with the logo in play.
		check := map[string]any{}
		for k, v := range design {
			check[k] = v
		}
		if logoData != nil {
			check["logo_url"] = *logoData
		} else if keepLogo {
			if saved, _, err := loadQRDesign(ctx, link.ID); err == nil && saved != nil {
				if l, ok := saved["logo_url"].(string); ok {
					check["logo_url"] = l
				}
			}
		}
		check["url"] = link.ScanURL()
		check["format"] = "svg"
		if _, _, rerr := qrRender(ctx, check); rerr != nil {
			writeQRRenderError(w, rerr)
			return
		}

		raw, _ := json.Marshal(design)
		if len(raw) > 16384 {
			errorResponse(w, "Design is too large", 400)
			return
		}
		dbCtx, cancel := db.WithTimeout(ctx)
		defer cancel()
		var wsID *string
		if link.WorkspaceID != "" {
			wsID = &link.WorkspaceID
		}
		_, err := db.Pool.Exec(dbCtx,
			`INSERT INTO link_qr_designs (link_id, workspace_id, design, logo_data, updated_by, created_at, updated_at)
			 VALUES ($1, $2::uuid, $3::jsonb, $4, $5::uuid, NOW(), NOW())
			 ON CONFLICT (link_id) DO UPDATE SET
			     design     = EXCLUDED.design,
			     logo_data  = CASE WHEN $6 THEN link_qr_designs.logo_data ELSE EXCLUDED.logo_data END,
			     updated_by = EXCLUDED.updated_by,
			     updated_at = NOW()`,
			link.ID, wsID, string(raw), logoData, userID, keepLogo)
		if err != nil {
			logger.Error("qr: save design", zap.String("link", link.ID), zap.Error(err))
			errorResponse(w, "Failed to save design", 500)
			return
		}
		// Mirror into the link's primary /qr list row (one way only).
		syncPrimaryQRCodeRow(ctx, link, design, logoData, keepLogo)
		jsonResponse(w, map[string]any{"success": true, "saved": true, "image_url": "/api/qr/" + link.ShortCode}, 200)

	case http.MethodDelete:
		if _, ok := requireQRLinkWrite(w, r, link); !ok {
			return
		}
		dbCtx, cancel := db.WithTimeout(ctx)
		defer cancel()
		if _, err := db.Pool.Exec(dbCtx, `DELETE FROM link_qr_designs WHERE link_id = $1`, link.ID); err != nil {
			errorResponse(w, "Failed to reset design", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true, "saved": false}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// GET /api/qr/presets: proxied from the sidecar, cached in process for ten
// minutes. The catalogue only changes with a deploy.
func qrPresetsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	qrPresetCacheMu.Lock()
	cached, at := qrPresetCache, qrPresetCacheAt
	qrPresetCacheMu.Unlock()
	if cached == nil || time.Since(at) > 10*time.Minute {
		resp, err := qrServiceRequest(r.Context(), http.MethodGet, "/presets", nil)
		if err == nil && resp.StatusCode == http.StatusOK {
			b, rerr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			if rerr == nil {
				cached = b
				qrPresetCacheMu.Lock()
				qrPresetCache, qrPresetCacheAt = b, time.Now()
				qrPresetCacheMu.Unlock()
			}
		} else if resp != nil {
			resp.Body.Close()
		}
	}
	if cached == nil {
		writeQRRenderError(w, &qrRenderError{503, "QR presets are unavailable, try again shortly", "renderer_unavailable"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=600")
	_, _ = w.Write(cached)
}

// /api/qr/presets/custom[/{id}]: named designs saved to a workspace.
func qrCustomPresetsHandler(w http.ResponseWriter, r *http.Request, id string) {
	ctx := r.Context()
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	switch {
	case r.Method == http.MethodGet && id == "":
		wsID := strings.TrimSpace(r.URL.Query().Get("workspace"))
		if wsID == "" {
			errorResponse(w, "workspace parameter required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, wsID, userID) {
			return
		}
		rows, err := db.Pool.Query(dbCtx,
			`SELECT id::text, name, design, logo_data IS NOT NULL, created_at
			   FROM qr_design_presets WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT 100`, wsID)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var pid, name string
			var raw []byte
			var hasLogo bool
			var created time.Time
			if rows.Scan(&pid, &name, &raw, &hasLogo, &created) != nil {
				continue
			}
			d := map[string]any{}
			_ = json.Unmarshal(raw, &d)
			items = append(items, map[string]any{"id": pid, "name": name, "design": d, "has_logo": hasLogo, "created_at": created})
		}
		jsonResponse(w, map[string]any{"presets": items}, 200)

	case r.Method == http.MethodPost && id == "":
		var body struct {
			WorkspaceID string         `json:"workspace_id"`
			Name        string         `json:"name"`
			Design      map[string]any `json:"design"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&body); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		body.Name = strings.TrimSpace(body.Name)
		if body.WorkspaceID == "" || body.Name == "" || len([]rune(body.Name)) > 60 {
			errorResponse(w, "workspace_id and a name of 1-60 characters are required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, body.WorkspaceID, userID) {
			return
		}
		plan, err := saas.GetWorkspacePlan(ctx, body.WorkspaceID)
		if err != nil || !saas.HasFeature(plan, saas.FeatureQRCode) {
			saas.WriteUpgradeRequired(w, saas.FeatureQRCode, saas.UpgradeMessage(saas.FeatureQRCode, "Custom QR presets"))
			return
		}
		design := cleanQRDesign(body.Design)
		delete(design, "format")
		delete(design, "scale")
		// Presets store logos only as uploads or brand marks; "saved" refers to a
		// link's logo and has no meaning outside that link.
		var logo *string
		if s, _ := design["logo_url"].(string); s != "" && s != "saved" {
			l, lerr := resolveQRLogo(ctx, s)
			if lerr != nil {
				jsonResponse(w, map[string]any{"error": lerr.Error(), "message": lerr.Error(), "code": "invalid_logo"}, 422)
				return
			}
			logo = &l
		}
		delete(design, "logo_url")
		raw, _ := json.Marshal(design)
		if len(raw) > 16384 {
			errorResponse(w, "Design is too large", 400)
			return
		}
		var pid string
		err = db.Pool.QueryRow(dbCtx,
			`INSERT INTO qr_design_presets (workspace_id, name, design, logo_data, created_by)
			 VALUES ($1, $2, $3::jsonb, $4, $5::uuid) RETURNING id::text`,
			body.WorkspaceID, body.Name, string(raw), logo, userID).Scan(&pid)
		if err != nil {
			if strings.Contains(err.Error(), "idx_qr_design_presets_name") {
				errorResponse(w, "A preset with that name already exists", 409)
				return
			}
			logger.Error("qr: save preset", zap.Error(err))
			errorResponse(w, "Failed to save preset", 500)
			return
		}
		jsonResponse(w, map[string]any{"id": pid, "name": body.Name, "design": design, "has_logo": logo != nil}, 201)

	case r.Method == http.MethodGet && strings.HasSuffix(id, "/logo"):
		// The preset's uploaded logo, so applying it in the studio can show it.
		pid := strings.TrimSuffix(id, "/logo")
		if !isUUID(pid) {
			errorResponse(w, "Preset not found", 404)
			return
		}
		var wsID string
		var logo *string
		if err := db.Pool.QueryRow(dbCtx, `SELECT workspace_id::text, logo_data FROM qr_design_presets WHERE id = $1`, pid).Scan(&wsID, &logo); err != nil {
			errorResponse(w, "Preset not found", 404)
			return
		}
		if !requireWorkspaceAccess(w, r, wsID, userID) {
			return
		}
		jsonResponse(w, map[string]any{"logo_url": logo}, 200)

	case r.Method == http.MethodDelete && id != "":
		if !isUUID(id) {
			errorResponse(w, "Preset not found", 404)
			return
		}
		var wsID string
		if err := db.Pool.QueryRow(dbCtx, `SELECT workspace_id::text FROM qr_design_presets WHERE id = $1`, id).Scan(&wsID); err != nil {
			errorResponse(w, "Preset not found", 404)
			return
		}
		if !requireWorkspaceAccess(w, r, wsID, userID) {
			return
		}
		if _, err := db.Pool.Exec(dbCtx, `DELETE FROM qr_design_presets WHERE id = $1`, id); err != nil {
			errorResponse(w, "Failed to delete preset", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// GET /api/qr/{code}/analytics?days=30: scans next to clicks, plus the scan-only
// device, country and daily breakdowns. Bots are excluded throughout.
func qrAnalyticsHandler(w http.ResponseWriter, r *http.Request, link *qrLink) {
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	userID := verifyOwnership(w, r, link.ShortCode)
	if userID == "" {
		return
	}
	days := 30
	if v, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && v >= 1 && v <= 365 {
		days = v
	}
	// Same plan history clamp as every other analytics screen.
	hw := analyticsHistoryWindow(r.Context(), userID, link.WorkspaceID, days)
	days = hw.Days
	since := hw.Since
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	var scans, clicks, uniqueScans int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT COUNT(*) FILTER (WHERE channel = 'qr'),
		        COUNT(*) FILTER (WHERE channel <> 'qr'),
		        COUNT(DISTINCT ip) FILTER (WHERE channel = 'qr')
		   FROM analytics_events
		  WHERE short_code = $1 AND created_at >= $2 AND COALESCE(is_bot,false) = false`,
		link.ShortCode, since).Scan(&scans, &clicks, &uniqueScans); err != nil {
		logger.Error("qr analytics: totals", zap.Error(err))
		errorResponse(w, "Failed to load QR analytics", 500)
		return
	}

	group := func(col string, limit int) ([]map[string]any, error) {
		rows, err := db.Pool.Query(ctx,
			`SELECT COALESCE(NULLIF(lower(`+col+`),''),'unknown') AS k, COUNT(*)
			   FROM analytics_events
			  WHERE short_code = $1 AND created_at >= $2 AND channel = 'qr' AND COALESCE(is_bot,false) = false
			  GROUP BY 1 ORDER BY 2 DESC LIMIT `+strconv.Itoa(limit),
			link.ShortCode, since)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var k string
			var n int64
			if rows.Scan(&k, &n) == nil {
				out = append(out, map[string]any{"key": k, "count": n})
			}
		}
		return out, rows.Err()
	}
	devices, err := group("device", 10)
	if err != nil {
		errorResponse(w, "Failed to load QR analytics", 500)
		return
	}
	countries, err := group("country", 60)
	if err != nil {
		errorResponse(w, "Failed to load QR analytics", 500)
		return
	}
	osList, err := group("os", 10)
	if err != nil {
		errorResponse(w, "Failed to load QR analytics", 500)
		return
	}

	rows, err := db.Pool.Query(ctx,
		`SELECT to_char(date_trunc('day', created_at AT TIME ZONE 'UTC'), 'YYYY-MM-DD'),
		        COUNT(*) FILTER (WHERE channel = 'qr'),
		        COUNT(*) FILTER (WHERE channel <> 'qr')
		   FROM analytics_events
		  WHERE short_code = $1 AND created_at >= $2 AND COALESCE(is_bot,false) = false
		  GROUP BY 1 ORDER BY 1`, link.ShortCode, since)
	if err != nil {
		errorResponse(w, "Failed to load QR analytics", 500)
		return
	}
	defer rows.Close()
	byDay := map[string][2]int64{}
	for rows.Next() {
		var d string
		var s, c int64
		if rows.Scan(&d, &s, &c) == nil {
			byDay[d] = [2]int64{s, c}
		}
	}
	// Zero-filled so a chart does not draw a line straight across quiet days.
	series := make([]map[string]any, 0, days+1)
	for t := since.Truncate(24 * time.Hour); !t.After(time.Now().UTC()); t = t.AddDate(0, 0, 1) {
		d := t.Format("2006-01-02")
		v := byDay[d]
		series = append(series, map[string]any{"date": d, "scans": v[0], "clicks": v[1]})
	}

	var mobile, desktop, other int64
	for _, d := range devices {
		n := d["count"].(int64)
		switch d["key"] {
		case "mobile", "tablet", "phone", "smartphone":
			mobile += n
		case "desktop", "pc", "laptop":
			desktop += n
		default:
			other += n
		}
	}

	jsonResponse(w, map[string]any{
		"days":         days,
		"scans":        scans,
		"unique_scans": uniqueScans,
		"clicks":       clicks,
		"scan_share": func() float64 {
			if scans+clicks == 0 {
				return 0
			}
			return float64(scans) / float64(scans+clicks)
		}(),
		"devices":         devices,
		"device_split":    map[string]int64{"mobile": mobile, "desktop": desktop, "other": other},
		"os":              osList,
		"countries":       countries,
		"series":          series,
		"scan_url":        link.ScanURL(),
		"period_days":     hw.Days,
		"history_limited": hw.Limited,
	}, 200)
}
