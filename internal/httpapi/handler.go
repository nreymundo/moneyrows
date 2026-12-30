package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nreymundo/moneyrows/internal/auth"
	"github.com/nreymundo/moneyrows/internal/diagnostics"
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
	var validationErr *transactions.ValidationError
	var catConflict *transactions.CategoryConflictError
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, auth.ErrMalformedHeader), errors.Is(err, errInvalidRequest), errors.Is(err, transactions.ErrInvalidIdempotencyKey), errors.Is(err, transactions.ErrConflictingCounterparty), errors.Is(err, transactions.ErrInvalidRequest):
		status, code = http.StatusBadRequest, "invalid_request"
	case errors.Is(err, auth.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, transactions.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, errUnsupportedMediaType):
		status, code = http.StatusUnsupportedMediaType, "unsupported_media_type"
	case errors.Is(err, errPayloadTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "payload_too_large"
	case errors.Is(err, errPreconditionRequired):
		status, code = http.StatusPreconditionRequired, "precondition_required"
	case errors.Is(err, transactions.ErrPreconditionFailed):
		status, code = http.StatusPreconditionFailed, "precondition_failed"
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

func toGenRefs(in []transactions.ManagedReference) []generated.ManagedReference {
	out := make([]generated.ManagedReference, len(in))
	for i, c := range in {
		r := generated.ManagedReference{Id: c.ID, Name: c.Name, ArchivedAt: c.ArchivedAt, Etag: c.ETag, InUse: c.InUse}
		if c.Group != "" {
			g := generated.CategoryGroup(c.Group)
			r.Group = &g
		}
		out[i] = r
	}
	return out
}

func (h *Handler) ListCategories(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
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
	writeJSON(w, http.StatusOK, generated.ActiveCategoryList{Categories: items})
}

func (h *Handler) GetEntrySuggestions(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
		return
	}
	sug, err := h.transactions.EntrySuggestions(r.Context())
	if err != nil {
		writeProblem(w, err)
		return
	}
	cps := make([]generated.Counterparty, len(sug.Counterparties))
	for i, cp := range sug.Counterparties {
		cps[i] = generated.Counterparty{Id: cp.ID, Name: cp.Name}
	}
	writeJSON(w, http.StatusOK, generated.EntrySuggestions{
		RecentCounterpartyIds: sug.RecentCounterpartyIDs,
		Counterparties:        cps,
		RecentCategoryIds: generated.RecentCategoryIDsByGroup{
			Income:     sug.RecentCategoryIDs.Income,
			Expense:    sug.RecentCategoryIDs.Expense,
			Investment: sug.RecentCategoryIDs.Investment,
		},
	})
}

func (h *Handler) CreateCategory(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		writeProblem(w, err)
		return
	}
	fields, err := decodeStrictJSON(w, r, categoryFields)
	if err != nil {
		writeProblem(w, err)
		return
	}
	name, _ := fields["name"].(string)
	group, _ := fields["group"].(string)
	cat, err := h.transactions.CreateCategory(r.Context(), name, transactions.CategoryGroup(group))
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, generated.ActiveCategory{Id: cat.ID, Name: cat.Name, Group: generated.CategoryGroup(cat.Group)})
}

func toGeneratedTransaction(tx transactions.Transaction) generated.Transaction {
	return generated.Transaction{
		Id: tx.ID, Type: generated.TransactionType(tx.Type), AmountCents: int(tx.AmountCents),
		Currency: generated.TransactionCurrency(tx.Currency), TransactionDate: tx.TransactionDate,
		CounterpartyId: tx.CounterpartyID, CounterpartyName: tx.CounterpartyName,
		CategoryId: tx.CategoryID, CategoryName: tx.CategoryName, CategoryGroup: generated.CategoryGroup(tx.CategoryGroup),
		CategoryArchived: tx.CategoryArchived, Notes: tx.Notes, Etag: tx.ETag,
		CreatedAt: tx.CreatedAt, UpdatedAt: tx.UpdatedAt, DeletedAt: tx.DeletedAt,
	}
}

func writeTransaction(w http.ResponseWriter, tx transactions.Transaction) {
	w.Header().Set("ETag", tx.ETag)
	writeJSON(w, http.StatusOK, toGeneratedTransaction(tx))
}

func (h *Handler) ListTransactions(w http.ResponseWriter, r *http.Request) {
	h.listTransactions(w, r, false)
}

