package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/oauth2"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

const userEmail = "user@example.com"

// fakeGoogle stands in for Google's token and userinfo endpoints. Each
// test sets what the next sign-in returns.
type fakeGoogle struct {
	srv           *httptest.Server
	sub           string
	email         string
	verified      bool
	grantedScopes string
	refreshToken  string
	sawVerifier   bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{
		sub: "sub-1", email: userEmail, verified: true, refreshToken: "refresh-1",
		grantedScopes: "openid https://www.googleapis.com/auth/userinfo.email " + gcal.Scope,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "good-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		f.sawVerifier = r.Form.Get("code_verifier") != ""
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"access_token": "access-1", "token_type": "Bearer", "expires_in": 3600, "scope": f.grantedScopes}
		if f.refreshToken != "" {
			resp["refresh_token"] = f.refreshToken
		}
		json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer access-1" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"sub": f.sub, "email": f.email, "email_verified": f.verified})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

type env struct {
	t         *testing.T
	a         *Auth
	st        *store.Store
	box       *secret.Box
	google    *fakeGoogle
	connected int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st := testmongo.New(t)
	key := make([]byte, 32)
	rand.Read(key)
	box, _ := secret.New(base64.StdEncoding.EncodeToString(key))
	g := newFakeGoogle(t)

	e := &env{t: t, st: st, box: box, google: g}
	e.a = New(Config{
		OAuth: &oauth2.Config{
			ClientID: "client-id", ClientSecret: "client-secret",
			Endpoint:    oauth2.Endpoint{AuthURL: g.srv.URL + "/auth", TokenURL: g.srv.URL + "/token", AuthStyle: oauth2.AuthStyleInParams},
			RedirectURL: "http://localhost:8080/auth/callback",
		},
		UserinfoURL: g.srv.URL + "/userinfo",
	}, st, box, slog.New(slog.NewTextHandler(io.Discard, nil)), func() { e.connected++ })
	return e
}

// toGoogle reads a redirect to Google: its URL and the state cookie set
// with it. ok is false if the response isn't one.
func (e *env) toGoogle(rec *httptest.ResponseRecorder) (u *url.URL, cookie *http.Cookie, ok bool) {
	e.t.Helper()
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusFound || !strings.HasPrefix(loc, e.google.srv.URL+"/auth") {
		return nil, nil, false
	}
	u, _ = url.Parse(loc)
	// The callback clears the old state cookie before setting a new one:
	// the last one wins, as in a browser.
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookie && c.Value != "" {
			cookie = c
		}
	}
	if cookie == nil {
		e.t.Fatal("redirect to Google without a state cookie")
	}
	return u, cookie, true
}

// login runs GET /auth/login and returns Google's URL and the state cookie.
func (e *env) login(query string) (*url.URL, *http.Cookie) {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.a.Login(rec, httptest.NewRequest("GET", "/auth/login"+query, nil))
	u, cookie, ok := e.toGoogle(rec)
	if !ok {
		e.t.Fatalf("login: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	return u, cookie
}

// callback runs GET /auth/callback as if Google had redirected back.
func (e *env) callback(params url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/auth/callback?"+params.Encode(), nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	e.a.Callback(rec, req)
	return rec
}

// approve answers Google's redirect as if the user agreed.
func (e *env) approve(u *url.URL, cookie *http.Cookie) *httptest.ResponseRecorder {
	return e.callback(url.Values{"code": {"good-code"}, "state": {u.Query().Get("state")}}, cookie)
}

// signIn goes through login and the callback, following a second trip to
// Google for the calendar consent if the app asks for one.
func (e *env) signIn(query string) *httptest.ResponseRecorder {
	rec := e.approve(e.login(query))
	if u, cookie, ok := e.toGoogle(rec); ok {
		rec = e.approve(u, cookie)
	}
	return rec
}

func sessionFrom(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	return nil
}

func expectRedirect(t *testing.T, rec *httptest.ResponseRecorder, want string) {
	t.Helper()
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
		t.Fatalf("got %d -> %q, want redirect to %q", rec.Code, rec.Header().Get("Location"), want)
	}
}

// protected returns the status a /api request gets with the given cookie.
func (e *env) protected(c *http.Cookie) int {
	code, _ := e.sessionOf(c)
	return code
}

// sessionOf returns the status a /api request gets with the given cookie,
// and the session RequireSession passed on.
func (e *env) sessionOf(c *http.Cookie) (int, store.Session) {
	req := httptest.NewRequest("GET", "/api/orders", nil)
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	var sess store.Session
	e.a.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sess = SessionFrom(r.Context())
	})).ServeHTTP(rec, req)
	return rec.Code, sess
}

