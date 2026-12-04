package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"golang.org/x/oauth2"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/auth"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

// testApp is a real server on its own MongoDB database per test, so tests
// exercise the actual queries and validator, not a mock.
type testApp struct {
	t       *testing.T
	st      *store.Store
	handler http.Handler
	auth    *auth.Auth
	session *http.Cookie  // sent with every request made through do
	uid     bson.ObjectID // the user signed in by newTestApp
	nudges  int           // how often the sync worker was woken
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	st := testmongo.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	key := make([]byte, 32)
	rand.Read(key)
	box, _ := secret.New(base64.StdEncoding.EncodeToString(key))
	// The sign-in routes aren't exercised here (internal/auth tests them);
	// these tests only need a valid session.
	au := auth.New(auth.Config{OAuth: &oauth2.Config{},
		AdminUser: testAdminUser, AdminPassword: testAdminPass}, st, box, log, nil)

	app := &testApp{t: t, st: st, auth: au}
	app.handler = New(Deps{Store: st, Log: log, Static: testStatic, Auth: au, Nudge: func() { app.nudges++ }})
	app.uid = app.signInAs("sub-1", "user@example.com")
	return app
}

// signInAs creates (or finds) the user for a Google account and switches
// the test app to a session of theirs.
func (a *testApp) signInAs(sub, email string) bson.ObjectID {
	a.t.Helper()
	u, err := a.st.SignInUser(context.Background(), sub, email, time.Now())
	if err != nil {
		a.t.Fatal(err)
	}
	token, err := a.auth.NewSession(context.Background(), u.ID)
	if err != nil {
		a.t.Fatal(err)
	}
	a.session = &http.Cookie{Name: auth.SessionCookieName, Value: token}
	return u.ID
}

// do sends a request with an optional JSON body and returns the recorder.
func (a *testApp) do(method, path string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.session != nil {
		req.AddCookie(a.session)
	}
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status = %d, want %d; body: %s", rec.Code, want, rec.Body.String())
	}
}

// validOrder returns a request body that passes validation; tests change
// one field at a time.
func validOrder() map[string]any {
	return map[string]any{
		"clientName":    "Maria Silva",
		"clientContact": "(11) 98765-4321",
		"piece":         "Amigurumi urso, 25 cm",
		"recipeUrl":     "https://example.com/receitas/urso",
		"priceCents":    12000,
		"depositCents":  6000,
		"depositPaid":   true,
		"startDate":     "2026-12-02",
		"dueDate":       "2026-12-15",
		"notes":         "entregar com laço azul",
	}
}

// validPut is validOrder plus the status that PUT requires.
func validPut() map[string]any {
	b := validOrder()
	b["status"] = "waiting"
	return b
}

// Admin credentials every test app accepts (see admin_test.go).
const (
	testAdminUser = "admin"
	testAdminPass = "correct-horse-battery"
)

// unknownPath is a well-formed id that matches no order.
func unknownPath() string { return "/api/orders/" + bson.NewObjectID().Hex() }

func path(o orderJSON) string { return "/api/orders/" + o.ID }

