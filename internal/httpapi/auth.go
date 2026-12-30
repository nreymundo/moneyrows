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

func (h *Handler) ListTokens(w http.ResponseWriter, r *http.Request) {
	if _, err := h.auth.Session(r); err != nil {
		writeProblem(w, err)
	} else if tokens, err := h.auth.ListAutomationTokens(r.Context()); err != nil {
		writeProblem(w, err)
	} else {
		items := make([]generated.AutomationToken, len(tokens))
		for i, tok := range tokens {
			items[i] = generated.AutomationToken{Id: tok.ID, Name: tok.Name, CreatedAt: tok.CreatedAt, RevokedAt: tok.RevokedAt}
		}
		writeJSON(w, http.StatusOK, generated.AutomationTokenList{Tokens: items})
	}
}

func (h *Handler) CreateToken(w http.ResponseWriter, r *http.Request) {
	identity, err := h.auth.AuthorizeBrowserWriteIdentity(r)
	var fields map[string]any
	if err == nil {
		fields, err = decodeStrictJSON(w, r, tokenFields)
	}
	if err != nil {
		writeProblem(w, err)
		return
	}
	name, _ := fields["name"].(string)
	if tok, err := h.auth.CreateAutomationToken(r.Context(), identity, name); err != nil {
		writeProblem(w, err)
	} else {
		writeJSON(w, http.StatusCreated, generated.CreatedAutomationToken{Id: tok.ID, Name: tok.Name, CreatedAt: tok.CreatedAt, Secret: tok.Secret})
	}
}

func (h *Handler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.AuthorizeBrowserWrite(r); err != nil {
		writeProblem(w, err)
	} else if err := h.auth.RevokeAutomationToken(r.Context(), r.PathValue("id")); err != nil {
		writeProblem(w, err)
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}
