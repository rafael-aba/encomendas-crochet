// Package auth is the app's login: Google sign-in for any Google account
// (each becomes a user with their own orders and calendar connection), a
// read-only admin sign-in with a username and password, and cookie
// sessions.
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

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/oauth2"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// GoogleUserinfoURL returns the signed-in account's id and email.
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
	OAuth       *oauth2.Config
	Secure      bool   // Secure flag on cookies (true when served over https)
	UserinfoURL string // GoogleUserinfoURL; tests point it at a fake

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
// It only asks who the user is: one tap on the account, no consent screen.
// Who that is becomes known in the callback, which comes back here for the
// calendar consent if that user hasn't granted it yet, or if the stored
// access stopped working. /auth/login?reconnect=1 asks for the consent
// straight away.
func (a *Auth) Login(w http.ResponseWriter, r *http.Request) {
	a.startFlow(w, r, r.URL.Query().Get("reconnect") == "1", "")
}

// startFlow redirects to Google. connect asks for the calendar scope with a
// refresh token (access_type=offline) and forces the consent screen, which
// is the only way Google hands out a refresh token again. hint, if set,
// picks the Google account in advance.
func (a *Auth) startFlow(w http.ResponseWriter, r *http.Request, connect bool, hint string) {
	state := randomToken()
	verifier := oauth2.GenerateVerifier() // PKCE: proves the callback comes from this same browser flow
	mode := "login"
	scopes := []string{"openid", "email"}
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(verifier)}
	if hint != "" {
		opts = append(opts, oauth2.SetAuthURLParam("login_hint", hint))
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
	info, err := a.userinfo(ctx, tok)
	if err != nil {
		a.fail(w, r, "falha", "userinfo", err)
		return
	}
	if info.Sub == "" || info.Email == "" || !info.EmailVerified {
		a.fail(w, r, "conta", "unusable account", fmt.Errorf("sub=%q email=%q verified=%v", info.Sub, info.Email, info.EmailVerified))
		return
	}
	user, err := a.st.SignInUser(ctx, info.Sub, info.Email, a.now())
	if err != nil {
		a.fail(w, r, "falha", "save user", err)
		return
	}

	switch {
	case connect:
		if code, err := a.saveConnection(ctx, tok, user.ID); err != nil {
			a.fail(w, r, code, "save connection", err)
			return
		}
		a.onConnect()
	case !user.Connected():
		// A new user, or Google stopped accepting the stored access: back
		// to Google once more, for the calendar consent this time, with the
		// same account already picked.
		a.log.Info("calendar access needed; asking for consent", "user", user.ID.Hex())
		a.startFlow(w, r, true, info.Email)
		return
	}

	token, err := a.NewSession(ctx, user.ID)
	if err != nil {
		a.fail(w, r, "falha", "create session", err)
		return
	}
	http.SetCookie(w, a.sessionCookie(token, int(sessionTTL.Seconds())))
	a.log.Info("signed in", "user", user.ID.Hex(), "connected_calendar", connect)
	http.Redirect(w, r, "/", http.StatusFound)
}

// saveConnection stores the refresh token after checking Google really
// granted calendar access: the consent screen lets people untick it.
// It returns the ?erro= code to show if it fails.
func (a *Auth) saveConnection(ctx context.Context, tok *oauth2.Token, userID bson.ObjectID) (string, error) {
	granted, _ := tok.Extra("scope").(string)
	if !slices.Contains(strings.Fields(granted), gcal.Scope) {
		return "agenda", fmt.Errorf("calendar scope not granted (got %q)", granted)
	}
	if tok.RefreshToken == "" {
		return "falha", errors.New("no refresh token in the response")
	}

	if err := a.st.SaveUserToken(ctx, userID, a.box.Seal([]byte(tok.RefreshToken)), a.now()); err != nil {
		return "falha", err
	}
	return "", nil
}

type userinfo struct {
	Sub           string `json:"sub"` // Google's id for the account; never changes
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

func (a *Auth) userinfo(ctx context.Context, tok *oauth2.Token) (userinfo, error) {
	var info userinfo
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.cfg.UserinfoURL, nil)
	if err != nil {
		return info, err
	}
	tok.SetAuthHeader(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return info, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return info, fmt.Errorf("userinfo: HTTP %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&info)
	return info, err
}

// fail logs the real reason and sends the user back to the login screen with a
// short code the frontend turns into a message in Portuguese.
func (a *Auth) fail(w http.ResponseWriter, r *http.Request, code, what string, err error) {
	a.log.Warn("sign-in failed", "reason", what, "error", err)
	http.Redirect(w, r, "/?erro="+code, http.StatusFound)
}

// NewSession stores a new session for the user and returns the cookie
// value.
func (a *Auth) NewSession(ctx context.Context, userID bson.ObjectID) (string, error) {
	return a.newSession(ctx, store.RoleUser, &userID, sessionTTL)
}

// newSession stores a session with the given role, user (nil for the
// admin) and lifetime. Only the cookie value's SHA-256 is kept in the
// database.
func (a *Auth) newSession(ctx context.Context, role string, userID *bson.ObjectID, ttl time.Duration) (string, error) {
	token := randomToken()
	now := a.now()
	err := a.st.CreateSession(ctx, hashToken(token), role, userID, now, now.Add(ttl))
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
// and records the session in the request context (see SessionFrom).
func (a *Auth) RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err == nil && c.Value != "" {
			sess, ok, err := a.st.GetSession(r.Context(), hashToken(c.Value), a.now())
			if err != nil {
				a.log.Error("check session", "error", err)
				writeJSONError(w, http.StatusInternalServerError, "Algo deu errado. Tente de novo.")
				return
			}
			if ok {
				next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), sessionKey{}, sess)))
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
