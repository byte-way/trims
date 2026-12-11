package app

// Keeps the /qr list in step with QR Studio. When a link's design
// is saved (PUT /api/qr/{code}/design) the link's primary qr_codes row (newest
// live row with that link_id) is updated, or created, with the equivalent
// flat fields, so the list shows the code the user designed. One way
// only: edits on the /qr page never rewrite the studio design.

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/db"
)

// qrListLogoMaxBytes caps a data-URI logo copied into qr_codes.logo_url (the
// list endpoint returns it inline for every row).
const qrListLogoMaxBytes = 256 * 1024

// qrListFields is the flat qr_codes representation of a studio design. Nil
// pointers mean "leave the stored value as it is".
type qrListFields struct {
	DotStyle        *string
	EyeStyle        *string
	Foreground      *string
	Background      *string
	GradientEnabled bool
	GradientStart   *string
	GradientEnd     *string
	ECLevel         *string
	SetLogo         bool    // write LogoURL (nil = clear)
	LogoURL         *string // only when SetLogo
	// Extra is the design_extra object (migration 085): the studio options the
	// flat columns cannot hold. Always written, so the row matches the design.
	Extra string
}

// qrNum reads a JSON number from a decoded design.
func qrNum(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

// qrExtraFromStudio maps the studio options with no flat column onto
// design_extra. Lenient: a value the list row cannot carry is dropped, never an
// error, because the studio design itself is already saved.
func qrExtraFromStudio(design map[string]any) string {
	e := qrDesignExtra{}
	e.Shape, _ = qrStr(design["shape"])
	e.CornerDotStyle, _ = qrStr(design["corner_dot_style"])
	e.CornerSquareColor, _ = qrStr(design["corner_square_color"])
	e.CornerDotColor, _ = qrStr(design["corner_dot_color"])
	if g, ok := design["dot_gradient"].(map[string]any); ok {
		e.GradientType, _ = qrStr(g["type"])
		if r, ok := qrNum(g["rotation"]); ok {
			e.GradientRotation = &r
		}
		// The flat columns keep the two ends; a third stop rides here.
		if stops := qrGradientStops(g); len(stops) >= 3 {
			e.GradientMid = stops[len(stops)/2]
		}
	}
	e.BackgroundTransparent, _ = design["background_transparent"].(bool)
	if g, ok := design["background_gradient"].(map[string]any); ok {
		bg := &qrExtraGradient{}
		bg.Type, _ = qrStr(g["type"])
		bg.Rotation, _ = qrNum(g["rotation"])
		raw, _ := g["color_stops"].([]any)
		if raw == nil {
			raw, _ = g["colorStops"].([]any)
		}
		for i, s := range raw {
			m, _ := s.(map[string]any)
			c, _ := qrStr(m["color"])
			off, ok := qrNum(m["offset"])
			if !ok && len(raw) > 1 {
				off = float64(i) / float64(len(raw)-1)
			}
			bg.ColorStops = append(bg.ColorStops, qrExtraColorStop{Offset: off, Color: c})
		}
		e.BackgroundGradient = bg
	}
	if m, ok := qrNum(design["logo_margin"]); ok {
		e.LogoMargin = &m
	}
	e.LogoBackground, _ = qrStr(design["logo_background"])

	// A corner colour equal to the one the builder derives on its own (the first
	// gradient stop, else the dot colour) is stored as empty, which the builder
	// reads as "match the code". Same picture, and its corner toggle stays off.
	match := "#000000"
	if stops := qrGradientStops(design["dot_gradient"]); len(stops) >= 2 {
		match = stops[0]
	} else if s, ok := qrStr(design["dot_color"]); ok {
		match = s
	}
	if strings.EqualFold(e.CornerSquareColor, match) {
		e.CornerSquareColor = ""
	}
	dotMatch := e.CornerSquareColor
	if dotMatch == "" {
		dotMatch = match
	}
	if strings.EqualFold(e.CornerDotColor, dotMatch) {
		e.CornerDotColor = ""
	}

	_ = e.clean(false)
	return e.encode()
}

func qrStr(v any) (string, bool) {
	s, ok := v.(string)
	s = strings.TrimSpace(s)
	return s, ok && s != ""
}

// qrGradientStops extracts colour stops from a qr-code-styling gradient
// ({type, rotation, colorStops:[{offset,color}]}); other spellings tolerated.
func qrGradientStops(v any) []string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var raw []any
	for _, k := range []string{"colorStops", "color_stops", "stops"} {
		if a, ok := m[k].([]any); ok {
			raw = a
			break
		}
	}
	out := []string{}
	for _, s := range raw {
		switch t := s.(type) {
		case map[string]any:
			if c, ok := qrStr(t["color"]); ok {
				out = append(out, c)
			}
		case string:
			if c := strings.TrimSpace(t); c != "" {
				out = append(out, c)
			}
		}
	}
	return out
}

