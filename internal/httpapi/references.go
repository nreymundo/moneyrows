package httpapi

import (
	"net/http"

	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
	"github.com/nreymundo/moneyrows/internal/transactions"
)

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
	if _, err := h.auth.AuthorizeSessionOrBearer(r); err != nil {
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
