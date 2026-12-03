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

	"golang.org/x/oauth2"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

const allowed = "user@example.com"

// fakeGoogle stands in for Google's token and userinfo endpoints. Each
// test sets what the next sign-in returns.
type fakeGoogle struct {
	srv           *httptest.Server
	email         string
	verified      bool
	grantedScopes string
	refreshToken  string
	sawVerifier   bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	f := &fakeGoogle{
		email: allowed, verified: true, refreshToken: "refresh-1",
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
		json.NewEncoder(w).Encode(map[string]any{"email": f.email, "email_verified": f.verified})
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
		AllowedEmail: allowed,
		UserinfoURL:  g.srv.URL + "/userinfo",
	}, st, box, slog.New(slog.NewTextHandler(io.Discard, nil)), func() { e.connected++ })
	return e
}

// login runs GET /auth/login and returns Google's URL and the state cookie.
func (e *env) login(query string) (*url.URL, *http.Cookie) {
	e.t.Helper()
	rec := httptest.NewRecorder()
	e.a.Login(rec, httptest.NewRequest("GET", "/auth/login"+query, nil))
	if rec.Code != http.StatusFound {
		e.t.Fatalf("login status %d", rec.Code)
	}
	u, _ := url.Parse(rec.Header().Get("Location"))
	for _, c := range rec.Result().Cookies() {
		if c.Name == stateCookie {
			return u, c
		}
	}
	e.t.Fatal("no state cookie")
	return nil, nil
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

// signIn goes through login and a successful-looking callback.
func (e *env) signIn(query string) *httptest.ResponseRecorder {
	u, cookie := e.login(query)
	return e.callback(url.Values{"code": {"good-code"}, "state": {u.Query().Get("state")}}, cookie)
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
	req := httptest.NewRequest("GET", "/api/orders", nil)
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.a.RequireSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rec, req)
	return rec.Code
}

func TestFirstLoginAsksForCalendarAndStoresToken(t *testing.T) {
	e := newEnv(t)
	u, cookie := e.login("")

	q := u.Query()
	if !strings.Contains(q.Get("scope"), gcal.Scope) || q.Get("access_type") != "offline" || q.Get("prompt") != "consent" {
		t.Errorf("first login URL lacks the calendar consent: %s", u)
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" || q.Get("login_hint") != allowed {
		t.Errorf("missing PKCE or login_hint: %s", u)
	}
	if !cookie.HttpOnly || cookie.Path != "/auth/callback" || cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("state cookie = %+v", cookie)
	}

	rec := e.callback(url.Values{"code": {"good-code"}, "state": {q.Get("state")}}, cookie)
	expectRedirect(t, rec, "/")
	if !e.google.sawVerifier {
		t.Error("code exchange didn't send the PKCE verifier")
	}

	acct, err := e.st.GetGoogleAccount(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	token, err := e.box.Open(acct.RefreshTokenEnc)
	if err != nil || string(token) != "refresh-1" || acct.Email != allowed {
		t.Errorf("stored account: %s / %q / %v", acct.Email, token, err)
	}
	if e.connected != 1 {
		t.Errorf("sync worker woken %d times, want 1", e.connected)
	}

	session := sessionFrom(rec)
	if session == nil || !session.HttpOnly || session.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie = %+v", session)
	}
	if code := e.protected(session); code != http.StatusOK {
		t.Errorf("protected route with session: %d", code)
	}
}

func TestLaterLoginOnlyAsksWhoSheIs(t *testing.T) {
	e := newEnv(t)
	e.signIn("")

	u, _ := e.login("")
	q := u.Query()
	if strings.Contains(q.Get("scope"), gcal.Scope) || q.Get("access_type") != "" || q.Get("prompt") != "select_account" {
		t.Errorf("later login asked for too much: %s", u)
	}

	// Signing in again this way leaves the stored token alone.
	e.google.refreshToken = ""
	rec := e.signIn("")
	expectRedirect(t, rec, "/")
	if sessionFrom(rec) == nil {
		t.Error("no session")
	}
	if e.connected != 1 {
		t.Errorf("worker woken %d times, want 1", e.connected)
	}
}

func TestReconnectAsksForConsentAgain(t *testing.T) {
	e := newEnv(t)
	e.signIn("")
	e.st.SetNeedsReconnect(context.Background())

	u, _ := e.login("")
	if u.Query().Get("prompt") != "consent" {
		t.Fatalf("needs_reconnect should force consent: %s", u)
	}
	e.google.refreshToken = "refresh-2"
	expectRedirect(t, e.signIn(""), "/")

	acct, _ := e.st.GetGoogleAccount(context.Background())
	token, _ := e.box.Open(acct.RefreshTokenEnc)
	if acct.NeedsReconnect || string(token) != "refresh-2" {
		t.Errorf("after reconnect: needs_reconnect=%v token=%q", acct.NeedsReconnect, token)
	}

	if u, _ := e.login("?reconnect=1"); u.Query().Get("prompt") != "consent" {
		t.Error("?reconnect=1 should force consent")
	}
}

func TestOtherAccountIsRejected(t *testing.T) {
	e := newEnv(t)
	e.google.email = "intruso@example.com"
	rec := e.signIn("")
	expectRedirect(t, rec, "/?erro=conta")
	if sessionFrom(rec) != nil {
		t.Error("session created for the wrong account")
	}
	if _, err := e.st.GetGoogleAccount(context.Background()); err != store.ErrNotFound {
		t.Errorf("account stored for the wrong account: %v", err)
	}
}

func TestEmailCaseDoesNotMatter(t *testing.T) {
	e := newEnv(t)
	e.google.email = "User@Example.com"
	expectRedirect(t, e.signIn(""), "/")
}

func TestUnverifiedEmailIsRejected(t *testing.T) {
	e := newEnv(t)
	e.google.verified = false
	expectRedirect(t, e.signIn(""), "/?erro=conta")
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

func TestConnectingAnotherAccountRebuildsCalendar(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Now()
	e.st.SaveGoogleAccount(ctx, "antiga@example.com", e.box.Seal([]byte("old")), now)
	oldCal, oldEvt := "old-cal", "old-evt"
	e.st.SetCalendarID(ctx, &oldCal)
	o, _ := e.st.CreateOrder(ctx, store.OrderFields{ClientName: "Ana", Piece: "Touca", Status: "waiting", DueDate: "2026-12-20"}, now)
	e.st.SetOrderEventID(ctx, o.ID, &oldEvt)

	expectRedirect(t, e.signIn("?reconnect=1"), "/")

	acct, _ := e.st.GetGoogleAccount(ctx)
	if acct.Email != allowed || acct.CalendarID != nil {
		t.Errorf("account after switch: %s, calendar %v", acct.Email, acct.CalendarID)
	}
	got, _ := e.st.GetOrder(ctx, o.ID)
	if got.GoogleEventID != nil || got.SyncState != "pending" {
		t.Errorf("order not reset: %+v", got)
	}
}

func TestRequireSession(t *testing.T) {
	e := newEnv(t)
	if code := e.protected(nil); code != http.StatusUnauthorized {
		t.Errorf("no cookie: %d", code)
	}
	if code := e.protected(&http.Cookie{Name: sessionCookie, Value: "made-up"}); code != http.StatusUnauthorized {
		t.Errorf("unknown session: %d", code)
	}

	token, _ := e.a.NewSession(context.Background())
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
	token, _ := e.a.NewSession(context.Background())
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
	token, _ := e.a.NewSession(context.Background())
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
