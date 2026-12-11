package app

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

var (
	cachedIndexHTML    []byte
	cachedIndexOnce    sync.Once
	cachedIndexModTime time.Time
)

func loadCachedIndex() {
	p := filepath.Join(cfg.FrontendDist, "index.html")
	data, err := os.ReadFile(p)
	if err != nil {
		if logger != nil {
			logger.Warn("Failed to cache index.html", zap.Error(err))
		}
		return
	}
	if info, e := os.Stat(p); e == nil {
		cachedIndexModTime = info.ModTime()
	}
	cachedIndexHTML = data
}

func serveIndex(w http.ResponseWriter, r *http.Request) {
	cachedIndexOnce.Do(loadCachedIndex)
	if cachedIndexHTML != nil {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		http.ServeContent(w, r, "index.html", cachedIndexModTime, bytes.NewReader(cachedIndexHTML))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprint(w, `<!DOCTYPE html><html><head><title>Trims</title></head><body><h1>Trims API</h1></body></html>`)
}

// spaRoutes is a pre-built set for O(1) SPA route prefix checks.
var spaRoutes = map[string]struct{}{
	"analytics": {}, "about": {}, "contact": {}, "dashboard": {},
	"privacy": {}, "password": {}, "terms": {},
}

func isSPARoute(code string) bool {
	// Extract first path segment for O(1) lookup
	seg := code
	if i := strings.IndexByte(code, '/'); i >= 0 {
		seg = code[:i]
	}
	_, ok := spaRoutes[seg]
	return ok
}

func staticFileHandler() http.Handler {
	fs := http.FileServer(http.Dir(cfg.FrontendDist))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(cfg.FrontendDist, r.URL.Path)
		// Defense-in-depth: ensure the resolved path can never escape the
		// frontend dist root (http.FileServer already confines, but the os.Stat
		// gate above operates on the joined path).
		if rel, relErr := filepath.Rel(cfg.FrontendDist, p); relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			http.NotFound(w, r)
			return
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}

		// Set Vary header for proper caching with Accept-Encoding
		w.Header().Set("Vary", "Accept-Encoding")

		if strings.HasPrefix(r.URL.Path, "/assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}

		ext := strings.ToLower(filepath.Ext(p))
		compressibleExts := map[string]bool{
			".js": true, ".css": true, ".json": true,
			".svg": true, ".html": true, ".xml": true, ".txt": true,
		}

		if compressibleExts[ext] && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Del("Content-Length")

			gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
			if err != nil {
				logger.Error("failed to create gzip writer", zap.Error(err))
				fs.ServeHTTP(w, r)
				return
			}
			defer func() {
				if err := gz.Close(); err != nil {
					logger.Error("failed to close gzip writer", zap.Error(err))
				}
			}()
			fs.ServeHTTP(&gzRW{Writer: gz, ResponseWriter: w}, r)
			return
		}

		fs.ServeHTTP(w, r)
	})
}

type gzRW struct {
	io.Writer
	http.ResponseWriter
}

func (w *gzRW) Write(b []byte) (int, error) { return w.Writer.Write(b) }
