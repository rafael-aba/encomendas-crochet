package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

const (
	adminUser = "admin"
	adminPass = "correct-horse-battery"
)

func enableAdmin(e *env) {
	e.a.cfg.AdminUser, e.a.cfg.AdminPassword = adminUser, adminPass
}

// adminLogin posts credentials from the given client address.
func (e *env) adminLogin(user, pass, addr string) *httptest.ResponseRecorder {
	e.t.Helper()
	body, _ := json.Marshal(map[string]string{"username": user, "password": pass})
	req := httptest.NewRequest("POST", "/auth/admin-login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = addr + ":40000"
	rec := httptest.NewRecorder()
	e.a.AdminLogin(rec, req)
	return rec
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	json.Unmarshal(rec.Body.Bytes(), &body)
	return body["error"]
}

func TestAdminStatus(t *testing.T) {
	e := newEnv(t)
	status := func() bool {
		rec := httptest.NewRecorder()
		e.a.AdminStatus(rec, httptest.NewRequest("GET", "/auth/admin-login", nil))
		var body struct{ Enabled bool }
		json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Enabled
	}
	if status() {
		t.Error("enabled without ADMIN_USER")
	}
	enableAdmin(e)
	if !status() {
		t.Error("not enabled with ADMIN_USER set")
	}
}

func TestAdminLoginIsOffByDefault(t *testing.T) {
	e := newEnv(t)
	if rec := e.adminLogin(adminUser, adminPass, "10.0.0.1"); rec.Code != http.StatusNotFound {
		t.Errorf("status %d, want 404", rec.Code)
	}
}

func TestAdminLoginCreatesReadOnlySession(t *testing.T) {
	e := newEnv(t)
	enableAdmin(e)

	rec := e.adminLogin(adminUser, adminPass, "10.0.0.1")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	cookie := sessionFrom(rec)
	if cookie == nil || !cookie.HttpOnly || cookie.MaxAge != int((12*time.Hour).Seconds()) {
		t.Fatalf("cookie = %+v", cookie)
	}
	sess, ok, _ := e.st.GetSession(context.Background(), hashToken(cookie.Value), time.Now())
	if !ok || sess.Role != store.RoleAdmin || !sess.UserID.IsZero() {
		t.Errorf("session %+v ok=%v, want admin with no user", sess, ok)
	}

	// The admin session ends after 12 hours.
	later := time.Now().Add(13 * time.Hour)
	e.a.now = func() time.Time { return later }
	if code := e.protected(cookie); code != http.StatusUnauthorized {
		t.Errorf("after 13 h: %d, want 401", code)
	}
}

func TestAdminLoginRejectsWrongCredentials(t *testing.T) {
	e := newEnv(t)
	enableAdmin(e)
	wrongPass := e.adminLogin(adminUser, "not-the-password", "10.0.0.1")
	wrongUser := e.adminLogin("root", adminPass, "10.0.0.1")
	for _, rec := range []*httptest.ResponseRecorder{wrongPass, wrongUser} {
		if rec.Code != http.StatusUnauthorized || sessionFrom(rec) != nil {
			t.Errorf("status %d, cookie %v", rec.Code, sessionFrom(rec))
		}
		// Same message either way: it doesn't say which part was wrong.
		if got := errorOf(t, rec); got != "Usuário ou senha incorretos." {
			t.Errorf("error = %q", got)
		}
	}
}

func TestAdminLoginNeedsJSON(t *testing.T) {
	e := newEnv(t)
	enableAdmin(e)
	req := httptest.NewRequest("POST", "/auth/admin-login", strings.NewReader("username=admin&password=x"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	e.a.AdminLogin(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("status %d, want 415", rec.Code)
	}
}

func TestAdminLoginBrakesGuessingPerAddress(t *testing.T) {
	e := newEnv(t)
	enableAdmin(e)
	now := time.Now()
	e.a.now = func() time.Time { return now }

	for i := range 5 {
		if rec := e.adminLogin(adminUser, "guess", "10.0.0.1"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i+1, rec.Code)
		}
	}
	// Blocked now, even with the right password...
	if rec := e.adminLogin(adminUser, adminPass, "10.0.0.1"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: %d, want 429", rec.Code)
	}
	// ...but only that address.
	if rec := e.adminLogin(adminUser, adminPass, "10.0.0.2"); rec.Code != http.StatusNoContent {
		t.Errorf("other address: %d, want 204", rec.Code)
	}
	// After the 15-minute window it works again.
	now = now.Add(15*time.Minute + time.Second)
	if rec := e.adminLogin(adminUser, adminPass, "10.0.0.1"); rec.Code != http.StatusNoContent {
		t.Errorf("after the window: %d, want 204", rec.Code)
	}
}

func TestAdminLoginBrakesGuessingOverall(t *testing.T) {
	e := newEnv(t)
	enableAdmin(e)
	now := time.Now()
	e.a.now = func() time.Time { return now }

	// 20 failures spread over many addresses (as behind a proxy, or a
	// guesser switching addresses) block everyone for the window.
	for i := range 20 {
		e.adminLogin(adminUser, "guess", "10.0.1."+string(rune('a'+i)))
	}
	if rec := e.adminLogin(adminUser, adminPass, "10.0.0.9"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("after 20 failures overall: %d, want 429", rec.Code)
	}
}

func TestReadOnlyForAdmin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	h := ReadOnlyForAdmin(ok)
	for _, tt := range []struct {
		role, method string
		want         int
	}{
		{store.RoleAdmin, "GET", 200},
		{store.RoleAdmin, "HEAD", 200},
		{store.RoleAdmin, "POST", 403},
		{store.RoleAdmin, "PUT", 403},
		{store.RoleAdmin, "PATCH", 403},
		{store.RoleAdmin, "DELETE", 403},
		{store.RoleUser, "POST", 200},
		{store.RoleUser, "DELETE", 200},
	} {
		req := httptest.NewRequest(tt.method, "/api/orders", nil)
		req = req.WithContext(context.WithValue(req.Context(), sessionKey{}, store.Session{Role: tt.role}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s %s: %d, want %d", tt.role, tt.method, rec.Code, tt.want)
		}
	}
}
