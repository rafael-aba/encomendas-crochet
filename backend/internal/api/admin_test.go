package api

import (
	"net/http"
	"testing"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
)

// signInAsAdmin goes through the real /auth/admin-login route and switches
// the test app to the admin's session cookie.
func (a *testApp) signInAsAdmin() {
	a.t.Helper()
	a.session = nil
	rec := a.do("POST", "/auth/admin-login", map[string]string{"username": testAdminUser, "password": testAdminPass})
	expectStatus(a.t, rec, http.StatusNoContent)
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName && c.Value != "" {
			a.session = c
			return
		}
	}
	a.t.Fatal("no session cookie from admin login")
}

func TestAdminCanReadButNotWrite(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder()) // as the user

	app.signInAsAdmin()

	// Reading works.
	expectStatus(t, app.do("GET", "/api/orders", nil), http.StatusOK)
	expectStatus(t, app.do("GET", "/api/orders?view=done", nil), http.StatusOK)
	if got := decode[orderJSON](t, app.do("GET", path(o), nil)); got.ID != o.ID {
		t.Errorf("GET order = %+v", got)
	}
	me := decode[meJSON](t, app.do("GET", "/api/me", nil))
	if me.Role != "admin" || me.Email != "" {
		t.Errorf("/api/me = %+v, want role admin and no email", me)
	}

	// Every write is refused, and nothing changes.
	nudges := app.nudges
	writes := []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/orders", validOrder()},
		{"PUT", path(o), validPut()},
		{"PATCH", path(o) + "/status", map[string]any{"status": "ready"}},
		{"DELETE", path(o), nil},
		{"POST", path(o) + "/sync", map[string]any{}},
	}
	for _, w := range writes {
		rec := app.do(w.method, w.path, w.body)
		expectStatus(t, rec, http.StatusForbidden)
		if got := decode[errorBody](t, rec).Error; got != "Acesso somente leitura." {
			t.Errorf("%s %s: error %q", w.method, w.path, got)
		}
	}
	if got := decode[orderJSON](t, app.do("GET", path(o), nil)); got.Status != o.Status || got.Piece != o.Piece {
		t.Errorf("order changed by admin: %+v", got)
	}
	if list := decode[[]orderJSON](t, app.do("GET", "/api/orders", nil)); len(list) != 1 {
		t.Errorf("%d orders, want 1", len(list))
	}
	if app.nudges != nudges {
		t.Error("admin request woke the sync worker")
	}

	// The admin can still log out (it's not under /api).
	expectStatus(t, app.do("POST", "/auth/logout", map[string]any{}), http.StatusNoContent)
	expectStatus(t, app.do("GET", "/api/orders", nil), http.StatusUnauthorized)
}

func TestMeReportsUserRole(t *testing.T) {
	app := newTestApp(t)
	if me := decode[meJSON](t, app.do("GET", "/api/me", nil)); me.Role != "user" {
		t.Errorf("role = %q, want user", me.Role)
	}
}
