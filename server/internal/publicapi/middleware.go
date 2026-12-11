package publicapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.uber.org/zap"

	"github.com/byte-way/trims/server/internal/apiquota"
	"github.com/byte-way/trims/server/internal/apitokens"
	"github.com/byte-way/trims/server/internal/clientip"
	"github.com/byte-way/trims/server/internal/db"
)

type contextKey string

const (
	TokenInfoKey contextKey = "apiTokenInfo"
	WorkspaceKey contextKey = "apiWorkspaceID"
	UserIDKey    contextKey = "apiUserID"
)

// RequireAPIKey is middleware that authenticates requests via "Bearer trims_xxx" tokens.
//
// Order matters: authenticate, then check scope, then meter. Metering last means
// an unauthenticated or unauthorised request never consumes a customer's quota.
func RequireAPIKey(requiredScope string, next http.Handler) http.Handler {
	return requireAPIKey(requiredScope, "", 0, next)
}

// RequireAPIKeyWithEndpointLimit is RequireAPIKey plus a tighter per-minute
// ceiling for one expensive endpoint.
//
// The ceiling has to be applied here rather than as a separate middleware
// wrapped inside RequireAPIKey, because that ordering metered the request first
// and then refused it, so a caller hammering an expensive route burned monthly
// quota on its own 429s. Burst rejections cost no quota; endpoint
// rejections must behave the same way. It cannot be applied outside
// RequireAPIKey either, since it needs the authenticated token to key on.
func RequireAPIKeyWithEndpointLimit(requiredScope, endpoint string, perMinute int, next http.Handler) http.Handler {
	return requireAPIKey(requiredScope, endpoint, perMinute, next)
}

func requireAPIKey(requiredScope, endpoint string, perMinute int, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Responses here are one workspace's data. auth.RequireAuth marks the
		// dashboard routes private; /api/v1 set nothing, so a shared cache told to
		// cache API paths could store a list of links and serve it to the next
		// caller. A handler may still set its own policy (the QR image does).
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Add("Vary", "Authorization")

		authHeader := r.Header.Get("Authorization")
		if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
			errorJSON(w, "Missing or invalid Authorization header. Use 'Bearer trims_xxx'.", 401)
			return
		}

		rawKey := strings.TrimPrefix(authHeader, "Bearer ")
		rawKey = strings.TrimSpace(rawKey)
		if !strings.HasPrefix(rawKey, "trims_") {
			errorJSON(w, "Invalid API key format. Keys start with 'trims_'.", 401)
			return
		}

		info, err := apitokens.Resolve(r.Context(), rawKey)
		if err != nil {
			errorJSON(w, err.Error(), 401)
			return
		}

		if requiredScope != "" && !info.HasScope(requiredScope) {
			errorJSON(w, "Insufficient permissions. Required scope: "+requiredScope, 403)
			return
		}

		// Before metering, like the checks above: a request refused for naming
		// another workspace must not cost quota.
		if !pinWorkspace(w, r, info.WorkspaceID) {
			return
		}

		if !admit(w, r, info, endpoint, perMinute) {
			return
		}

		// Inject token info into context
		ctx := r.Context()
		ctx = context.WithValue(ctx, TokenInfoKey, info)
		ctx = context.WithValue(ctx, WorkspaceKey, info.WorkspaceID)
		ctx = context.WithValue(ctx, UserIDKey, info.UserID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// admit applies the two post-authentication gates in the order that matters:
// the per-endpoint ceiling first, then metering.
//
// Getting this backwards is not cosmetic. Metering INCRs the monthly counter, so
// if it ran first every request refused by the endpoint ceiling would still be
// billed: a client hammering /api/v1/analytics would drain the month's paid
// allowance entirely on responses it never received. Burst rejections already
// cost nothing (checkScript checks burst before touching the month counter);
// this keeps endpoint rejections consistent with that.
func admit(w http.ResponseWriter, r *http.Request, info *apitokens.TokenInfo, endpoint string, perMinute int) bool {
	if endpoint != "" {
		if ok, retry := apiquota.AllowEndpoint(r.Context(), info.WorkspaceID, endpoint, perMinute); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(retry))
			writeJSON(w, 429, map[string]any{
				"error":      "This endpoint is limited to " + strconv.Itoa(perMinute) + " requests per minute.",
				"code":       "endpoint_rate_limit_exceeded",
				"endpoint":   endpoint,
				"limit":      perMinute,
				"retryAfter": retry,
			})
			return false
		}
	}
	return meterRequest(w, r, info)
}

