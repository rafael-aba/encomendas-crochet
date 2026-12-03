// Package auth is the app's login: Google sign-in limited to one account
// (with the calendar connection that comes with it), a read-only admin
// sign-in with a username and password, and cookie sessions.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// GoogleUserinfoURL returns the signed-in account's email.
const GoogleUserinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"

const (
	sessionCookie = "encomendas_sessao"
	stateCookie   = "encomendas_oauth"
	sessionTTL    = 90 * 24 * time.Hour
	stateTTL      = 10 * time.Minute
)

type Config struct {
	// OAuth holds the client id/secret, Google's endpoints and the
	// redirect address. Its Scopes are ignored: each login picks its own.
	OAuth        *oauth2.Config
	AllowedEmail string
	Secure       bool   // Secure flag on cookies (true when served over https)
	UserinfoURL  string // GoogleUserinfoURL; tests point it at a fake

	// AdminUser and AdminPassword enable the admin sign-in; empty: off.
	AdminUser     string
	AdminPassword string
}

type Auth struct {
	cfg       Config
	st        *store.Store
	box       *secret.Box
	log       *slog.Logger
	onConnect func() // wakes the sync worker after a (re)connection
	now       func() time.Time
	attempts  *attemptLimiter // failed admin logins
}

func New(cfg Config, st *store.Store, box *secret.Box, log *slog.Logger, onConnect func()) *Auth {
	if onConnect == nil {
		onConnect = func() {}
	}
	return &Auth{cfg: cfg, st: st, box: box, log: log, onConnect: onConnect,
		now:      func() time.Time { return store.Stamp(time.Now()) },
		attempts: newAttemptLimiter()}
}

// Login (GET /auth/login) sends the user to Google.
//
// The first time, or when the stored access stopped working, it asks for
// the calendar scope with a refresh token (access_type=offline) and forces
// the consent screen, which is the only way Google hands out a refresh
// token again. Any other time the session has merely expired, so it only
// asks who the user is: one tap on the account, no consent screen.
// /auth/login?reconnect=1 forces the full flow.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	acct, err := a.st.GetGoogleAccount(r.Context())
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		a.fail(w, r, "falha", "read account", err)
		return
	}
	connect := errors.Is(err, store.ErrNotFound) || acct.NeedsReconnect || r.URL.Query().Get("reconnect") == "1"

	state := randomToken()
	verifier := oauth2.GenerateVerifier() // PKCE: proves the callback comes from this same browser flow
	mode := "login"
	scopes := []string{"openid", "email"}
	opts := []oauth2.AuthCodeOption{
		oauth2.S256ChallengeOption(verifier),
		oauth2.SetAuthURLParam("login_hint", a.cfg.AllowedEmail),
	}
	if connect {
		mode = "connect"
		scopes = append(scopes, gcal.Scope)
		opts = append(opts, oauth2.AccessTypeOffline, oauth2.SetAuthURLParam("prompt", "consent"))
	} else {
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "select_account"))
	}

	// state, verifier and mode ride in a short-lived cookie that only the
	// callback sees. base64url and hex never contain "|".
	http.SetCookie(w, &http.Cookie{
		Name:     stateCookie,
		Value:    state + "|" + verifier + "|" + mode,
		Path:     "/auth/callback",
		MaxAge:   int(stateTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.cfg.Secure,
		SameSite: http.SameSiteLaxMode, // Lax: sent on Google's top-level redirect back
	})

	cfg := *a.cfg.OAuth
	cfg.Scopes = scopes
	http.Redirect(w, r, cfg.AuthCodeURL(state, opts...), http.StatusFound)
}

// Callback (GET /auth/callback) finishes the sign-in Google redirected back
// from. Any problem sends the user to the login screen with ?erro=<code>.
func (a *Auth) Callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cookie, cookieErr := r.Cookie(stateCookie)
	// The state cookie is single-use.
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/auth/callback", MaxAge: -1, HttpOnly: true, Secure: a.cfg.Secure})

	if e := r.URL.Query().Get("error"); e != "" {
		a.fail(w, r, "falha", "Google returned an error", errors.New(e)) // e.g. access_denied: the user cancelled
		return
	}
	if cookieErr != nil {
		a.fail(w, r, "falha", "no state cookie (expired, or a different browser)", cookieErr)
		return
	}
	parts := strings.Split(cookie.Value, "|")
	if len(parts) != 3 || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(r.URL.Query().Get("state"))) != 1 {
		a.fail(w, r, "falha", "state mismatch", nil)
		return
	}
	verifier, connect := parts[1], parts[2] == "connect"

	tok, err := a.cfg.OAuth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		a.fail(w, r, "falha", "exchange code", err)
		return
	}

	// Who signed in? The userinfo answer comes straight from Google over
	// TLS, using the access token Google just issued us, so it can be
	// trusted without verifying the ID token's signature ourselves.
	email, verified, err := a.userinfo(ctx, tok)
	if err != nil {
		a.fail(w, r, "falha", "userinfo", err)
		return
	}
	if !verified || !strings.EqualFold(email, a.cfg.AllowedEmail) {
		a.fail(w, r, "conta", "account not allowed", fmt.Errorf("%s (verified=%v)", email, verified))
		return
	}

	if connect {
		if code, err := a.saveConnection(ctx, tok, email); err != nil {
			a.fail(w, r, code, "save connection", err)
			return
		}
		a.onConnect()
	}

	token, err := a.NewSession(ctx)
	if err != nil {
		a.fail(w, r, "falha", "create session", err)
		return
	}
	http.SetCookie(w, a.sessionCookie(token, int(sessionTTL.Seconds())))
	a.log.Info("signed in", "connected_calendar", connect)
	http.Redirect(w, r, "/", http.StatusFound)
}