// qrDesignToListFields maps a cleaned studio design onto qr_codes columns.
// logoData is the resolved logo (data URI) when this save sets one; keepLogo
// means the design keeps the previously saved logo.
func qrDesignToListFields(design map[string]any, logoData *string, keepLogo bool) qrListFields {
	f := qrListFields{}
	set := func(dst **string, v string) { s := v; *dst = &s }

	if s, ok := qrStr(design["dot_style"]); ok {
		set(&f.DotStyle, s)
	} else if s, ok := qrStr(design["shape"]); ok {
		set(&f.DotStyle, s)
	}
	if s, ok := qrStr(design["corner_square_style"]); ok {
		set(&f.EyeStyle, s)
	}
	stops := qrGradientStops(design["dot_gradient"])
	if s, ok := qrStr(design["dot_color"]); ok {
		set(&f.Foreground, s)
	} else if len(stops) > 0 {
		set(&f.Foreground, stops[0])
	} else if s, ok := qrStr(design["primary_color"]); ok {
		set(&f.Foreground, s)
	}
	if len(stops) >= 2 {
		f.GradientEnabled = true
		set(&f.GradientStart, stops[0])
		set(&f.GradientEnd, stops[len(stops)-1])
	}
	if t, _ := design["background_transparent"].(bool); t {
		set(&f.Background, "transparent")
	} else if s, ok := qrStr(design["background_color"]); ok {
		set(&f.Background, s)
	}
	if s, ok := qrStr(design["error_correction"]); ok {
		s = strings.ToUpper(s)
		if s == "L" || s == "M" || s == "Q" || s == "H" {
			set(&f.ECLevel, s)
		}
	}
	switch {
	case logoData != nil && strings.HasPrefix(*logoData, "data:") && len(*logoData) <= qrListLogoMaxBytes:
		f.SetLogo = true
		f.LogoURL = logoData
	case logoData != nil:
		// Too large for the list row (or not a data URI): leave what is stored.
	case !keepLogo:
		f.SetLogo = true // design has no logo any more
	}
	f.Extra = qrExtraFromStudio(design)
	return f
}

// syncPrimaryQRCodeRow upserts the link's primary qr_codes row from a saved
// studio design. Best effort: failures are logged, never surfaced, because the
// studio design itself has already been saved.
//
// Only rows in the link's current workspace are candidates. A qr_codes row keeps its
// workspace when the link is transferred, so matching on link_id alone would let a
// studio save by one workspace overwrite another workspace's list row with its design
// and logo. A personal link has no list row of its own (qr_codes.workspace_id is not
// NULL), so it has nothing to sync.
func syncPrimaryQRCodeRow(ctx context.Context, link *qrLink, design map[string]any, logoData *string, keepLogo bool) {
	if db.Pool == nil || link == nil || link.WorkspaceID == "" {
		return
	}
	f := qrDesignToListFields(design, logoData, keepLogo)
	dbCtx, cancel := db.WithTimeout(ctx)
	defer cancel()

	var rowID string
	err := db.Pool.QueryRow(dbCtx,
		`SELECT id::text FROM qr_codes
		  WHERE link_id = $1::uuid AND workspace_id = $2::uuid AND deleted_at IS NULL
		  ORDER BY created_at DESC LIMIT 1`, link.ID, link.WorkspaceID).Scan(&rowID)
	if err != nil {
		if ierr := db.Pool.QueryRow(dbCtx,
			`INSERT INTO qr_codes (workspace_id, link_id, name, qr_type, destination_url, created_at, updated_at)
			 VALUES ($1::uuid, $2::uuid, $3, 'dynamic', $4, NOW(), NOW()) RETURNING id::text`,
			link.WorkspaceID, link.ID, "QR for /"+link.Slug, link.ScanURL()).Scan(&rowID); ierr != nil {
			logger.Warn("qr sync: create list row", zap.String("link", link.ID), zap.Error(ierr))
			return
		}
	}

	sets := []string{"gradient_enabled = $2", "updated_at = NOW()"}
	args := []any{rowID, f.GradientEnabled}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(args)))
	}
	if f.DotStyle != nil {
		add("dot_style", *f.DotStyle)
	}
	if f.EyeStyle != nil {
		add("eye_style", *f.EyeStyle)
	}
	if f.Foreground != nil {
		add("foreground_color", *f.Foreground)
	}
	if f.Background != nil {
		add("background_color", *f.Background)
	}
	if f.GradientEnabled {
		add("gradient_start", *f.GradientStart)
		add("gradient_end", *f.GradientEnd)
	} else {
		sets = append(sets, "gradient_start = NULL", "gradient_end = NULL")
	}
	if f.ECLevel != nil {
		add("error_correction_level", *f.ECLevel)
	}
	args = append(args, f.Extra)
	sets = append(sets, fmt.Sprintf("design_extra = $%d::jsonb", len(args)))
	if f.SetLogo {
		if f.LogoURL != nil {
			add("logo_url", *f.LogoURL)
		} else {
			sets = append(sets, "logo_url = NULL")
		}
	}
	if _, err := db.Pool.Exec(dbCtx,
		fmt.Sprintf(`UPDATE qr_codes SET %s WHERE id = $1::uuid`, strings.Join(sets, ", ")), args...); err != nil {
		logger.Warn("qr sync: update list row", zap.String("link", link.ID), zap.Error(err))
	}
}
