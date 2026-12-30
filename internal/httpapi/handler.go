package httpapi

import (
	"bytes"
	"cmp"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/reports"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

const maxJSONBodyBytes = 64 << 10

var (
	errInvalidRequest       = errors.New("invalid request")
	errPayloadTooLarge      = errors.New("payload too large")
	errUnsupportedMediaType = errors.New("unsupported media type")
	errPreconditionRequired = errors.New("precondition required")
)

type Handler struct {
	dist         fs.FS
	auth         *auth.Authenticator
	transactions *transactions.Service
	reports      *reports.Service
	mux          *http.ServeMux
}

func NewHandler(dist fs.FS, authenticator *auth.Authenticator, txService *transactions.Service, reportsService *reports.Service) *Handler {
	h := &Handler{dist: dist, auth: authenticator, transactions: txService, reports: reportsService, mux: http.NewServeMux()}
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
	var categoryID *string
	var authValidationErr *auth.ValidationError
	var validationErr *transactions.ValidationError
	var catConflict *transactions.CategoryConflictError
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, auth.ErrMalformedHeader), errors.Is(err, auth.ErrInvalidTokenID), errors.Is(err, errInvalidRequest), errors.Is(err, transactions.ErrInvalidIdempotencyKey), errors.Is(err, transactions.ErrConflictingCounterparty), errors.Is(err, transactions.ErrInvalidRequest):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, auth.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, transactions.ErrNotFound), errors.Is(err, auth.ErrTokenNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, errUnsupportedMediaType):
		status, code = http.StatusUnsupportedMediaType, "unsupported_media_type"
	case errors.Is(err, errPayloadTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "payload_too_large"
	case errors.Is(err, errPreconditionRequired):
		status, code = http.StatusPreconditionRequired, "precondition_required"
	case errors.Is(err, transactions.ErrPreconditionFailed):
		status, code = http.StatusPreconditionFailed, "precondition_failed"
	case errors.As(err, &authValidationErr):
		status, code = http.StatusUnprocessableEntity, "validation_failed"
		fieldErrors = []generated.FieldError{{Field: authValidationErr.Field, Code: authValidationErr.Code}}
	case errors.As(err, &validationErr):
		status, code = http.StatusUnprocessableEntity, "validation_failed"
		fieldErrors = make([]generated.FieldError, len(validationErr.Errors))
		for i, fe := range validationErr.Errors {
			fieldErrors[i] = generated.FieldError{Field: fe.Field, Code: fe.Code}
		}
	case errors.As(err, &catConflict) && catConflict.Archived:
		status, code, categoryID = http.StatusConflict, "category_archived", &catConflict.CategoryID
		fieldErrors = []generated.FieldError{{Field: "name", Code: code}}
	case errors.Is(err, reports.ErrMonetaryOverflow):
		status, code = http.StatusUnprocessableEntity, "monetary_overflow"
	case errors.Is(err, transactions.ErrCategoryExists):
		status, code = http.StatusConflict, "category_exists"
		fieldErrors = []generated.FieldError{{Field: "name", Code: code}}
	case errors.Is(err, transactions.ErrCounterpartyExists):
		status, code = http.StatusConflict, "counterparty_exists"
		fieldErrors = []generated.FieldError{{Field: "name", Code: code}}
	case errors.Is(err, transactions.ErrCategoryInUse):
		status, code = http.StatusConflict, "category_in_use"
	case errors.Is(err, transactions.ErrCounterpartyInUse):
		status, code = http.StatusConflict, "counterparty_in_use"
	case errors.Is(err, transactions.ErrIdempotencyConflict):
		status, code = http.StatusConflict, "idempotency_conflict"
	case errors.Is(err, transactions.ErrTransactionTrashed):
		status, code = http.StatusConflict, "transaction_trashed"
	case errors.Is(err, transactions.ErrTransactionNotTrashed):
		status, code = http.StatusConflict, "transaction_not_trashed"
	}
	problem := generated.Problem{Type: "about:blank", Title: http.StatusText(status), Status: status, Code: code, CategoryId: categoryID}
	if len(fieldErrors) > 0 {
		problem.Errors = &fieldErrors
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(problem)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

var (
	tokenFields          = map[string]bool{"name": false}
	categoryFields       = map[string]bool{"name": false, "group": false}
	updateReferenceField = map[string]bool{"name": false, "archived": false}
	transactionFields    = map[string]bool{"type": false, "amount_cents": true, "currency": false, "transaction_date": false, "category_id": false, "counterparty_id": false, "counterparty_name": false, "notes": false}
)

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, intField map[string]bool) (map[string]any, error) {
	ct := r.Header.Values("Content-Type")
	if len(ct) != 1 {
		return nil, errUnsupportedMediaType
	}
	if mediaType, params, err := mime.ParseMediaType(ct[0]); err != nil || mediaType != "application/json" ||
		(params["charset"] != "" && !strings.EqualFold(params["charset"], "utf-8")) {
		return nil, errUnsupportedMediaType
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBodyBytes))
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return nil, errPayloadTooLarge
	}
	if err != nil {
		return nil, errInvalidRequest
	}
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.ReadToken(); err != nil || tok.Kind() != '{' {
		return nil, errInvalidRequest
	}
	values := make(map[string]any, len(intField))
	for dec.PeekKind() != '}' {
		kTok, kErr := dec.ReadToken()
		if kErr != nil {
			return nil, errInvalidRequest
		}
		key := kTok.String()
		isInt, known := intField[key]
		if !known {
			return nil, errInvalidRequest
		}
		vTok, vErr := dec.ReadToken()
		if vErr != nil {
			return nil, errInvalidRequest
		}
		if key == "archived" && (vTok.Kind() == 't' || vTok.Kind() == 'f') {
			values[key] = vTok.Bool()
		} else if isInt && vTok.Kind() == '0' {
			v, pErr := vTok.Int()
			if pErr != nil && !errors.Is(pErr, strconv.ErrRange) {
				return nil, errInvalidRequest
			}
			values[key] = v
		} else if !isInt && key != "archived" && vTok.Kind() == '"' {
			values[key] = vTok.String()
		} else {
			return nil, errInvalidRequest
		}
	}
	if _, err := dec.ReadToken(); err != nil {
		return nil, errInvalidRequest
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) {
		return nil, errInvalidRequest
	}
	return values, nil
}

func (h *Handler) authIfMatch(r *http.Request) (string, error) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		return "", err
	}
	if vals := r.Header.Values("If-Match"); len(vals) > 1 {
		return "", errInvalidRequest
	} else if len(vals) == 0 || strings.TrimSpace(vals[0]) == "" {
		return "", errPreconditionRequired
	} else {
		return strings.TrimSpace(vals[0]), nil
	}
}
