package api

import (
	"errors"
	"net/http"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// GET /api/me: who is connected, and whether calendar sync is working.
// calendar is "ok", or "reconnect" when Google rejected the stored access
// (or nothing is connected) and the user needs to sign in with consent again.
func (s *server) me(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Role     string `json:"role"`     // "user" or "admin" (read-only)
		Email    string `json:"email"`    // the connected Google account; empty for the admin
		Calendar string `json:"calendar"` // "ok" or "reconnect"
	}{Role: auth.RoleFrom(r.Context()), Calendar: "reconnect"}

	acct, err := s.st.GetGoogleAccount(r.Context())
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		s.internalError(w, r, err)
		return
	default:
		if out.Role != store.RoleAdmin {
			out.Email = acct.Email
		}
		if !acct.NeedsReconnect {
			out.Calendar = "ok"
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/orders/{id}/sync: "Tentar sincronizar agora". Skips the rest
// of the retry wait and wakes the worker; the result shows up in the
// order's syncState shortly after.
func (s *server) retrySync(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	found, err := s.st.RetryOrderSync(r.Context(), id)
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	if !found {
		writeNotFound(w)
		return
	}
	s.nudge()
	writeJSON(w, http.StatusAccepted, struct{}{})
}