func (h *Handler) ListTrashedTransactions(w http.ResponseWriter, r *http.Request) {
	h.listTransactions(w, r, true)
}

func (h *Handler) listTransactions(w http.ResponseWriter, r *http.Request, trash bool) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeProblem(w, errInvalidRequest)
		return
	}
	in := transactions.ListTransactionsInput{Trash: trash}
	for key, vals := range query {
		if len(vals) != 1 || vals[0] == "" {
			writeProblem(w, errInvalidRequest)
			return
		}
		v := vals[0]
		switch key {
		case "date_from":
			in.DateFrom = v
		case "date_to":
			in.DateTo = v
		case "sort_by":
			in.SortBy = transactions.SortBy(v)
		case "sort_dir":
			in.SortDir = transactions.SortDir(v)
		case "page", "page_size":
			n, pErr := strconv.Atoi(v)
			if pErr != nil {
				writeProblem(w, errInvalidRequest)
				return
			}
			if n == 0 {
				n = -1
			}
			if key == "page" {
				in.Page = n
			} else {
				in.PageSize = n
			}
		default:
			writeProblem(w, errInvalidRequest)
			return
		}
	}
	res, err := h.transactions.ListTransactions(r.Context(), in)
	if err != nil {
		writeProblem(w, err)
		return
	}
	items := make([]generated.Transaction, len(res.Transactions))
	for i, tx := range res.Transactions {
		items[i] = toGeneratedTransaction(tx)
	}
	writeJSON(w, http.StatusOK, generated.TransactionList{
		Transactions: items, Page: res.Page, PageSize: res.PageSize, TotalCount: int(res.TotalCount),
	})
}

func (h *Handler) ListReferences(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
	} else if refs, err := h.transactions.ListReferences(r.Context()); err != nil {
		writeProblem(w, err)
	} else {
		writeJSON(w, http.StatusOK, generated.ReferenceDirectories{Categories: toGenRefs(refs.Categories), Counterparties: toGenRefs(refs.Counterparties)})
	}
}

func (h *Handler) UpdateReference(w http.ResponseWriter, r *http.Request) {
	ifMatch, err := h.authIfMatch(r)
	var fields map[string]any
	if err == nil {
		fields, err = decodeStrictJSON(w, r, updateReferenceField)
	}
	var in transactions.UpdateReferenceInput
	if s, ok := fields["name"].(string); ok {
		in.Name = &s
	}
	if b, ok := fields["archived"].(bool); ok {
		in.Archived = &b
	}
	if err != nil {
		writeProblem(w, err)
	} else if ref, err := h.transactions.UpdateReference(r.Context(), transactions.ReferenceKind(r.PathValue("kind")), r.PathValue("id"), ifMatch, in); err != nil {
		writeProblem(w, err)
	} else {
		w.Header().Set("ETag", ref.ETag)
		writeJSON(w, http.StatusOK, toGenRefs([]transactions.ManagedReference{ref})[0])
	}
}

