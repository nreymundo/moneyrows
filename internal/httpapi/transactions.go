package httpapi

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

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
	bearer, err := h.auth.AuthorizeSessionOrBearer(r)
	if err != nil {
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
	if bearer && in.CounterpartyID != nil {
		writeProblem(w, errInvalidRequest)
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
