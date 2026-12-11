package app

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/db"
	"github.com/byte-way/trims/server/internal/saas"
	"github.com/jackc/pgx/v5"
	qrcode "github.com/skip2/go-qrcode"
	"go.uber.org/zap"
)

func qrCodeHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	code := strings.TrimPrefix(r.URL.Path, "/api/urls/")
	code = strings.TrimSuffix(code, "/qr")
	if code == "" {
		errorResponse(w, "Link code required", 400)
		return
	}
	if verifyOwnership(w, r, code) == "" {
		return
	}
	userID, _ := ctx.Value(auth.UserIDKey).(string)
	plan, err := saas.GetUserPlan(ctx, userID)
	if err != nil {
		errorResponse(w, "Failed to validate subscription plan", 500)
		return
	}
	if !saas.HasFeature(plan, saas.FeatureQRCode) {
		saas.WriteUpgradeRequired(w, saas.FeatureQRCode, "QR codes are available on the Pro plan.")
		return
	}
	var exists bool
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()
	if err := db.Pool.QueryRow(dbCtx, `SELECT EXISTS(SELECT 1 FROM links WHERE short_code=$1 AND deleted_at IS NULL)`, code).Scan(&exists); err != nil {
		logger.Error("qr code db check", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	if !exists {
		errorResponse(w, "Link not found", 404)
		return
	}
	// Encode the /q/ scan URL, not the bare link, so a scan of an image from this
	// endpoint is recorded as a scan.
	target := fmt.Sprintf("%s/q/%s", strings.TrimRight(cfg.BaseURL, "/"), code)
	if l, lerr := lookupQRLink(ctx, code); lerr == nil {
		target = l.ScanURL()
	}
	png, err := qrcode.Encode(target, qrcode.High, 512)
	if err != nil {
		errorResponse(w, "Failed to generate QR code", 500)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(png)
}

// qrDesign is the styling half of a QR code, shared by create and update so the
// two paths cannot drift on defaults or validation.
//
// QuietZone and LogoSize are pointers because 0 is a legal value for both: a
// plain int could not tell "caller sent 0" apart from "caller omitted the field",
// and an update would reset an omitted field to zero.
type qrDesign struct {
	DotStyle             string `json:"dot_style"`
	EyeStyle             string `json:"eye_style"`
	ForegroundColor      string `json:"foreground_color"`
	BackgroundColor      string `json:"background_color"`
	LogoURL              string `json:"logo_url"`
	GradientEnabled      bool   `json:"gradient_enabled"`
	GradientStart        string `json:"gradient_start"`
	GradientEnd          string `json:"gradient_end"`
	ErrorCorrectionLevel string `json:"error_correction_level"`
	QuietZone            *int   `json:"quiet_zone"`
	LogoSize             *int   `json:"logo_size"`
	// Extra holds every option added after the flat columns (migration 085). nil
	// means the caller sent none, and an update then keeps the stored value, so a
	// client that predates the field cannot wipe it.
	Extra *qrDesignExtra `json:"design_extra"`
}

// qrDesignExtra is what the QR builder offers beyond the flat qr_codes columns:
// the rest of QR Studio's options. It is stored as one JSONB object
// (qr_codes.design_extra), so a new option is a field here rather than a
// migration.
//
// The struct is the allow-list. Unknown keys are dropped on decode, and clean()
// bounds every value before it is stored, because the builder hands these values
// straight to the renderer.
type qrDesignExtra struct {
	Shape                 string           `json:"shape,omitempty"`
	CornerDotStyle        string           `json:"corner_dot_style,omitempty"`
	CornerSquareColor     string           `json:"corner_square_color,omitempty"`
	CornerDotColor        string           `json:"corner_dot_color,omitempty"`
	GradientType          string           `json:"gradient_type,omitempty"`
	GradientRotation      *float64         `json:"gradient_rotation,omitempty"`
	GradientMid           string           `json:"gradient_mid,omitempty"`
	BackgroundTransparent bool             `json:"background_transparent,omitempty"`
	BackgroundGradient    *qrExtraGradient `json:"background_gradient,omitempty"`
	LogoMargin            *float64         `json:"logo_margin,omitempty"`
	LogoBackground        string           `json:"logo_background,omitempty"`
}

type qrExtraGradient struct {
	Type       string             `json:"type"`
	Rotation   float64            `json:"rotation"`
	ColorStops []qrExtraColorStop `json:"color_stops"`
}

type qrExtraColorStop struct {
	Offset float64 `json:"offset"`
	Color  string  `json:"color"`
}

// qrColorRe matches the colour forms the QR renderer accepts (qr-service
// render.mjs): #rgb, #rrggbb, #rrggbbaa, rgb() and rgba(). Nothing else may reach
// an SVG attribute.
var qrColorRe = regexp.MustCompile(`^(?i)(#(?:[0-9a-f]{3}|[0-9a-f]{6}|[0-9a-f]{8})|rgba?\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*(?:,\s*(?:0|1|0?\.\d+)\s*)?\))$`)

// qrMaxLogoMargin mirrors LIMITS.maxLogoMargin in qr-service render.mjs.
const qrMaxLogoMargin = 40

// clean validates and canonicalises the options. strict rejects the first bad
// value with an error (a request body). Lenient mode drops bad values one by one
// instead (the Studio sync, where the design is already saved and a partial copy
// beats none). Numbers are clamped or wrapped in both modes, as the renderer does.
func (e *qrDesignExtra) clean(strict bool) error {
	var firstErr error
	bad := func(field, msg string) {
		if strict && firstErr == nil {
			firstErr = fmt.Errorf("design_extra.%s %s", field, msg)
		}
	}
	oneOf := func(v *string, field string, allowed ...string) {
		*v = strings.TrimSpace(*v)
		if *v == "" {
			return
		}
		for _, a := range allowed {
			if *v == a {
				return
			}
		}
		bad(field, "must be one of "+strings.Join(allowed, ", "))
		*v = ""
	}
	colour := func(v *string, field string) {
		*v = strings.TrimSpace(*v)
		if *v == "" || qrColorRe.MatchString(*v) {
			return
		}
		bad(field, "must be a colour like #1A2B3C")
		*v = ""
	}
	wrapDegrees := func(v float64) float64 {
		r := math.Mod(math.Round(v), 360)
		if r < 0 {
			r += 360
		}
		return r
	}

	oneOf(&e.Shape, "shape", "square", "circle")
	oneOf(&e.CornerDotStyle, "corner_dot_style", "square", "dot")
	oneOf(&e.GradientType, "gradient_type", "linear", "radial")
	colour(&e.CornerSquareColor, "corner_square_color")
	colour(&e.CornerDotColor, "corner_dot_color")
	colour(&e.GradientMid, "gradient_mid")
	// "transparent" is how QR Studio spells "no plate".
	if strings.EqualFold(strings.TrimSpace(e.LogoBackground), "transparent") {
		e.LogoBackground = ""
	}
	colour(&e.LogoBackground, "logo_background")
	if e.GradientRotation != nil {
		r := wrapDegrees(*e.GradientRotation)
		e.GradientRotation = &r
	}
	if e.LogoMargin != nil {
		m := math.Min(qrMaxLogoMargin, math.Max(0, math.Round(*e.LogoMargin)))
		e.LogoMargin = &m
	}
	if g := e.BackgroundGradient; g != nil {
		oneOf(&g.Type, "background_gradient.type", "linear", "radial")
		if g.Type == "" {
			g.Type = "linear"
		}
		g.Rotation = wrapDegrees(g.Rotation)
		ok := len(g.ColorStops) >= 2 && len(g.ColorStops) <= 5
		if !ok {
			bad("background_gradient", "needs 2 to 5 colour stops")
		}
		for i := range g.ColorStops {
			s := &g.ColorStops[i]
			s.Offset = math.Min(1, math.Max(0, s.Offset))
			colour(&s.Color, "background_gradient.color_stops")
			if s.Color == "" {
				bad("background_gradient.color_stops", "need a colour each")
				ok = false
			}
		}
		if !ok {
			e.BackgroundGradient = nil
		}
	}
	return firstErr
}

// encode returns the canonical stored form; {} when no option is set.
func (e *qrDesignExtra) encode() string {
	if e == nil {
		return "{}"
	}
	b, err := json.Marshal(e)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// extraParam is the design_extra value for an INSERT or UPDATE: nil when the
// caller sent no design_extra (an update then COALESCEs to the stored value).
func (d *qrDesign) extraParam() *string {
	if d.Extra == nil {
		return nil
	}
	s := d.Extra.encode()
	return &s
}

// extraEcho is design_extra as a response value: always an object.
func (d *qrDesign) extraEcho() json.RawMessage {
	return json.RawMessage(d.Extra.encode())
}

// qrDefaultQuietZone / qrDefaultLogoSize mirror the DEFAULTs in migration 046 and
// the QR builder's initial state, so an omitted field lands on the same value no
// matter which layer fills it in.
const (
	qrDefaultQuietZone = 2
	qrDefaultLogoSize  = 24
)

// normalize applies defaults and rejects out-of-range values. The bounds match
// the CHECK constraints from migration 046 so a bad payload fails as a 400 here
// rather than a 500 from the database.
func (d *qrDesign) normalize() error {
	if d.DotStyle == "" {
		d.DotStyle = "square"
	}
	if d.EyeStyle == "" {
		d.EyeStyle = "square"
	}
	if d.ForegroundColor == "" {
		d.ForegroundColor = "#000000"
	}
	if d.BackgroundColor == "" {
		d.BackgroundColor = "#FFFFFF"
	}

	if d.ErrorCorrectionLevel == "" {
		d.ErrorCorrectionLevel = "M"
	}
	d.ErrorCorrectionLevel = strings.ToUpper(strings.TrimSpace(d.ErrorCorrectionLevel))
	switch d.ErrorCorrectionLevel {
	case "L", "M", "Q", "H":
	default:
		return fmt.Errorf("error_correction_level must be one of L, M, Q, H")
	}

	if d.QuietZone == nil {
		v := qrDefaultQuietZone
		d.QuietZone = &v
	}
	if *d.QuietZone < 0 || *d.QuietZone > 20 {
		return fmt.Errorf("quiet_zone must be between 0 and 20")
	}

	if d.LogoSize == nil {
		v := qrDefaultLogoSize
		d.LogoSize = &v
	}
	if *d.LogoSize < 0 || *d.LogoSize > 512 {
		return fmt.Errorf("logo_size must be between 0 and 512")
	}

	// Gradient endpoints are meaningless with the gradient off. Clearing them
	// stops a stale pair resurfacing if it is toggled back on later without new
	// colours being chosen.
	if !d.GradientEnabled {
		d.GradientStart = ""
		d.GradientEnd = ""
	}

	// Accepts an http(s) URL or an inline upload; rejects anything else, and
	// re-canonicalises inline images from their sniffed type.
	logo, err := normalizeQRLogo(d.LogoURL)
	if err != nil {
		return err
	}
	d.LogoURL = logo

	if d.Extra != nil {
		if err := d.Extra.clean(true); err != nil {
			return err
		}
	}

	return nil
}

// qrNilIfEmpty maps "" to a SQL null so optional text columns stay
// empty instead of holding a zero-length string.
func qrNilIfEmpty(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// qrMaxLogoBytes caps an inline QR logo, measured on the decoded bytes. The
// overlay renders at roughly 24-40px, so a quarter-megabyte is already generous,
// and it keeps the base64 form (~1.34x) comfortably inside this route's 1 MB
// request body limit.
const qrMaxLogoBytes = 256 << 10

// normalizeQRLogo accepts either an http(s) URL or an inline data: image.
//
// Inline images are how this codebase already stores user uploads: the
// workspace logo, the dashboard favicon and user avatars all go
// multipart -> validate -> base64 data URL -> TEXT column. QR logos follow the
// same convention rather than introducing object storage for a single field.
//
// The returned data URL is rebuilt from the sniffed content type, so a caller
// cannot store bytes under a false declared type (e.g. HTML labelled image/png).
//
// SVG is rejected even though the favicon path permits it: an SVG can carry
// script, and this value is handed straight to an image element for canvas
// compositing. Raster only keeps that surface closed.
func normalizeQRLogo(s string) (string, error) {
	v := strings.TrimSpace(s)
	if v == "" {
		return "", nil
	}

	if strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		if len(v) > 2048 {
			return "", fmt.Errorf("logo_url is too long (max 2048 characters)")
		}
		return v, nil
	}

	if !strings.HasPrefix(v, "data:image/") {
		return "", fmt.Errorf("logo_url must be an http(s) URL or an uploaded image")
	}
	marker := ";base64,"
	i := strings.Index(v, marker)
	if i < 0 {
		return "", fmt.Errorf("inline logo must be base64-encoded")
	}
	raw, err := base64.StdEncoding.DecodeString(v[i+len(marker):])
	if err != nil {
		return "", fmt.Errorf("inline logo is not valid base64")
	}
	if len(raw) == 0 {
		return "", fmt.Errorf("inline logo is empty")
	}
	if len(raw) > qrMaxLogoBytes {
		return "", fmt.Errorf("logo must be %d KB or smaller", qrMaxLogoBytes/1024)
	}

	switch ct := http.DetectContentType(raw); ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return "data:" + ct + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
	default:
		return "", fmt.Errorf("unsupported logo format (use PNG, JPG, GIF or WebP)")
	}
}

func qrCodesHandler(w http.ResponseWriter, r *http.Request) {
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	workspaceID := r.URL.Query().Get("workspace")
	if workspaceID == "" && r.Method == http.MethodPost {
		var req struct {
			WorkspaceID    string  `json:"workspace_id"`
			LinkID         *string `json:"link_id"`
			Name           string  `json:"name"`
			QRType         string  `json:"qr_type"`
			DestinationURL string  `json:"destination_url"`
			qrDesign
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if req.WorkspaceID == "" {
			errorResponse(w, "workspace_id required", 400)
			return
		}
		if !requireWorkspaceAccess(w, r, req.WorkspaceID, userID) {
			return
		}
		if req.QRType == "" {
			req.QRType = "dynamic"
		}
		if req.QRType != "dynamic" && req.QRType != "static" {
			errorResponse(w, "Invalid qr_type", 400)
			return
		}
		if err := req.qrDesign.normalize(); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
		// A QR may only point at a link in its own workspace. Without this the
		// list query below (which joins links and counts analytics_events) leaked
		// another workspace's short_code and scan volume.
		if req.LinkID != nil && strings.TrimSpace(*req.LinkID) != "" {
			inWS, verr := linkInWorkspace(ctx, strings.TrimSpace(*req.LinkID), req.WorkspaceID)
			if verr != nil {
				logger.Error("qr create: validate link", zap.Error(verr))
				errorResponse(w, "Failed to create QR code", 500)
				return
			}
			if !inWS {
				errorResponse(w, "Link not found in this workspace", 404)
				return
			}
		}
		var id string
		err := db.Pool.QueryRow(ctx,
			`INSERT INTO qr_codes (workspace_id, link_id, name, qr_type, destination_url, dot_style, eye_style,
			                       foreground_color, background_color, logo_url,
			                       gradient_enabled, gradient_start, gradient_end,
			                       error_correction_level, quiet_zone, logo_size, design_extra,
			                       created_at, updated_at)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16,
			         COALESCE($17::jsonb, '{}'::jsonb), NOW(), NOW())
			 RETURNING id::text`,
			req.WorkspaceID, req.LinkID, req.Name, req.QRType, req.DestinationURL,
			req.DotStyle, req.EyeStyle, req.ForegroundColor, req.BackgroundColor, qrNilIfEmpty(req.LogoURL),
			req.GradientEnabled, qrNilIfEmpty(req.GradientStart), qrNilIfEmpty(req.GradientEnd),
			req.ErrorCorrectionLevel, *req.QuietZone, *req.LogoSize, req.extraParam()).Scan(&id)
		if err != nil {
			logger.Error("qr code create", zap.Error(err))
			errorResponse(w, "Failed to create QR code", 500)
			return
		}
		// Echo the stored design back so the client doesn't have to guess which
		// defaults the server filled in.
		jsonResponse(w, map[string]any{"qr_code": map[string]any{
			"id":                     id,
			"name":                   req.Name,
			"qr_type":                req.QRType,
			"url":                    req.DestinationURL,
			"dot_style":              req.DotStyle,
			"eye_style":              req.EyeStyle,
			"foreground_color":       req.ForegroundColor,
			"background_color":       req.BackgroundColor,
			"logo_url":               req.LogoURL,
			"gradient_enabled":       req.GradientEnabled,
			"gradient_start":         req.GradientStart,
			"gradient_end":           req.GradientEnd,
			"error_correction_level": req.ErrorCorrectionLevel,
			"quiet_zone":             *req.QuietZone,
			"logo_size":              *req.LogoSize,
			"design_extra":           req.extraEcho(),
		}}, 201)
		return
	}
	if workspaceID == "" {
		errorResponse(w, "workspace parameter required", 400)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	if r.Method != http.MethodGet {
		errorResponse(w, "Method not allowed", 405)
		return
	}
	// The full design comes back with the list so the builder can reopen a saved
	// QR exactly as it was stored. COALESCE on the nullable columns keeps rows
	// created before migration 046 readable, falling back to the same defaults the
	// migration backfilled.
	rows, err := db.Pool.Query(ctx,
		`SELECT q.id::text, COALESCE(q.name,''), q.qr_type, COALESCE(q.destination_url,''),
		        COALESCE(q.foreground_color,''), COALESCE(q.background_color,''),
		        COALESCE(q.dot_style,'square'), COALESCE(q.eye_style,'square'), COALESCE(q.logo_url,''),
		        COALESCE(q.gradient_enabled,false), COALESCE(q.gradient_start,''), COALESCE(q.gradient_end,''),
		        COALESCE(q.error_correction_level,'M'), COALESCE(q.quiet_zone,2), COALESCE(q.logo_size,24),
		        COALESCE(q.design_extra, '{}'::jsonb)::text,
		        COALESCE(q.link_id::text,''), COALESCE(l.short_code,''),
		        COALESCE(NULLIF(l.alias,''), l.short_code, ''), q.created_at,
		        COALESCE(COUNT(ae.id), 0),
		        COALESCE(MAX(d.domain), ''),
		        COALESCE(BOOL_OR(l.deleted_at IS NOT NULL), false)
		 FROM qr_codes q
		 -- No deleted_at filter on the link: a QR whose link was deleted must stay
		 -- in the list, flagged (linkDeleted / status "link_deleted").
		 -- The link must still be in this workspace. A qr_codes row keeps its
		 -- workspace when its link is transferred, and this join then showed the old
		 -- workspace the moved link's code, domain and scan count.
		 LEFT JOIN links l ON l.id = q.link_id AND l.workspace_id = q.workspace_id
		 LEFT JOIN domains d ON d.id = l.domain_id AND d.verified = true AND d.deleted_at IS NULL
		 -- channel = 'qr' is the whole point. This join used to be on short_code
		 -- alone, so the count included EVERY event for the link from every source
		 -- and the result was reported to the user as "scans". A link with 1,000
		 -- clicks from social and a QR nobody had ever scanned showed 1,000 scans.
		 --
		 -- The predicate belongs in the JOIN, not in a WHERE clause: this is a LEFT
		 -- JOIN, and filtering in WHERE would drop QR codes with zero scans from the
		 -- result set entirely rather than showing them with 0.
		 LEFT JOIN analytics_events ae
		        ON ae.short_code = l.short_code
		       AND ae.channel = 'qr'
		       AND COALESCE(ae.is_bot, false) = false
		 WHERE q.workspace_id = $1 AND q.deleted_at IS NULL
		 GROUP BY q.id, l.alias, l.short_code
		 ORDER BY q.created_at DESC`, workspaceID)
	if err != nil {
		logger.Error("qr code list", zap.Error(err))
		errorResponse(w, "Database error", 500)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, qrType, destinationURL, color, bgColor string
		var dotStyle, eyeStyle, logoURL, gradientStart, gradientEnd, ecLevel string
		// Both identifiers, because they are not interchangeable: shortCode is the
		// analytics key, linkSlug is what the user reads. They differ whenever the
		// link has a custom alias, and the QR list was rendering shortCode as the
		// path: a path that does not resolve.
		var linkID, shortCode, linkSlug string
		var gradientEnabled bool
		var quietZone, logoSize int
		var designExtra string
		var createdAt time.Time
		var scans int64
		var linkDomain string
		var linkDeleted bool
		if rows.Scan(&id, &name, &qrType, &destinationURL, &color, &bgColor,
			&dotStyle, &eyeStyle, &logoURL,
			&gradientEnabled, &gradientStart, &gradientEnd,
			&ecLevel, &quietZone, &logoSize, &designExtra,
			&linkID, &shortCode, &linkSlug, &createdAt, &scans, &linkDomain, &linkDeleted) == nil {
			if !json.Valid([]byte(designExtra)) {
				designExtra = "{}"
			}
			status := "active"
			if linkDeleted {
				status = "link_deleted"
			}
			items = append(items, map[string]any{
				"id":                     id,
				"name":                   name,
				"type":                   qrType,
				"url":                    destinationURL,
				"color":                  color,
				"shortCode":              shortCode,
				"linkSlug":               linkSlug,
				"linkDomain":             linkDomain,
				"linkDeleted":            linkDeleted,
				"scans":                  scans,
				"status":                 status,
				"createdAt":              createdAt,
				"linkId":                 linkID,
				"foreground_color":       color,
				"background_color":       bgColor,
				"dot_style":              dotStyle,
				"eye_style":              eyeStyle,
				"logo_url":               logoURL,
				"gradient_enabled":       gradientEnabled,
				"gradient_start":         gradientStart,
				"gradient_end":           gradientEnd,
				"error_correction_level": ecLevel,
				"quiet_zone":             quietZone,
				"logo_size":              logoSize,
				"design_extra":           json.RawMessage(designExtra),
			})
		}
	}
	jsonResponse(w, map[string]any{"qr_codes": items}, 200)
}

func qrCodeItemHandler(w http.ResponseWriter, r *http.Request) {
	// requireDB: a nil pool returns 503 instead of panicking when the app runs
	// with ALLOW_DB_DOWN.
	if !requireDB(w) {
		return
	}
	ctx := r.Context()
	userID, ok := ctx.Value(auth.UserIDKey).(string)
	if !ok || userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	// The id is the one path segment after /api/qr-codes/; a deeper path is refused.
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/qr-codes/"), "/")
	if id == "" || strings.Contains(id, "/") {
		errorResponse(w, "QR code ID required", 400)
		return
	}
	var workspaceID string
	if err := db.Pool.QueryRow(ctx, `SELECT workspace_id::text FROM qr_codes WHERE id = $1 AND deleted_at IS NULL`, id).Scan(&workspaceID); err != nil {
		errorResponse(w, "QR code not found", 404)
		return
	}
	if !requireWorkspaceAccess(w, r, workspaceID, userID) {
		return
	}
	switch r.Method {
	case http.MethodDelete:
		_, err := db.Pool.Exec(ctx, `UPDATE qr_codes SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1`, id)
		if err != nil {
			errorResponse(w, "Database error", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true}, 200)
	case http.MethodPut, http.MethodPatch:
		// Editing a saved QR, so "Edit" in the UI changes the original instead of
		// creating a second row.
		var req struct {
			Name           *string `json:"name"`
			QRType         *string `json:"qr_type"`
			DestinationURL *string `json:"destination_url"`
			LinkID         *string `json:"link_id"`
			qrDesign
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		if req.QRType != nil && *req.QRType != "dynamic" && *req.QRType != "static" {
			errorResponse(w, "Invalid qr_type", 400)
			return
		}
		if err := req.qrDesign.normalize(); err != nil {
			errorResponse(w, err.Error(), 400)
			return
		}
		// Only re-point link_id when a non-empty one was supplied; nil
		// leaves the existing attachment alone via the COALESCE below.
		//
		// The new target must be in this QR's workspace. Otherwise a QR could be
		// re-pointed at another tenant's link, and the list query would expose that
		// link's short_code and scans.
		var linkIDParam *string
		if req.LinkID != nil && strings.TrimSpace(*req.LinkID) != "" {
			trimmed := strings.TrimSpace(*req.LinkID)
			inWS, verr := linkInWorkspace(ctx, trimmed, workspaceID)
			if verr != nil {
				logger.Error("qr update: validate link", zap.Error(verr))
				errorResponse(w, "Failed to update QR code", 500)
				return
			}
			if !inWS {
				errorResponse(w, "Link not found in this workspace", 404)
				return
			}
			linkIDParam = &trimmed
		}
		// COALESCE keeps a PATCH partial: omitted scalar fields hold their stored
		// value. The design fields are always written because normalize() has
		// already resolved them to a complete, valid set.
		_, err := db.Pool.Exec(ctx,
			`UPDATE qr_codes SET
			     name                   = COALESCE($2, name),
			     qr_type                = COALESCE($3, qr_type),
			     destination_url        = COALESCE($4, destination_url),
			     link_id                = COALESCE($5::uuid, link_id),
			     dot_style              = $6,
			     eye_style              = $7,
			     foreground_color       = $8,
			     background_color       = $9,
			     logo_url               = $10,
			     gradient_enabled       = $11,
			     gradient_start         = $12,
			     gradient_end           = $13,
			     error_correction_level = $14,
			     quiet_zone             = $15,
			     logo_size              = $16,
			     design_extra           = COALESCE($17::jsonb, design_extra),
			     updated_at             = NOW()
			 WHERE id = $1 AND deleted_at IS NULL`,
			id, req.Name, req.QRType, req.DestinationURL, linkIDParam,
			req.DotStyle, req.EyeStyle, req.ForegroundColor, req.BackgroundColor, qrNilIfEmpty(req.LogoURL),
			req.GradientEnabled, qrNilIfEmpty(req.GradientStart), qrNilIfEmpty(req.GradientEnd),
			req.ErrorCorrectionLevel, *req.QuietZone, *req.LogoSize, req.extraParam())
		if err != nil {
			logger.Error("qr code update", zap.Error(err))
			errorResponse(w, "Failed to update QR code", 500)
			return
		}
		jsonResponse(w, map[string]any{"success": true, "id": id}, 200)
	case http.MethodGet:
		// A failed lookup fails loudly. Falling back to cfg.BaseURL would produce a
		// valid PNG pointing at the homepage, and users print those.
		var target string
		if err := db.Pool.QueryRow(ctx,
			`SELECT COALESCE(destination_url, '') FROM qr_codes WHERE id::text = $1 AND deleted_at IS NULL`,
			id).Scan(&target); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				errorResponse(w, "QR code not found", 404)
				return
			}
			logger.Error("qr png: resolve destination", zap.String("qr_id", id), zap.Error(err))
			errorResponse(w, "Failed to generate QR code", 500)
			return
		}
		if strings.TrimSpace(target) == "" {
			errorResponse(w, "This QR code has no destination set", 409)
			return
		}
		png, err := qrcode.Encode(target, qrcode.Medium, 256)
		if err != nil {
			errorResponse(w, "Failed to generate QR code", 500)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Write(png)
	default:
		errorResponse(w, "Method not allowed", 405)
	}
}