func (h *Handler) DeleteReference(w http.ResponseWriter, r *http.Request) {
	if ifMatch, err := h.authIfMatch(r); err != nil {
		writeProblem(w, err)
	} else if err := h.transactions.DeleteReference(r.Context(), transactions.ReferenceKind(r.PathValue("kind")), r.PathValue("id"), ifMatch); err != nil {
		writeProblem(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) transitionTransaction(w http.ResponseWriter, r *http.Request, fn func(context.Context, string, string) (string, error)) {
	if ifMatch, err := h.authIfMatch(r); err != nil {
		writeProblem(w, err)
	} else if etag, err := fn(r.Context(), r.PathValue("id"), ifMatch); err != nil {
		writeProblem(w, err)
	} else {
		w.Header().Set("ETag", etag)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) TrashTransaction(w http.ResponseWriter, r *http.Request) {
	h.transitionTransaction(w, r, h.transactions.TrashTransaction)
}

func (h *Handler) RestoreTransaction(w http.ResponseWriter, r *http.Request) {
	h.transitionTransaction(w, r, h.transactions.RestoreTransaction)
}

func (h *Handler) DeleteTransaction(w http.ResponseWriter, r *http.Request) {
	if ifMatch, err := h.authIfMatch(r); err != nil {
		writeProblem(w, err)
	} else if err := h.transactions.DeleteTransaction(r.Context(), r.PathValue("transaction_id"), ifMatch); err != nil {
		writeProblem(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *Handler) EmptyTrash(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		writeProblem(w, err)
	} else if err := h.transactions.EmptyTrash(r.Context()); err != nil {
		writeProblem(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}

func decodeTransactionInput(w http.ResponseWriter, r *http.Request) (transactions.CreateTransactionInput, error) {
	fields, err := decodeStrictJSON(w, r, transactionFields)
	if err != nil {
		return transactions.CreateTransactionInput{}, err
	}
	str := func(k string) string { s, _ := fields[k].(string); return s }
	in := transactions.CreateTransactionInput{
		Type: transactions.TransactionType(str("type")), Currency: str("currency"),
		TransactionDate: str("transaction_date"), CategoryID: str("category_id"),
	}
	if s, ok := fields["counterparty_id"].(string); ok {
		in.CounterpartyID = &s
	}
	if s, ok := fields["counterparty_name"].(string); ok {
		in.CounterpartyName = &s
	}
	if s, ok := fields["notes"].(string); ok {
		in.Notes = &s
	}
	if v, ok := fields["amount_cents"].(int64); ok {
		in.AmountCents = &v
	}
	return in, nil
}

func (h *Handler) CreateTransaction(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		writeProblem(w, err)
		return
	}
	keys := r.Header.Values("Idempotency-Key")
	if len(keys) != 1 {
		writeProblem(w, errInvalidRequest)
		return
	}
	in, err := decodeTransactionInput(w, r)
	if err != nil {
		writeProblem(w, err)
		return
	}
	in.IdempotencyKey = keys[0]
	res, err := h.transactions.CreateTransaction(r.Context(), in)
	if err != nil {
		writeProblem(w, err)
		return
	}
	code := http.StatusCreated
	if res.Replayed {
		code = http.StatusOK
	}
	writeJSON(w, code, generated.CreatedTransaction{Id: res.ID})
}

func (h *Handler) GetTransaction(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
		return
	}
	tx, err := h.transactions.GetTransaction(r.Context(), r.PathValue("transaction_id"))
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeTransaction(w, tx)
}

func (h *Handler) UpdateTransaction(w http.ResponseWriter, r *http.Request) {
	ifMatch, err := h.authIfMatch(r)
	var in transactions.CreateTransactionInput
	if err == nil {
		in, err = decodeTransactionInput(w, r)
	}
	if err != nil {
		writeProblem(w, err)
		return
	}
	tx, err := h.transactions.UpdateTransaction(r.Context(), transactions.UpdateTransactionInput{
		ID: r.PathValue("transaction_id"), IfMatch: ifMatch, CreateTransactionInput: in,
	})
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeTransaction(w, tx)
}

func toGeneratedPeriod(p reports.PeriodSummary) generated.DashboardPeriodSummary {
	out := generated.DashboardPeriodSummary{
		StartDate: p.StartDate, EndDate: p.EndDate, IncomeCents: p.IncomeCents,
		NetExpensesCents: p.NetExpensesCents, SavingsCents: p.SavingsCents, SavingsRateBps: p.SavingsRateBps,
		NetInvestmentsCents: p.NetInvestmentsCents, NetCashFlowCents: p.NetCashFlowCents,
	}
	if p.SavingsRateUnavailableReason != "" {
		r := generated.RateUnavailableReason(p.SavingsRateUnavailableReason)
		out.SavingsRateUnavailableReason = &r
	}
	return out
}

func (h *Handler) GetDashboard(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeProblem(w, errInvalidRequest)
		return
	}
	var today string
	for key, vals := range query {
		if key != "today" || len(vals) != 1 || vals[0] == "" {
			writeProblem(w, errInvalidRequest)
			return
		}
		today = vals[0]
	}
	summary, err := h.reports.DashboardSummary(r.Context(), today)
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, generated.DashboardSummary{
		Today: summary.Today, Currency: generated.DashboardSummaryCurrency(summary.Currency),
		HistoryState: generated.DashboardHistoryState(summary.HistoryState),
		MonthToDate:  toGeneratedPeriod(summary.MonthToDate), YearToDate: toGeneratedPeriod(summary.YearToDate),
	})
}

func (h *Handler) GetSession(w http.ResponseWriter, r *http.Request) {
	csrfToken, err := h.auth.Session(r)
	if err != nil {
		writeProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, generated.Session{CsrfToken: csrfToken})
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
