package httpapi

import (
	"net/http"

	"github.com/nreymundo/moneyrows/internal/httpapi/generated"
)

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