// PlanLimitsFunc resolves the plan allowances of the workspace a key is bound
// to. internal/app supplies it (from saas.GetWorkspacePlan). The counters are
// per workspace, so the limit is the workspace's too, not the best plan the
// token's creator has anywhere.
type PlanLimitsFunc func(ctx context.Context, workspaceID string) apiquota.Limits

var planLimits PlanLimitsFunc

// SetPlanLimits registers the plan-allowance lookup. Until it is called, metering
// is skipped: better to serve traffic unmetered for the first moments of startup
// than to reject it.
func SetPlanLimits(fn PlanLimitsFunc) { planLimits = fn }

// meterRequest applies the per-minute and monthly limits and always sets the
// X-RateLimit-* headers, so a client can see where it stands on every response
// rather than only when it is refused.
func meterRequest(w http.ResponseWriter, r *http.Request, info *apitokens.TokenInfo) bool {
	if planLimits == nil {
		return true
	}
	limits := planLimits(r.Context(), info.WorkspaceID)
	d := apiquota.Check(r.Context(), info.WorkspaceID, limits)

	h := w.Header()
	h.Set("X-RateLimit-Limit", strconv.Itoa(d.RateLimit))
	h.Set("X-RateLimit-Remaining", strconv.Itoa(d.RateRemaining))
	h.Set("X-RateLimit-Reset", strconv.FormatInt(d.RateResetUnix, 10))
	h.Set("X-RateLimit-Quota-Limit", strconv.Itoa(d.QuotaLimit))
	h.Set("X-RateLimit-Quota-Remaining", strconv.Itoa(d.QuotaRemaining))
	h.Set("X-RateLimit-Quota-Reset", strconv.FormatInt(d.QuotaResetUnix, 10))
	if d.QuotaWarnPercent > 0 {
		h.Set("X-RateLimit-Quota-Warning", strconv.Itoa(d.QuotaWarnPercent))
	}

	switch d.Outcome {
	case apiquota.RateExceeded:
		h.Set("Retry-After", strconv.Itoa(d.RetryAfter))
		writeJSON(w, 429, map[string]any{
			"error":      "Too many requests. Slow down and retry shortly.",
			"code":       "rate_limit_exceeded",
			"retryAfter": d.RetryAfter,
			"limit":      d.RateLimit,
		})
		return false
	case apiquota.QuotaExceeded:
		// 429 with a distinct code rather than 402: most SDKs and
		// HTTP clients already treat 429 as retryable-with-backoff, whereas 402
		// tends to surface as a hard failure. The code and reset timestamp tell a
		// caller this is a billing ceiling, not a transient burst.
		h.Set("Retry-After", strconv.Itoa(d.RetryAfter))
		writeJSON(w, 429, map[string]any{
			"error":     "Monthly API quota exhausted for this workspace.",
			"code":      "quota_exceeded",
			"quota":     d.QuotaLimit,
			"used":      d.QuotaUsed,
			"resetsAt":  time.Unix(d.QuotaResetUnix, 0).UTC().Format(time.RFC3339),
			"upgradeTo": "Upgrade the workspace plan to raise this limit.",
		})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}

// logBodies reports whether request/response bodies should be persisted.
// Off unless API_LOG_BODIES=true, because they dominate api_logs storage and may
// contain customer data.
func logBodies() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("API_LOG_BODIES")), "true")
}

// successSampleRate is the fraction of 2xx/3xx responses recorded in api_logs.
// API_LOG_SUCCESS_SAMPLE accepts 0.0–1.0; defaults to 10%.
func successSampleRate() float64 {
	raw := strings.TrimSpace(os.Getenv("API_LOG_SUCCESS_SAMPLE"))
	if raw == "" {
		return 0.1
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return 0.1
	}
	if v > 1 {
		return 1
	}
	return v
}

// sampleCounter drives deterministic sampling. A counter is cheaper than a RNG
// on the hot path and gives an exact 1-in-N rate rather than an approximate one.
var sampleCounter atomic.Uint64

func sampleSuccess() bool {
	rate := successSampleRate()
	if rate >= 1 {
		return true
	}
	if rate <= 0 {
		return false
	}
	every := uint64(math.Round(1 / rate))
	if every < 1 {
		every = 1
	}
	return sampleCounter.Add(1)%every == 0
}

