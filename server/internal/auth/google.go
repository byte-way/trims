package auth

import (
	"os"
	"strings"

	"go.uber.org/zap"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// NewGoogleOAuthConfig builds the OAuth2 config.
// Validates redirect URL to prevent redirect_uri_mismatch errors.
func NewGoogleOAuthConfig() *oauth2.Config {
	redirectURL := strings.TrimRight(os.Getenv("GOOGLE_REDIRECT_URL"), "/")

	// Fallback: derive from BASE_URL if GOOGLE_REDIRECT_URL not set
	if redirectURL == "" {
		baseURL := strings.TrimRight(os.Getenv("BASE_URL"), "/")
		if baseURL != "" {
			redirectURL = baseURL + "/auth/google/callback"
		}
	}

	if os.Getenv("APP_ENV") == "production" && !strings.HasPrefix(redirectURL, "https://") {
		zap.L().Fatal("[AUTH] OAuth redirect_url must be HTTPS in production", zap.String("redirect_url", redirectURL))
	}

	clientID := os.Getenv("GOOGLE_CLIENT_ID")
	masked := clientID
	if len(masked) > 8 {
		masked = masked[:8] + "..."
	}
	zap.L().Info("[AUTH] OAuth config loaded", zap.String("redirect_url", redirectURL), zap.String("client_id_prefix", masked))

	return &oauth2.Config{
		ClientID:     os.Getenv("GOOGLE_CLIENT_ID"),
		ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"),
		RedirectURL:  redirectURL,
		Scopes: []string{
			"https://www.googleapis.com/auth/userinfo.email",
			"https://www.googleapis.com/auth/userinfo.profile",
		},
		Endpoint: google.Endpoint,
	}
}
