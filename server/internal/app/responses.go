package app

import (
	"encoding/json"
	"net/http"
	"time"

	"go.uber.org/zap"
)

func jsonResponse(w http.ResponseWriter, data any, status int) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(data); err != nil {
		logger.Error("failed to encode JSON response", zap.Error(err))
	}
}

func apiErrorCode(status int) string {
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
	case http.StatusConflict:
		return "conflict"
	case http.StatusUnprocessableEntity:
		return "unprocessable_entity"
	case http.StatusTooManyRequests:
		return "rate_limit_exceeded"
	case http.StatusServiceUnavailable:
		return "service_unavailable"
	default:
		if status >= 500 {
			return "internal_error"
		}
		return "request_failed"
	}
}

func apiErrorResolution(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "Check the request parameters and body against https://trims.app/openapi.json, then retry."
	case http.StatusUnauthorized:
		return "Authenticate with a valid session or send Authorization: Bearer trims_xxx."
	case http.StatusForbidden:
		return "Use credentials with access to this workspace and the required scope."
	case http.StatusNotFound:
		return "Check the endpoint in https://trims.app/openapi.json or discover documentation at https://trims.app/llms.txt."
	case http.StatusMethodNotAllowed:
		return "Use one of the HTTP methods documented for this endpoint in https://trims.app/openapi.json."
	case http.StatusTooManyRequests:
		return "Wait for the Retry-After interval before retrying."
	case http.StatusServiceUnavailable:
		return "Retry later with exponential backoff."
	default:
		return "Retry later; contact support@trims.app if the problem persists."
	}
}

func errorResponse(w http.ResponseWriter, msg string, status int) {
	jsonResponse(w, map[string]any{
		// `error` remains for compatibility with existing dashboard clients.
		"error":      msg,
		"code":       apiErrorCode(status),
		"status":     status,
		"message":    msg,
		"resolution": apiErrorResolution(status),
		"timestamp":  time.Now().UTC().Format(time.RFC3339),
	}, status)
}

func apiNotFoundHandler(w http.ResponseWriter, r *http.Request) {
	errorResponse(w, "API endpoint not found", http.StatusNotFound)
}
