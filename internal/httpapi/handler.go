// Package httpapi serves the embedded SPA and reserves API and auth paths.
package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// reservedPrefixes are URL path prefixes owned by future API and auth slices.
// Requests under these prefixes are never served by the SPA fallback.
var reservedPrefixes = []string{"/api/", "/auth/"}

// Handler serves the embedded Vite build with SPA fallback and reserved path guards.
type Handler struct {
	dist fs.FS
}

// NewHandler returns a Handler serving static assets from dist (the embedded
// web/dist filesystem). The dist filesystem must contain index.html at its root.
func NewHandler(dist fs.FS) *Handler {
	return &Handler{dist: dist}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w)

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	path := r.URL.Path
	if path == "/api" || path == "/auth" {
		http.Error(w, "not implemented", http.StatusNotImplemented)
		return
	}
	for _, prefix := range reservedPrefixes {
		if strings.HasPrefix(path, prefix) {
			http.Error(w, "not implemented", http.StatusNotImplemented)
			return
		}
	}
	// Health probes are served only on the private probes listener; /healthy
	// remains an ordinary SPA route.
	if path == "/health" || strings.HasPrefix(path, "/health/") {
		http.NotFound(w, r)
		return
	}

	h.serveStatic(w, r, path)
}

// serveStatic serves a file from the embedded dist filesystem, falling back to
// index.html for client-side routes. Missing asset files remain real 404s so a
// broken frontend build cannot be mistaken for a valid SPA response.
func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request, path string) {
	name := strings.TrimPrefix(path, "/")
	// SPA routes may carry a trailing slash; normalize a single trailing slash
	// for file lookup while keeping the original path for asset-prefix decisions.
	lookup := strings.TrimSuffix(name, "/")
	if lookup == "" {
		lookup = "index.html"
	}
	if !fs.ValidPath("dist/" + lookup) {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	if h.tryServe(w, r, lookup) {
		return
	}
	if strings.HasPrefix(path, "/assets/") {
		http.NotFound(w, r)
		return
	}
	if h.tryServe(w, r, "index.html") {
		return
	}
	http.Error(w, "frontend not built; run make build", http.StatusServiceUnavailable)
}

// tryServe attempts to serve name from the embedded dist filesystem.
// It returns false if the file does not exist or is a directory.
func (h *Handler) tryServe(w http.ResponseWriter, r *http.Request, name string) bool {
	f, err := h.dist.Open("dist/" + name)
	if err != nil {
		return false
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		return false
	}

	data, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return true
	}

	w.Header().Set("Content-Type", mimeTypeFor(name))
	http.ServeContent(w, r, name, info.ModTime(), bytes.NewReader(data))
	return true
}

// mimeTypeFor returns the Content-Type for common static asset extensions.
func mimeTypeFor(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".json"):
		return "application/json"
	case strings.HasSuffix(name, ".webmanifest"):
		return "application/manifest+json"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".ico"):
		return "image/x-icon"
	case strings.HasSuffix(name, ".woff2"):
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}

// setSecurityHeaders applies baseline security headers to every response.
func setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

// Probes serves the private health endpoints. Reader is stored once the
// application listener is bound; Shutdown forces readiness to 503.
type Probes struct {
	Reader   atomic.Pointer[sql.DB]
	Shutdown atomic.Bool
}

func (p *Probes) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/startup", func(w http.ResponseWriter, r *http.Request) { status(w, p.Reader.Load() != nil) })
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) { status(w, true) })
	mux.HandleFunc("GET /health/ready", p.ready)
	return mux
}

// ready reports 200 only after startup, before shutdown, with a live database.
func (p *Probes) ready(w http.ResponseWriter, r *http.Request) {
	db := p.Reader.Load()
	if db == nil || p.Shutdown.Load() {
		status(w, false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var one int
	// Recheck Shutdown after the query: shutdown may begin while the query waits for a connection.
	status(w, db.QueryRowContext(ctx, "SELECT 1").Scan(&one) == nil && !p.Shutdown.Load())
}

// status writes 503 when ok is false, leaving the default empty 200 otherwise.
func status(w http.ResponseWriter, ok bool) {
	if !ok {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}
