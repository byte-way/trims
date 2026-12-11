package app

import (
	"encoding/json"
	"strings"
	"testing"
)

func decodeExtra(t *testing.T, raw string) *qrDesignExtra {
	t.Helper()
	var d qrDesign
	if err := json.Unmarshal([]byte(`{"design_extra":`+raw+`}`), &d); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return d.Extra
}

func TestQRDesignExtraKeepsValidOptions(t *testing.T) {
	e := decodeExtra(t, `{
		"shape":"circle","corner_dot_style":"dot","corner_square_color":"#C13584",
		"corner_dot_color":"rgba(15,23,42,0.88)","gradient_type":"radial","gradient_rotation":-45,
		"gradient_mid":"#E1306C","background_transparent":true,"logo_margin":99,
		"logo_background":"#FFFFFF","unknown_key":"dropped",
		"background_gradient":{"type":"radial","rotation":0,"color_stops":[{"offset":0,"color":"#3B0764"},{"offset":1,"color":"#12002B"}]}
	}`)
	if err := e.clean(true); err != nil {
		t.Fatalf("valid options refused: %v", err)
	}
	if *e.GradientRotation != 315 {
		t.Errorf("rotation wraps into 0-359, got %v", *e.GradientRotation)
	}
	if *e.LogoMargin != qrMaxLogoMargin {
		t.Errorf("logo margin clamps to %d, got %v", qrMaxLogoMargin, *e.LogoMargin)
	}
	out := e.encode()
	if strings.Contains(out, "unknown_key") {
		t.Errorf("unknown keys must not be stored: %s", out)
	}
	for _, want := range []string{`"shape":"circle"`, `"gradient_mid":"#E1306C"`, `"background_transparent":true`, `"color_stops"`} {
		if !strings.Contains(out, want) {
			t.Errorf("stored form lost %s: %s", want, out)
		}
	}
}

func TestQRDesignExtraRefusesBadValues(t *testing.T) {
	for _, raw := range []string{
		`{"shape":"hexagon"}`,
		`{"corner_square_color":"red;}<script>"}`,
		`{"logo_background":"url(javascript:alert(1))"}`,
		`{"corner_dot_style":"star"}`,
		`{"background_gradient":{"type":"linear","color_stops":[{"offset":0,"color":"#000"}]}}`,
		`{"background_gradient":{"type":"conic","color_stops":[{"offset":0,"color":"#000"},{"offset":1,"color":"#fff"}]}}`,
	} {
		if err := decodeExtra(t, raw).clean(true); err == nil {
			t.Errorf("expected refusal for %s", raw)
		}
	}
}

func TestQRDesignExtraOmittedKeepsStoredValue(t *testing.T) {
	var d qrDesign
	if err := json.Unmarshal([]byte(`{"dot_style":"rounded"}`), &d); err != nil {
		t.Fatal(err)
	}
	if err := d.normalize(); err != nil {
		t.Fatal(err)
	}
	if d.extraParam() != nil {
		t.Fatal("no design_extra sent must write NULL, so the UPDATE keeps the stored value")
	}
	if got := string(d.extraEcho()); got != "{}" {
		t.Fatalf("echo must always be an object, got %s", got)
	}
	empty := decodeExtra(t, `{}`)
	if got := empty.encode(); got != "{}" {
		t.Fatalf("empty options store as {}, got %s", got)
	}
}

func TestQRExtraFromStudioIsLenient(t *testing.T) {
	var design map[string]any
	_ = json.Unmarshal([]byte(`{
		"shape":"hexagon","corner_dot_style":"dot","dot_color":"#000000",
		"corner_square_color":"#000000","corner_dot_color":"#FF0000",
		"dot_gradient":{"type":"linear","rotation":45,"color_stops":[{"offset":0,"color":"#833AB4"},{"offset":0.5,"color":"#E1306C"},{"offset":1,"color":"#F77737"}]},
		"logo_background":"transparent","logo_margin":6
	}`), &design)
	var e qrDesignExtra
	if err := json.Unmarshal([]byte(qrExtraFromStudio(design)), &e); err != nil {
		t.Fatal(err)
	}
	if e.Shape != "" {
		t.Errorf("an invalid shape is dropped, not stored: %q", e.Shape)
	}
	if e.CornerDotStyle != "dot" || e.GradientMid != "#E1306C" || e.GradientType != "linear" {
		t.Errorf("valid options lost: %+v", e)
	}
	if e.LogoBackground != "" {
		t.Errorf(`"transparent" means no plate: %q`, e.LogoBackground)
	}
	if e.LogoMargin == nil || *e.LogoMargin != 6 {
		t.Errorf("logo margin lost: %v", e.LogoMargin)
	}
	// The gradient starts at #833AB4, so a black frame is a real choice and stays;
	// a centre equal to nothing derived stays too.
	if e.CornerSquareColor != "#000000" || e.CornerDotColor != "#FF0000" {
		t.Errorf("explicit corner colours lost: %+v", e)
	}

	solid := map[string]any{"dot_color": "#1877F2", "corner_square_color": "#1877f2", "corner_dot_color": "#1877F2"}
	var s qrDesignExtra
	_ = json.Unmarshal([]byte(qrExtraFromStudio(solid)), &s)
	if s.CornerSquareColor != "" || s.CornerDotColor != "" {
		t.Errorf("corner colours equal to the dot colour store as 'match': %+v", s)
	}
}
