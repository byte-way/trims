// Package httpjson writes JSON responses for the HTTP handlers.
package httpjson

import (
	"encoding/json"
	"net/http"
)

// Write sends body as JSON with the given status code.
func Write(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

// Error sends {"error": msg} with the given status code.
func Error(w http.ResponseWriter, msg string, code int) {
	Write(w, code, map[string]string{"error": msg})
}
