package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// Admin sessions are short: the admin signs in now and then to look, not
// every day like the user.
const adminSessionTTL = 12 * time.Hour

// AdminStatus (GET /auth/admin-login) tells the sign-in screen whether to
// offer the admin sign-in: {"enabled": true|false}.
func (a *Auth) AdminStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{"enabled": a.cfg.AdminUser != ""})
}

// AdminLogin (POST /auth/admin-login) signs the admin in with ADMIN_USER
// and ADMIN_PASSWORD, sent as JSON {"username": "...", "password": "..."}.
// The admin reads every user's orders, and the session is read-only (see
// ReadOnlyForAdmin).
func (a *Auth) AdminLogin(w http.ResponseWriter, r *http.Request) {
	if a.cfg.AdminUser == "" {
		writeJSONError(w, http.StatusNotFound, "O acesso de administrador está desativado.")
		return
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "Envie os dados como JSON (Content-Type: application/json).")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Dados inválidos.")
		return
	}

	addr := clientAddr(r)
	now := a.now()
	if a.attempts.blocked(addr, now) {
		a.log.Warn("admin sign-in blocked: too many failed attempts", "addr", addr)
		writeJSONError(w, http.StatusTooManyRequests, "Muitas tentativas. Tente de novo em alguns minutos.")
		return
	}
	if !a.adminMatches(in.Username, in.Password) {
		a.attempts.failed(addr, now)
		a.log.Warn("admin sign-in failed", "addr", addr) // never the password
		writeJSONError(w, http.StatusUnauthorized, "Usuário ou senha incorretos.")
		return
	}
	a.attempts.succeeded(addr)

	token, err := a.newSession(r.Context(), store.RoleAdmin, nil, adminSessionTTL)
	if err != nil {
		a.log.Error("admin sign-in: create session", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "Algo deu errado. Tente de novo.")
		return
	}
	http.SetCookie(w, a.sessionCookie(token, int(adminSessionTTL.Seconds())))
	a.log.Info("admin signed in", "addr", addr)
	w.WriteHeader(http.StatusNoContent)
}

// adminMatches compares both values in constant time. Hashing first makes
// the inputs the same length, so the time taken reveals nothing about how
// long or how close a guess was.
func (a *Auth) adminMatches(user, password string) bool {
	hu, eu := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(a.cfg.AdminUser))
	hp, ep := sha256.Sum256([]byte(password)), sha256.Sum256([]byte(a.cfg.AdminPassword))
	userOK := subtle.ConstantTimeCompare(hu[:], eu[:])
	passOK := subtle.ConstantTimeCompare(hp[:], ep[:])
	return userOK&passOK == 1
}

// clientAddr is the address the connection came from. Headers such as
// X-Forwarded-For are ignored on purpose: anyone can send them.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---------------------------------------------------------------------------
// Sessions in requests

type sessionKey struct{}

// SessionFrom returns the session RequireSession put in the request
// context: the role (store.RoleUser or store.RoleAdmin) and, for a user,
// who they are. Outside /api it is the zero Session.
func SessionFrom(ctx context.Context) store.Session {
	sess, _ := ctx.Value(sessionKey{}).(store.Session)
	return sess
}

// RoleFrom returns the signed-in role, or "" outside /api.
func RoleFrom(ctx context.Context) string { return SessionFrom(ctx).Role }

// ReadOnlyForAdmin lets admin sessions read but not change anything: every
// request from an admin other than GET or HEAD is refused. It must sit
// inside RequireSession, which sets the role.
func ReadOnlyForAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if RoleFrom(r.Context()) == store.RoleAdmin && r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSONError(w, http.StatusForbidden, "Acesso somente leitura.")
			return
		}
		next.ServeHTTP(w, r)
	})
}