func oid(t *testing.T, o orderJSON) bson.ObjectID {
	t.Helper()
	id, err := bson.ObjectIDFromHex(o.ID)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (a *testApp) create(body map[string]any) orderJSON {
	a.t.Helper()
	rec := a.do("POST", "/api/orders", body)
	expectStatus(a.t, rec, http.StatusCreated)
	return decode[orderJSON](a.t, rec)
}

func TestCreateAndGetOrder(t *testing.T) {
	app := newTestApp(t)

	body := validOrder()
	body["clientName"] = "  Maria Silva  "
	rec := app.do("POST", "/api/orders", body)
	expectStatus(t, rec, http.StatusCreated)
	created := decode[orderJSON](t, rec)

	if len(created.ID) != 24 {
		t.Fatalf("id = %q, want 24 hex characters", created.ID)
	}
	if got := rec.Header().Get("Location"); got != path(created) {
		t.Errorf("Location = %q", got)
	}
	if created.ClientName != "Maria Silva" {
		t.Errorf("clientName not trimmed: %q", created.ClientName)
	}
	if created.Status != "waiting" {
		t.Errorf("default status = %q, want waiting", created.Status)
	}
	if created.SyncState != "pending" {
		t.Errorf("syncState = %q, want pending", created.SyncState)
	}
	if created.PriceCents != 12000 || created.DepositCents != 6000 || !created.DepositPaid {
		t.Errorf("money fields wrong: %+v", created)
	}
	if created.CreatedAt == "" || created.CreatedAt != created.UpdatedAt {
		t.Errorf("timestamps: created %q updated %q", created.CreatedAt, created.UpdatedAt)
	}

	rec = app.do("GET", path(created), nil)
	expectStatus(t, rec, http.StatusOK)
	if got := decode[orderJSON](t, rec); !reflect.DeepEqual(got, created) {
		t.Errorf("GET returned %+v, want %+v", got, created)
	}

	// The response must not expose internal fields.
	for _, hidden := range []string{"deletedAt", "googleEventId", "version", "nextSyncAt"} {
		if strings.Contains(rec.Body.String(), hidden) {
			t.Errorf("response contains %s: %s", hidden, rec.Body.String())
		}
	}
}

func TestCreateValidation(t *testing.T) {
	tests := []struct {
		name   string
		change func(map[string]any)
		field  string
	}{
		{"missing name", func(b map[string]any) { b["clientName"] = "   " }, "clientName"},
		{"missing piece", func(b map[string]any) { delete(b, "piece") }, "piece"},
		{"name too long", func(b map[string]any) { b["clientName"] = strings.Repeat("a", 201) }, "clientName"},
		{"recipe not a link", func(b map[string]any) { b["recipeUrl"] = "bege e marrom" }, "recipeUrl"},
		{"recipe not http", func(b map[string]any) { b["recipeUrl"] = "javascript:alert(1)" }, "recipeUrl"},
		{"negative price", func(b map[string]any) { b["priceCents"] = -1 }, "priceCents"},
		{"negative deposit", func(b map[string]any) { b["depositCents"] = -1 }, "depositCents"},
		{"unknown status", func(b map[string]any) { b["status"] = "done" }, "status"},
		{"missing due date", func(b map[string]any) { delete(b, "dueDate") }, "dueDate"},
		{"badly formatted start", func(b map[string]any) { b["startDate"] = "02/12/2026" }, "startDate"},
		{"impossible due date", func(b map[string]any) { b["dueDate"] = "2026-02-30" }, "dueDate"},
		{"due before start", func(b map[string]any) { b["dueDate"] = "2026-12-01" }, "dueDate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newTestApp(t)
			body := validOrder()
			tt.change(body)

			rec := app.do("POST", "/api/orders", body)
			expectStatus(t, rec, http.StatusBadRequest)
			got := decode[errorBody](t, rec)
			if got.Fields[tt.field] == "" {
				t.Errorf("no error for %s; fields: %v", tt.field, got.Fields)
			}
		})
	}
}

func TestSameStartAndDueDateIsAllowed(t *testing.T) {
	app := newTestApp(t)
	body := validOrder()
	body["dueDate"] = body["startDate"]
	app.create(body)
}

func TestStartDateIsOptional(t *testing.T) {
	app := newTestApp(t)

	// Omitted, null and "" all mean "not known yet", and come back as null.
	var first orderJSON
	for _, start := range []any{"omit", nil, "", "   "} {
		body := validOrder()
		if start == "omit" {
			delete(body, "startDate")
		} else {
			body["startDate"] = start
		}
		rec := app.do("POST", "/api/orders", body)
		expectStatus(t, rec, http.StatusCreated)
		if !strings.Contains(rec.Body.String(), `"startDate":null`) {
			t.Errorf("startDate %q: body %s, want startDate null", start, rec.Body.String())
		}
		if first.ID == "" {
			first = decode[orderJSON](t, rec)
		}
	}

	// Set it later, then clear it again.
	body := validPut()
	body["startDate"] = "2026-12-05"
	got := decode[orderJSON](t, app.do("PUT", path(first), body))
	if got.StartDate == nil || *got.StartDate != "2026-12-05" {
		t.Fatalf("startDate after setting = %v", got.StartDate)
	}
	body["startDate"] = nil
	got = decode[orderJSON](t, app.do("PUT", path(first), body))
	if got.StartDate != nil {
		t.Errorf("startDate after clearing = %q, want null", *got.StartDate)
	}
}

func TestRequestBodyMustBeJSON(t *testing.T) {
	app := newTestApp(t)

	req := httptest.NewRequest("POST", "/api/orders", strings.NewReader(`{"clientName":"x"}`))
	req.Header.Set("Content-Type", "text/plain")
	req.AddCookie(app.session)
	rec := httptest.NewRecorder()
	app.handler.ServeHTTP(rec, req)
	expectStatus(t, rec, http.StatusUnsupportedMediaType)

	body := validOrder()
	body["unexpected"] = 1
	expectStatus(t, app.do("POST", "/api/orders", body), http.StatusBadRequest)
}

func TestListViews(t *testing.T) {
	app := newTestApp(t)

	add := func(piece, status, due string) {
		b := validOrder()
		b["piece"], b["status"], b["dueDate"] = piece, status, due
		app.create(b)
	}
	add("late", "in_progress", "2026-12-20")
	add("soon", "waiting", "2026-12-10")
	add("ready", "ready", "2026-12-12")
	add("old", "delivered", "2026-12-03")
	add("newer", "cancelled", "2026-12-05")

	pieces := func(view string) []string {
		rec := app.do("GET", "/api/orders"+view, nil)
		expectStatus(t, rec, http.StatusOK)
		var out []string
		for _, o := range decode[[]orderJSON](t, rec) {
			out = append(out, o.Piece)
		}
		return out
	}

	if got, want := strings.Join(pieces(""), ","), "soon,ready,late"; got != want {
		t.Errorf("active (default) = %s, want %s", got, want)
	}
	if got, want := strings.Join(pieces("?view=active"), ","), "soon,ready,late"; got != want {
		t.Errorf("active = %s, want %s", got, want)
	}
	if got, want := strings.Join(pieces("?view=done"), ","), "newer,old"; got != want {
		t.Errorf("done = %s, want %s", got, want)
	}
	expectStatus(t, app.do("GET", "/api/orders?view=all", nil), http.StatusBadRequest)
}

