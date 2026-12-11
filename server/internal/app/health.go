package app

import (
	"context"
	"net/http"
	"time"

	"github.com/byte-way/trims/server/internal/cache"
	"github.com/byte-way/trims/server/internal/db"
	"go.uber.org/zap"
)

// Health

func healthHandler(w http.ResponseWriter, r *http.Request) {
	status := "healthy"
	pgStatus := "connected"
	pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if db.Pool == nil {
		status = "degraded"
		pgStatus = "uninitialized"
	} else if err := db.Pool.Ping(pctx); err != nil {
		status = "degraded"
		pgStatus = "unreachable"
	}
	jsonResponse(w, map[string]any{
		"status": status, "postgres": pgStatus, "redis": cache.IsAvailable(),
		"service": "Trims URL Shortener", "version": "6.0.0",
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}, 200)
}

func readinessHandler(w http.ResponseWriter, r *http.Request) {
	if db.Pool == nil {
		jsonResponse(w, map[string]any{
			"status": "not_ready", "postgres": "uninitialized",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}, http.StatusServiceUnavailable)
		return
	}
	pctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := db.Pool.Ping(pctx); err != nil {
		// The driver error names hosts, ports and users; /ready is public, so it
		// goes to the log only.
		logger.Warn("readiness: postgres ping failed", zap.Error(err))
		jsonResponse(w, map[string]any{
			"status": "not_ready", "postgres": "unreachable",
			"timestamp": time.Now().UTC().Format(time.RFC3339),
		}, http.StatusServiceUnavailable)
		return
	}
	jsonResponse(w, map[string]any{
		"status": "ready", "postgres": "connected", "redis": cache.IsAvailable(),
		"timestamp": time.Now().UTC().Format(time.RFC3339),
	}, http.StatusOK)
}
