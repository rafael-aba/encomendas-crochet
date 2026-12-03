package api

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

func TestUsersOnlySeeTheirOwnOrders(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())
	if o.Owner != "" {
		t.Errorf("owner shown to a user: %q", o.Owner)
	}

	app.signInAs("sub-2", "outra@example.com")
	if list := decode[[]orderJSON](t, app.do("GET", "/api/orders", nil)); len(list) != 0 {
		t.Errorf("other user sees %d orders", len(list))
	}
	nudges := app.nudges
	for _, w := range []struct {
		method, path string
		body         any
	}{
		{"GET", path(o), nil},
		{"PUT", path(o), validPut()},
		{"PATCH", path(o) + "/status", map[string]any{"status": "ready"}},
		{"POST", path(o) + "/sync", map[string]any{}},
		{"DELETE", path(o), nil},
	} {
		rec := app.do(w.method, w.path, w.body)
		expectStatus(t, rec, http.StatusNotFound)
		if got := decode[errorBody](t, rec).Error; got != "Encomenda não encontrada." {
			t.Errorf("%s %s: %q", w.method, w.path, got)
		}
	}
	if app.nudges != nudges {
		t.Error("another user's request woke the sync worker")
	}

	// Their own order is theirs alone.
	theirs := app.create(validOrder())
	if list := decode[[]orderJSON](t, app.do("GET", "/api/orders", nil)); len(list) != 1 || list[0].ID != theirs.ID {
		t.Errorf("other user's list = %+v", list)
	}

	// The first user's order is unchanged.
	app.signInAs("sub-1", "user@example.com")
	if got := decode[orderJSON](t, app.do("GET", path(o), nil)); got.Status != "waiting" || got.UpdatedAt != o.UpdatedAt {
		t.Errorf("order changed by another user: %+v", got)
	}
}

func TestAPIRequiresSession(t *testing.T) {
	app := newTestApp(t)
	app.session = nil
	for _, path := range []string{"/api/orders", "/api/me", "/api/nope"} {
		rec := app.do("GET", path, nil)
		expectStatus(t, rec, http.StatusUnauthorized)
		if got := decode[errorBody](t, rec).Error; got != "Faça login para continuar." {
			t.Errorf("%s: error = %q", path, got)
		}
	}
	// The page shell and health check stay public.
	expectStatus(t, app.do("GET", "/", nil), http.StatusOK)
	expectStatus(t, app.do("GET", "/healthz", nil), http.StatusOK)
}

type meJSON struct {
	Role     string `json:"role"`
	Email    string `json:"email"`
	Calendar string `json:"calendar"`
}

func TestMe(t *testing.T) {
	app := newTestApp(t)
	q := app.st
	ctx := context.Background()

	if got := decode[meJSON](t, app.do("GET", "/api/me", nil)); got != (meJSON{"user", "user@example.com", "reconnect"}) {
		t.Errorf("nothing connected: %+v", got)
	}

	q.SaveUserToken(ctx, app.uid, []byte("x"), time.Now())
	if got := decode[meJSON](t, app.do("GET", "/api/me", nil)); got != (meJSON{"user", "user@example.com", "ok"}) {
		t.Errorf("connected: %+v", got)
	}

	q.SetNeedsReconnect(ctx, app.uid)
	if got := decode[meJSON](t, app.do("GET", "/api/me", nil)); got.Calendar != "reconnect" {
		t.Errorf("revoked: %+v", got)
	}
}

func TestWritesWakeTheSyncWorker(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())
	app.do("PUT", path(o), validPut())
	app.do("PATCH", path(o)+"/status", map[string]any{"status": "ready"})
	app.do("DELETE", path(o), nil)
	if app.nudges != 4 {
		t.Errorf("worker woken %d times, want 4", app.nudges)
	}

	// Failed writes don't.
	app.do("POST", "/api/orders", map[string]any{})
	app.do("PUT", unknownPath(), validPut())
	if app.nudges != 4 {
		t.Errorf("worker woken %d times after failed writes, want 4", app.nudges)
	}
}

func TestRetrySync(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())
	ctx, id := context.Background(), oid(t, o)
	app.st.MarkOrderSyncFailed(ctx, id, 1, "boom", time.Now().Add(24*time.Hour))
	before := app.nudges

	expectStatus(t, app.do("POST", path(o)+"/sync", map[string]any{}), http.StatusAccepted)
	if got, _ := app.st.GetOrder(ctx, store.OwnedBy(app.uid), id); got.NextSyncAt != nil {
		t.Errorf("nextSyncAt = %v, want cleared", got.NextSyncAt)
	}
	if app.nudges != before+1 {
		t.Error("worker not woken")
	}

	expectStatus(t, app.do("POST", unknownPath()+"/sync", map[string]any{}), http.StatusNotFound)
}