func TestEmptyListIsAnArray(t *testing.T) {
	app := newTestApp(t)
	rec := app.do("GET", "/api/orders", nil)
	expectStatus(t, rec, http.StatusOK)
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
		t.Errorf("body = %s, want []", got)
	}
}

func TestUpdateOrder(t *testing.T) {
	app := newTestApp(t)
	created := app.create(validOrder())

	body := validOrder()
	body["piece"] = "Amigurumi coelho"
	body["status"] = "in_progress"
	body["depositPaid"] = false
	rec := app.do("PUT", path(created), body)
	expectStatus(t, rec, http.StatusOK)
	updated := decode[orderJSON](t, rec)

	if updated.Piece != "Amigurumi coelho" || updated.Status != "in_progress" || updated.DepositPaid {
		t.Errorf("update not applied: %+v", updated)
	}
	if updated.CreatedAt != created.CreatedAt {
		t.Errorf("createdAt changed from %s to %s", created.CreatedAt, updated.CreatedAt)
	}

	// PUT replaces the whole order, so a missing status is an error rather
	// than silently resetting the order to waiting.
	delete(body, "status")
	expectStatus(t, app.do("PUT", path(created), body), http.StatusBadRequest)

	expectStatus(t, app.do("PUT", unknownPath(), validPut()), http.StatusNotFound)
}

func TestUpdateStatusMarksOrderForSync(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())
	// Pretend the worker already synced it.
	if err := app.st.MarkOrderSynced(context.Background(), oid(t, o), 1, time.Now()); err != nil {
		t.Fatal(err)
	}

	rec := app.do("PATCH", path(o)+"/status", map[string]any{"status": "ready"})
	expectStatus(t, rec, http.StatusOK)
	got := decode[orderJSON](t, rec)
	if got.Status != "ready" || got.SyncState != "pending" {
		t.Errorf("status %q syncState %q, want ready/pending", got.Status, got.SyncState)
	}

	expectStatus(t, app.do("PATCH", path(o)+"/status", map[string]any{"status": "nope"}), http.StatusBadRequest)
	expectStatus(t, app.do("PATCH", unknownPath()+"/status", map[string]any{"status": "ready"}), http.StatusNotFound)
}

func TestDeleteNeverSyncedOrderRemovesRow(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())

	expectStatus(t, app.do("DELETE", path(o), nil), http.StatusNoContent)
	expectStatus(t, app.do("GET", path(o), nil), http.StatusNotFound)
	expectStatus(t, app.do("DELETE", path(o), nil), http.StatusNotFound)

	if n, _ := app.st.Orders().CountDocuments(context.Background(), bson.D{}); n != 0 {
		t.Errorf("%d documents left, want 0", n)
	}
}

func TestDeleteSyncedOrderKeepsRowForWorker(t *testing.T) {
	app := newTestApp(t)
	o := app.create(validOrder())
	ctx, id := context.Background(), oid(t, o)
	evt := "evt1"
	app.st.SetOrderEventID(ctx, id, &evt)
	app.st.MarkOrderSynced(ctx, id, 1, time.Now())

	expectStatus(t, app.do("DELETE", path(o), nil), http.StatusNoContent)

	// Gone from the API...
	expectStatus(t, app.do("GET", path(o), nil), http.StatusNotFound)
	expectStatus(t, app.do("PUT", path(o), validPut()), http.StatusNotFound)
	if list := decode[[]orderJSON](t, app.do("GET", "/api/orders", nil)); len(list) != 0 {
		t.Errorf("deleted order still listed: %+v", list)
	}
	expectStatus(t, app.do("DELETE", path(o), nil), http.StatusNotFound)

	// ...but still in the collection, marked for the sync worker.
	var doc store.Order
	if err := app.st.Orders().FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if doc.DeletedAt == nil || doc.SyncState != "pending" {
		t.Errorf("deletedAt %v syncState %q, want set/pending", doc.DeletedAt, doc.SyncState)
	}
}

func TestMalformedIDIsNotFound(t *testing.T) {
	app := newTestApp(t)
	for _, p := range []string{"/api/orders/abc", "/api/orders/1", "/api/orders/-1", "/api/orders/6750a1c2e4b0f1a2b3c4d5eZ"} {
		expectStatus(t, app.do("GET", p, nil), http.StatusNotFound)
	}
}

func TestHealthz(t *testing.T) {
	app := newTestApp(t)
	expectStatus(t, app.do("GET", "/healthz", nil), http.StatusOK)
}
