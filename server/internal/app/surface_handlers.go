package app

import (
	"encoding/json"
	"io"
	"net/http"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/auth"
	"github.com/byte-way/trims/server/internal/bio"
	"github.com/byte-way/trims/server/internal/surface"
)

// Product surface.
//
//	GET  /api/product-surface     which product to open in, and why
//	PUT  /api/product-surface     record an explicit choice
//	POST /api/onboarding-intent   record the signup answers
//
// The client needs to distinguish a chosen surface from an inferred one, and needs to know
// whether this account has bio pages. Both change what it renders: an inferred surface may be
// corrected without ceremony, and a user with no bio pages should be offered discovery rather
// than a bare switch to an empty product.
//
// Returning only the surface name would push that logic into the client, which would then need
// its own copy of the inference ladder, and a second copy that disagrees is how a user ends
// up being shown the switcher for the product they are already in.

// surfaceUserID reads the authenticated user from the request context.
//
// Same accessor the auth package's own handlers use. RequireAuth has already run, so an empty
// value here means the middleware chain was assembled wrongly rather than that the caller is
// anonymous, which is why it is treated as a 401 rather than ignored.
func surfaceUserID(r *http.Request) string {
	uid, _ := r.Context().Value(auth.UserIDKey).(string)
	return uid
}

func productSurfaceHandler(w http.ResponseWriter, r *http.Request) {
	userID := surfaceUserID(r)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}

	switch r.Method {
	case http.MethodGet:
		pref := surface.Resolve(r.Context(), userID)
		jsonResponse(w, map[string]any{
			"surface":     pref.Surface,
			"explicit":    pref.Explicit,
			"onboarded":   pref.Onboarded,
			"hasBioPages": pref.HasBioPages,
			"intent":      pref.Intent,
			// Whether the Bio product exists on this deployment at all.
			//
			// The client must not offer a switch to a surface whose routes return 404. This is
			// the same flag registerBioRoutes gates on, reported here so the shell asks one
			// question instead of probing a bio endpoint to find out.
			"bioAvailable": bio.Enabled(),
		}, 200)

	case http.MethodPut:
		var body struct {
			Surface string `json:"surface"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&body); err != nil {
			errorResponse(w, "Invalid JSON body", 400)
			return
		}
		// Refusing to switch INTO a disabled product, rather than storing a preference that
		// resolves to a dead sidebar on the next login.
		if body.Surface == surface.Bio && !bio.Enabled() {
			errorResponse(w, "Bio Pages is not available on this deployment", 404)
			return
		}
		if err := surface.SetSurface(r.Context(), userID, body.Surface); err != nil {
			// A bad value is the caller's fault and its message says what is allowed.
			if err.Error() == "surface must be links or bio" {
				errorResponse(w, err.Error(), 400)
				return
			}
			if logger != nil {
				logger.Error("set product surface", zap.Error(err))
			}
			errorResponse(w, "Something went wrong", 500)
			return
		}
		w.WriteHeader(http.StatusNoContent)

	default:
		errorResponse(w, "Method not allowed", 405)
	}
}

// onboardingIntentHandler records what a new user said they came here to do.
//
// It accepts a skip.
// An empty body is a valid answer and marks onboarding done. That is deliberate: the
// alternative is an "I'm just exploring" option, which is what everybody picks to get past the
// screen, so it teaches us nothing and still leaves us guessing. A skip records the same fact
// without polluting the intent data of the people who did answer.
func onboardingIntentHandler(w http.ResponseWriter, r *http.Request) {
	userID := surfaceUserID(r)
	if userID == "" {
		errorResponse(w, "Unauthorized", 401)
		return
	}
	if r.Method != http.MethodPost {
		errorResponse(w, "Method not allowed", 405)
		return
	}

	var intent map[string]any
	// A missing or unparseable body is treated as a skip rather than an error. This runs once,
	// on a screen standing between a new account and the product, and failing it there is the
	// worst possible moment to make somebody retry.
	if err := json.NewDecoder(io.LimitReader(r.Body, surface.MaxIntentBytes)).Decode(&intent); err != nil {
		intent = map[string]any{}
	}

	// A surface the deployment does not have is dropped rather than refused, so the answer is
	// still recorded and the user still lands somewhere real.
	if s, ok := intent["surface"].(string); ok && s == surface.Bio && !bio.Enabled() {
		delete(intent, "surface")
	}

	if err := surface.SaveIntent(r.Context(), userID, intent); err != nil {
		if logger != nil {
			logger.Warn("save onboarding intent", zap.Error(err))
		}
		// Not an error to the client. The answers are a routing hint; losing them costs a
		// slightly worse first screen, and blocking signup completion over it costs the user.
	}

	pref := surface.Resolve(r.Context(), userID)
	jsonResponse(w, map[string]any{
		"surface": pref.Surface,
		// Where to send them next. Decided server-side so the client does not need its own
		// copy of "which product did this answer mean".
		"next": landingFor(pref.Surface),
	}, 200)
}

// landingFor is the first screen for a surface.
//
// Bio users go to /bio, not /dashboard. A creator who just said "I am here to build one page"
// and lands on a link-analytics overview has been shown the wrong product by the very step
// that asked them which one they wanted.
func landingFor(s string) string {
	if s == surface.Bio {
		return "/bio"
	}
	return "/dashboard"
}
