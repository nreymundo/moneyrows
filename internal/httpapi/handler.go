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
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

const maxJSONBodyBytes = 64 << 10

var (
	errInvalidRequest       = errors.New("invalid request")
	errPayloadTooLarge      = errors.New("payload too large")
	errUnsupportedMediaType = errors.New("unsupported media type")
)

type Handler struct {
	dist         fs.FS
	auth         *auth.Authenticator
	transactions *transactions.Service
	mux          *http.ServeMux
}

func NewHandler(dist fs.FS, authenticator *auth.Authenticator, txService *transactions.Service) *Handler {
	h := &Handler{dist: dist, auth: authenticator, transactions: txService, mux: http.NewServeMux()}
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
	var fieldErrors []generated.FieldError
	var validationErr *transactions.ValidationError
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, auth.ErrMalformedHeader), errors.Is(err, errInvalidRequest):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, auth.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, errUnsupportedMediaType):
		status, code = http.StatusUnsupportedMediaType, "unsupported_media_type"
	case errors.Is(err, errPayloadTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "payload_too_large"
	case errors.As(err, &validationErr):
		status, code = http.StatusUnprocessableEntity, "validation_failed"
		fieldErrors = make([]generated.FieldError, len(validationErr.Errors))
		for i, fe := range validationErr.Errors {
			fieldErrors[i] = generated.FieldError{Field: fe.Field, Code: fe.Code}
		}
	case errors.Is(err, transactions.ErrCategoryExists):
		status, code = http.StatusConflict, "category_exists"
		fieldErrors = []generated.FieldError{{Field: "name", Code: "category_exists"}}
	case errors.Is(err, transactions.ErrArchivedCategoryExists):
		status, code = http.StatusConflict, "category_archived_conflict"
		fieldErrors = []generated.FieldError{{Field: "name", Code: "category_archived_conflict"}}
	}
	problem := generated.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code}
	if len(fieldErrors) > 0 {
		problem.Errors = &fieldErrors
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem)
}

func requireJSONContentType(r *http.Request) error {
	values := r.Header.Values("Content-Type")
	if len(values) != 1 {
		return errUnsupportedMediaType
	}
	mediaType, params, err := mime.ParseMediaType(values[0])
	if err != nil || mediaType != "application/json" || (params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return errUnsupportedMediaType
	}
	return nil
}

func decodeStrictStringFields(r io.Reader, allowed ...string) (map[string]string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return nil, errPayloadTooLarge
		}
		return nil, errInvalidRequest
	}
	if !utf8.Valid(data) {
		return nil, errInvalidRequest
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errInvalidRequest
	}
	values := make(map[string]string, len(allowed))
	for dec.More() {
		kTok, kErr := dec.Token()
		key, ok := kTok.(string)
		if kErr != nil || !ok || !slices.Contains(allowed, key) {
			return nil, errInvalidRequest
		}
		if _, exists := values[key]; exists {
			return nil, errInvalidRequest
		}
		vTok, vErr := dec.Token()
		val, ok := vTok.(string)
		if vErr != nil || !ok {
			return nil, errInvalidRequest
		}
		values[key] = val
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errInvalidRequest
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errInvalidRequest
	}
	return values, nil
}

func (h *Handler) ListCategories(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserRead(r); err != nil {
		writeProblem(w, err)
		return
	}
	categories, err := h.transactions.ListActiveCategories(r.Context())
	if err != nil {
		writeProblem(w, err)
		return
	}
	items := make([]generated.ActiveCategory, len(categories))
	for i, cat := range categories {
		items[i] = generated.ActiveCategory{Id: cat.ID, Name: cat.Name, Group: generated.CategoryGroup(cat.Group)}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(generated.ActiveCategoryList{Categories: items})
}

func (h *Handler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		writeProblem(w, err)
		return
	}
	if err := requireJSONContentType(r); err != nil {
		writeProblem(w, err)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	fields, err := decodeStrictStringFields(r.Body, "name", "group")
	if err != nil {
		writeProblem(w, err)
		return
	}
	cat, err := h.transactions.CreateCategory(r.Context(), fields["name"], transactions.CategoryGroup(fields["group"]))
	if err != nil {
		writeProblem(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(generated.ActiveCategory{Id: cat.ID, Name: cat.Name, Group: generated.CategoryGroup(cat.Group)})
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
