package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The OAuth callback needs no session, so its error branch must not display
// free text from the query string on a TRIMS page.
func TestAdOAuthCallbackShowsOnlyErrorCodes(t *testing.T) {
	for _, tc := range []struct {
		query    string
		mustShow string
		mustHide string
	}{
		{"error=access_denied&error_description=Call+our+support+line+now", "access_denied", "support line"},
		{"error=Your+account+is+locked.+Sign+in+at+evil.example", "", "evil.example"},
		{"error=%3Cscript%3Ealert(1)%3C%2Fscript%3E", "", "alert(1)"},
	} {
		w := httptest.NewRecorder()
		adOAuthCallbackHandler(w, httptest.NewRequest(http.MethodGet, "/api/ad-destinations/oauth/callback?"+tc.query, nil))
		body := w.Body.String()
		if tc.mustShow != "" && !strings.Contains(body, tc.mustShow) {
			t.Errorf("%s: expected %q in page", tc.query, tc.mustShow)
		}
		if strings.Contains(body, tc.mustHide) {
			t.Errorf("%s: page shows %q", tc.query, tc.mustHide)
		}
	}
}
