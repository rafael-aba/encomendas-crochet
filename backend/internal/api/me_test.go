package api

import (
	"context"
	"net/http"
	"testing"
	"time"
)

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

	if got := decode[meJSON](t, app.do("GET", "/api/me", nil)); got.Calendar != "reconnect" {
		t.Errorf("nothing connected: %+v", got)
	}

	q.SaveGoogleAccount(ctx, "user@example.com", []byte("x"), time.Now())
	if got := decode[meJSON](t, app.do("GET", "/api/me", nil)); got != (meJSON{"user", "user@example.com", "ok"}) {
		t.Errorf("connected: %+v", got)
	}

	q.SetNeedsReconnect(ctx)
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
	if got, _ := app.st.GetOrder(ctx, id); got.NextSyncAt != nil {
		t.Errorf("nextSyncAt = %v, want cleared", got.NextSyncAt)
	}
	if app.nudges != before+1 {
		t.Error("worker not woken")
	}

	expectStatus(t, app.do("POST", unknownPath()+"/sync", map[string]any{}), http.StatusNotFound)
}