// LogAPIRequest records an API request to the api_logs table.
func LogAPIRequest(r *http.Request, statusCode int, durationMs int, requestBody, responseBody []byte) {
	info, _ := r.Context().Value(TokenInfoKey).(*apitokens.TokenInfo)
	if info == nil {
		return
	}

	// Snapshot everything read from r before the goroutine. The request object
	// must not be touched once the handler has returned, and net/http may recycle
	// it. clientip.From honours forwarded headers only from a trusted proxy, so
	// behind Cloudflare this records the real caller rather than the CF edge hop
	// that r.RemoteAddr would capture.
	method := r.Method
	path := r.URL.Path
	ip := clientip.From(r)
	userAgent := r.UserAgent()
	workspaceID := info.WorkspaceID
	tokenID := info.ID

	// Sampling: keep every failure (that is what you debug with) but only a
	// fraction of successes. Logging every 2xx wrote one row per API call, which
	// scaled the table with usage for almost no diagnostic value.
	if statusCode < 400 && !sampleSuccess() {
		return
	}

	go func() {
		ctx, cancel := db.WithTimeout(context.Background())
		defer cancel()

		// Bodies are off by default. They were the bulk of the bytes here and can
		// contain customer data; a truncated body was also invalid JSON, which made
		// the jsonb insert fail and dropped the whole log row.
		var reqJSON, resJSON any
		if logBodies() {
			if len(requestBody) > 0 && len(requestBody) < 10000 && json.Valid(requestBody) {
				reqJSON = json.RawMessage(requestBody)
			}
			if len(responseBody) > 0 && len(responseBody) < 10000 && json.Valid(responseBody) {
				resJSON = json.RawMessage(responseBody)
			}
		}

		_, err := db.Pool.Exec(ctx, `
			INSERT INTO api_logs (workspace_id, api_token_id, method, path, status_code, request_body, response_body, ip_address, user_agent, duration_ms)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`, workspaceID, tokenID, method, path, statusCode, reqJSON, resJSON,
			ip, userAgent, durationMs)
		if err != nil {
			zap.L().Warn("api log write failed", zap.Error(err))
		}
	}()
}

// ResponseRecorder wraps http.ResponseWriter to capture status code and body.
type ResponseRecorder struct {
	http.ResponseWriter
	StatusCode int
	Body       []byte
}

func NewResponseRecorder(w http.ResponseWriter) *ResponseRecorder {
	return &ResponseRecorder{ResponseWriter: w, StatusCode: 200}
}

func (rr *ResponseRecorder) WriteHeader(code int) {
	rr.StatusCode = code
	rr.ResponseWriter.WriteHeader(code)
}

func (rr *ResponseRecorder) Write(b []byte) (int, error) {
	if len(rr.Body) < 10000 {
		rr.Body = append(rr.Body, b...)
	}
	return rr.ResponseWriter.Write(b)
}

// WithAPILogging wraps a handler to log API requests.
func WithAPILogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := NewResponseRecorder(w)
		next.ServeHTTP(rec, r)
		durationMs := int(time.Since(start).Milliseconds())
		LogAPIRequest(r, rec.StatusCode, durationMs, nil, rec.Body)
	})
}

func publicAPIErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusMethodNotAllowed:
		return "method_not_allowed"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	default:
		if status >= 500 {
			return "internal_error"
		}
		return "request_failed"
	}
}

func publicAPIResolution(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "Check the request parameters and body against https://trims.app/openapi.json, then retry."
	case http.StatusUnauthorized:
		return "Send a valid API key as Authorization: Bearer trims_xxx."
	case http.StatusForbidden:
		return "Use an API key with the scope required by this endpoint."
	case http.StatusNotFound:
		return "Check the endpoint path in https://trims.app/openapi.json."
	case http.StatusMethodNotAllowed:
		return "Use an HTTP method documented for this endpoint in https://trims.app/openapi.json."
	case http.StatusTooManyRequests:
		return "Wait for the Retry-After interval before retrying."
	default:
		return "Retry later; contact support@trims.app if the problem persists."
	}
}

func errorJSONDetailed(w http.ResponseWriter, code, message, resolution string, status int) {
	writeJSON(w, status, map[string]any{
		"error":      message,
		"code":       code,
		"status":     status,
		"message":    message,
		"resolution": resolution,
	})
}

func errorJSON(w http.ResponseWriter, msg string, status int) {
	errorJSONDetailed(w, publicAPIErrorCode(status), msg, publicAPIResolution(status), status)
}