// saveConnection stores the refresh token after checking Google really
// granted calendar access: the consent screen lets people untick it.
// It returns the ?erro= code to show if it fails.
func (a *Auth) saveConnection(ctx context.Context, tok *oauth2.Token, email string) (string, error) {
	granted, _ := tok.Extra("scope").(string)
	if !slices.Contains(strings.Fields(granted), gcal.Scope) {
		return "agenda", fmt.Errorf("calendar scope not granted (got %q)", granted)
	}
	if tok.RefreshToken == "" {
		return "falha", errors.New("no refresh token in the response")
	}

	prev, err := a.st.GetGoogleAccount(ctx)
	changedAccount := err == nil && !strings.EqualFold(prev.Email, email)

	err = a.st.SaveGoogleAccount(ctx, email, a.box.Seal([]byte(tok.RefreshToken)), a.now())
	if err != nil {
		return "falha", err
	}
	if changedAccount {
		// The old calendar belongs to the old account: start over in the
		// new one.
		a.log.Warn("a different Google account was connected; the calendar will be rebuilt", "old", prev.Email)
		if err := a.st.ResetCalendar(ctx); err != nil {
			return "falha", err
		}
	}
	return "", nil
}

func (a *Auth) userinfo(ctx context.Context, tok *oauth2.Token) (email string, verified bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.UserinfoURL, nil)
	if err != nil {
		return "", false, err
	}
	tok.SetAuthHeader(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("userinfo: HTTP %d", resp.StatusCode)
	}
	var info struct {
		Email         string `json:"email"`
		EmailVerified bool   `json:"email_verified"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", false, err
	}
	return info.Email, info.EmailVerified, nil
}

// fail logs the real reason and sends the user back to the login screen with a
// short code the frontend turns into a message in Portuguese.
func (a *Auth) fail(w http.ResponseWriter, r *http.Request, code, what string, err error) {
	a.log.Warn("sign-in failed", "reason", what, "error", err)
	http.Redirect(w, r, "/?erro="+code, http.StatusFound)
}

// NewSession stores a new user session and returns the cookie value.
func (a *Auth) NewSession(ctx context.Context) (string, error) {
	return a.newSession(ctx, store.RoleUser, sessionTTL)
}

// newSession stores a session with the given role and lifetime. Only the
// cookie value's SHA-256 is kept in the database.
func (a *Auth) newSession(ctx context.Context, role string, ttl time.Duration) (string, error) {
	token := randomToken()
	now := a.now()
	err := a.st.CreateSession(ctx, hashToken(token), role, now, now.Add(ttl))
	return token, err
}

// Logout (POST /auth/logout) ends the current session. Like every other
// write, it must be sent as JSON, which a form on another site can't do.
func (a *Auth) Logout(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "Envie os dados como JSON (Content-Type: application/json).")
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := a.st.DeleteSession(r.Context(), hashToken(c.Value)); err != nil {
			a.log.Error("logout", "error", err)
		}
	}
	http.SetCookie(w, a.sessionCookie("", -1))
	w.WriteHeader(http.StatusNoContent)
}

// RequireSession lets a request through only with a valid session cookie,
// and records the session's role in the request context (see RoleFrom).
func (a *Auth) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err == nil && c.Value != "" {
			role, ok, err := a.st.SessionRole(r.Context(), hashToken(c.Value), a.now())
			if err != nil {
				a.log.Error("check session", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "Algo deu errado. Tente de novo.")
				return
			}
			if ok {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), roleKey{}, role)))
				return
			}
		}
		writeJSONError(w, http.StatusUnauthorized, "Faça login para continuar.")
	})
}

func (a *Auth) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     sessionCookie,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   a.cfg.Secure,
		SameSite: http.SameSiteLaxMode,
	}
}

// SessionCookieName is exported for tests in other packages.
const SessionCookieName = sessionCookie

func randomToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}