// user reads the user stored for the fake's current Google account.
func (e *env) user() store.User {
	e.t.Helper()
	u, err := e.st.SignInUser(context.Background(), e.google.sub, e.google.email, time.Now())
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func TestFirstSignInAsksWhoThenForCalendar(t *testing.T) {
	e := newEnv(t)

	// First, only who the user is.
	u, cookie := e.login("")
	q := u.Query()
	if strings.Contains(q.Get("scope"), gcal.Scope) || q.Get("access_type") != "" || q.Get("prompt") != "select_account" {
		t.Errorf("first step asked for too much: %s", u)
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Has("login_hint") {
		t.Errorf("missing PKCE, or an unexpected login_hint: %s", u)
	}
	if !cookie.HttpOnly || cookie.Path != "/auth/callback" || cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("state cookie = %+v", cookie)
	}

	// A new user: back to Google for the calendar, same account picked.
	rec := e.approve(u, cookie)
	if sessionFrom(rec) != nil {
		t.Error("session created before calendar access")
	}
	u2, cookie2, ok := e.toGoogle(rec)
	if !ok {
		t.Fatalf("new user not sent back to Google: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	q = u2.Query()
	if !strings.Contains(q.Get("scope"), gcal.Scope) || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("login_hint") != userEmail {
		t.Errorf("second step lacks the calendar consent: %s", u2)
	}
	if q.Get("state") == u.Query().Get("state") {
		t.Error("state reused")
	}

	rec = e.approve(u2, cookie2)
	expectRedirect(t, rec, "/")
	if !e.google.sawVerifier {
		t.Error("code exchange didn't send the PKCE verifier")
	}

	user := e.user()
	token, err := e.box.Open(user.RefreshTokenEnc)
	if err != nil || string(token) != "refresh-1" || user.Email != userEmail || !user.Connected() {
		t.Errorf("stored user: %+v / %q / %v", user, token, err)
	}
	if e.connected != 1 {
		t.Errorf("sync worker woken %d times, want 1", e.connected)
	}

	session := sessionFrom(rec)
	if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", session)
	}
	code, sess := e.sessionOf(session)
	if code != http.StatusOK || sess.Role != store.RoleUser || sess.UserID != user.ID {
		t.Errorf("protected route with session: %d %+v, want user %s", code, sess, user.ID.Hex())
	}
}

func TestLaterSignInOnlyAsksWho(t *testing.T) {
	e := newEnv(t)
	e.signIn("")

	// Signing in again needs one trip to Google and leaves the token alone.
	e.google.refreshToken = ""
	rec := e.approve(e.login(""))
	expectRedirect(t, rec, "/")
	if sessionFrom(rec) == nil {
		t.Error("no session")
	}
	if e.connected != 1 {
		t.Errorf("worker woken %d times, want 1", e.connected)
	}
	if token, _ := e.box.Open(e.user().RefreshTokenEnc); string(token) != "refresh-1" {
		t.Errorf("token = %q", token)
	}
}

func TestReconnectAsksForConsentAgain(t *testing.T) {
	e := newEnv(t)
	e.signIn("")
	e.st.SetNeedsReconnect(context.Background(), e.user().ID)

	rec := e.approve(e.login(""))
	u, _, ok := e.toGoogle(rec)
	if !ok || u.Query().Get("prompt") != "consent" {
		t.Fatalf("needs_reconnect should send the user to the consent screen: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	e.google.refreshToken = "refresh-2"
	expectRedirect(t, e.signIn(""), "/")

	user := e.user()
	token, _ := e.box.Open(user.RefreshTokenEnc)
	if user.NeedsReconnect || string(token) != "refresh-2" {
		t.Errorf("after reconnect: needs_reconnect=%v token=%q", user.NeedsReconnect, token)
	}

	if u, _ := e.login("?reconnect=1"); u.Query().Get("prompt") != "consent" || !strings.Contains(u.Query().Get("scope"), gcal.Scope) {
		t.Error("?reconnect=1 should ask for the consent straight away")
	}
}

func TestEachGoogleAccountIsItsOwnUser(t *testing.T) {
	e := newEnv(t)
	recA := e.signIn("")
	a := e.user()

	e.google.sub, e.google.email, e.google.refreshToken = "sub-2", "Outra@Example.com", "refresh-b"
	recB := e.signIn("")
	b := e.user()

	if a.ID == b.ID || b.Email != "outra@example.com" {
		t.Fatalf("users: %+v / %+v", a, b)
	}
	if e.connected != 2 {
		t.Errorf("worker woken %d times, want 2", e.connected)
	}
	_, sessA := e.sessionOf(sessionFrom(recA))
	_, sessB := e.sessionOf(sessionFrom(recB))
	if sessA.UserID != a.ID || sessB.UserID != b.ID {
		t.Errorf("sessions: %+v / %+v", sessA, sessB)
	}
	// The first user's token is untouched.
	if token, _ := e.box.Open(a.RefreshTokenEnc); string(token) != "refresh-1" {
		t.Errorf("first user's token = %q", token)
	}
}

func TestChangedEmailKeepsTheUser(t *testing.T) {
	e := newEnv(t)
	e.signIn("")
	before := e.user()

	e.google.email = "novo@example.com"
	expectRedirect(t, e.signIn(""), "/")
	after := e.user()
	if after.ID != before.ID || after.Email != "novo@example.com" {
		t.Errorf("after email change: %+v, want the same user with the new email", after)
	}
}

func TestUnverifiedEmailIsRejected(t *testing.T) {
	e := newEnv(t)
	e.google.verified = false
	rec := e.signIn("")
	expectRedirect(t, rec, "/?erro=conta")
	if sessionFrom(rec) != nil {
		t.Error("session created for an unverified account")
	}
}

func TestUntickedCalendarPermission(t *testing.T) {
	e := newEnv(t)
	e.google.grantedScopes = "openid https://www.googleapis.com/auth/userinfo.email"
	rec := e.signIn("")
	expectRedirect(t, rec, "/?erro=agenda")
	if sessionFrom(rec) != nil {
		t.Error("session created without calendar access")
	}
}

func TestCallbackRejectsBadState(t *testing.T) {
	e := newEnv(t)
	u, cookie := e.login("")
	state := u.Query().Get("state")

	expectRedirect(t, e.callback(url.Values{"code": {"good-code"}, "state": {"forged"}}, cookie), "/?erro=falha")
	expectRedirect(t, e.callback(url.Values{"code": {"good-code"}, "state": {state}}, nil), "/?erro=falha")
	expectRedirect(t, e.callback(url.Values{"error": {"access_denied"}, "state": {state}}, cookie), "/?erro=falha")
	expectRedirect(t, e.callback(url.Values{"code": {"bad-code"}, "state": {state}}, cookie), "/?erro=falha")
}

func TestRequireSession(t *testing.T) {
	e := newEnv(t)
	if code := e.protected(nil); code != http.StatusUnauthorized {
		t.Errorf("no cookie: %d", code)
	}
	if code := e.protected(&http.Cookie{Name: sessionCookie, Value: "made-up"}); code != http.StatusUnauthorized {
		t.Errorf("unknown session: %d", code)
	}

	token, _ := e.a.NewSession(context.Background(), bson.NewObjectID())
	cookie := &http.Cookie{Name: sessionCookie, Value: token}
	if code := e.protected(cookie); code != http.StatusOK {
		t.Errorf("valid session: %d", code)
	}

	// 91 days later the session has expired. (MongoDB's TTL index removes
	// it eventually; until then the expiry check refuses it.)
	later := time.Now().Add(91 * 24 * time.Hour)
	e.a.now = func() time.Time { return later }
	if code := e.protected(cookie); code != http.StatusUnauthorized {
		t.Errorf("expired session: %d", code)
	}
}

func TestSessionStoredOnlyAsHash(t *testing.T) {
	e := newEnv(t)
	token, _ := e.a.NewSession(context.Background(), bson.NewObjectID())
	now := time.Now()
	if ok, _ := e.st.SessionIsValid(context.Background(), hashToken(token), now); !ok {
		t.Fatal("session not stored under its hash")
	}
	if ok, _ := e.st.SessionIsValid(context.Background(), token, now); ok {
		t.Error("raw session token stored in the database")
	}
}

func TestLogout(t *testing.T) {
	e := newEnv(t)
	token, _ := e.a.NewSession(context.Background(), bson.NewObjectID())
	cookie := &http.Cookie{Name: sessionCookie, Value: token}

	// Not JSON: refused, session still valid.
	req := httptest.NewRequest("POST", "/auth/logout", nil)
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	e.a.Logout(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType || e.protected(cookie) != http.StatusOK {
		t.Fatalf("non-JSON logout: %d", rec.Code)
	}

	req = httptest.NewRequest("POST", "/auth/logout", strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(cookie)
	rec = httptest.NewRecorder()
	e.a.Logout(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}
	if e.protected(cookie) != http.StatusUnauthorized {
		t.Error("session still valid after logout")
	}
}
