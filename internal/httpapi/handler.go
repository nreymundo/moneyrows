package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
)

type Handler struct {
	dist fs.FS
	auth *auth.Authenticator
	mux  *http.ServeMux
}

func NewHandler(dist fs.FS, authenticator *auth.Authenticator) *Handler {
	h := &Handler{dist: dist, auth: authenticator, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /auth/login", authenticator.HandleAuth)
	h.mux.HandleFunc("GET /auth/callback", authenticator.HandleAuth)
	generated.Register(h.mux, "/api/v1", h)
	return h
}

var mimeTypes = map[string]string{
	".html":        "text/html; charset=utf-8",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".svg":         "image/svg+xml",
	".json":        "application/json",
	".webmanifest": "application/manifest+json",
	".png":         "image/png",
	".ico":         "image/x-icon",
	".woff2":       "font/woff2",
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Frame-Options", "DENY")

	p := r.URL.Path
	if p == "/api" || p == "/auth" || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/auth/") {
		header.Set("Cache-Control", "no-store")
		h.mux.ServeHTTP(w, r)
		return
	}
	if p == "/health" || strings.HasPrefix(p, "/health/") || p == "/metrics" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		header.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	h.serveStatic(w, r, p)
}

func (h *Handler) serveStatic(w http.ResponseWriter, r *http.Request, p string) {
	lookup := strings.TrimSuffix(strings.TrimPrefix(p, "/"), "/")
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
	if strings.HasPrefix(p, "/assets/") {
		http.NotFound(w, r)
		return
	}
	if h.tryServe(w, r, "index.html") {
		return
	}
	http.Error(w, "frontend not built; run make build", http.StatusServiceUnavailable)
}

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

	w.Header().Set("Content-Type", cmp.Or(mimeTypes[path.Ext(name)], "application/octet-stream"))
	http.ServeContent(w, r, name, info.ModTime(), bytes.NewReader(data))
	return true
}

func writeProblem(w http.ResponseWriter, err error) {
	status, code := http.StatusServiceUnavailable, "service_unavailable"
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, auth.ErrMalformedHeader):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, auth.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(generated.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code})
}

func (h *Handler) GetSession(w http.ResponseWriter, r *http.Request) {
	csrfToken, err := h.auth.Session(r)
	if err != nil {
		writeProblem(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(generated.Session{CsrfToken: csrfToken})
}

func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Logout(w, r); err != nil {
		writeProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type Probes struct {
	Reader   atomic.Pointer[sql.DB]
	Shutdown atomic.Bool
	Metrics  *diagnostics.Metrics
}

func (p *Probes) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/startup", func(w http.ResponseWriter, r *http.Request) { status(w, p.Reader.Load() != nil) })
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, r *http.Request) { status(w, true) })
	mux.HandleFunc("GET /health/ready", p.ready)
	mux.Handle("GET /metrics", p.Metrics.Handler())
	return mux
}

func (p *Probes) ready(w http.ResponseWriter, r *http.Request) {
	db := p.Reader.Load()
	if db == nil || p.Shutdown.Load() {
		status(w, false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var one int
	start := time.Now()
	err := db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
	p.Metrics.ObserveSQLOperation("readiness_probe", start, err)
	status(w, err == nil && !p.Shutdown.Load())
}

func status(w http.ResponseWriter, ok bool) {
	if !ok {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}
