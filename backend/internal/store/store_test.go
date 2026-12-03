package store_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
)

func fields() store.OrderFields {
	start := "2026-12-02"
	return store.OrderFields{ClientName: "Maria", Piece: "Touca", Status: "waiting", StartDate: &start, DueDate: "2026-12-15"}
}

func TestCreateGetRoundTrip(t *testing.T) {
	s := testmongo.New(t)
	o, err := s.CreateOrder(ctx, fields(), t0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetOrder(ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientName != "Maria" || *got.StartDate != "2026-12-02" || !got.CreatedAt.Equal(t0) ||
		got.Version != 1 || got.SyncState != "pending" || got.GoogleEventID != nil || got.DeletedAt != nil {
		t.Errorf("round trip: %+v", got)
	}
	if _, err := s.GetOrder(ctx, bson.NewObjectID()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestUpdateBumpsVersionAndClearsRetryWait(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	s.MarkOrderSyncFailed(ctx, o.ID, o.Version, "boom", t0.Add(time.Hour))

	f := fields()
	f.StartDate = nil
	got, err := s.UpdateOrder(ctx, o.ID, f, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.SyncState != "pending" || got.NextSyncAt != nil || got.StartDate != nil {
		t.Errorf("after update: %+v", got)
	}
	if _, err := s.UpdateOrder(ctx, bson.NewObjectID(), f, t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update unknown: %v", err)
	}
}

func TestDeleteNeverSyncedIsImmediate(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	if found, err := s.DeleteOrder(ctx, o.ID, t0); !found || err != nil {
		t.Fatal(found, err)
	}
	if n, _ := s.Orders().CountDocuments(ctx, bson.D{}); n != 0 {
		t.Errorf("%d documents left", n)
	}
	if found, _ := s.DeleteOrder(ctx, o.ID, t0); found {
		t.Error("deleted twice")
	}
}

func TestDeleteSyncedOnlyMarks(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	evt := "evt1"
	s.SetOrderEventID(ctx, o.ID, &evt)

	if found, err := s.DeleteOrder(ctx, o.ID, t0); !found || err != nil {
		t.Fatal(found, err)
	}
	if _, err := s.GetOrder(ctx, o.ID); !errors.Is(err, store.ErrNotFound) {
		t.Error("marked order still visible")
	}
	toSync, _ := s.ListOrdersToSync(ctx, t0)
	if len(toSync) != 1 || toSync[0].DeletedAt == nil || toSync[0].Version != 2 {
		t.Fatalf("worker should see the marked order: %+v", toSync)
	}
	s.PurgeDeletedOrder(ctx, o.ID)
	if n, _ := s.Orders().CountDocuments(ctx, bson.D{}); n != 0 {
		t.Error("not purged")
	}
}

func TestMarkSyncedNeedsSameVersion(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	s.UpdateOrderStatus(ctx, o.ID, "ready", t0) // version 2

	s.MarkOrderSynced(ctx, o.ID, 1, t0) // stale version
	if got, _ := s.GetOrder(ctx, o.ID); got.SyncState != "pending" {
		t.Fatal("stale version marked synced")
	}
	s.MarkOrderSynced(ctx, o.ID, 2, t0)
	if got, _ := s.GetOrder(ctx, o.ID); got.SyncState != "synced" {
		t.Fatal("current version not marked synced")
	}
}

func TestListOrdersToSyncRespectsWait(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	s.MarkOrderSyncFailed(ctx, o.ID, 1, "boom", t0.Add(time.Minute))

	if l, _ := s.ListOrdersToSync(ctx, t0); len(l) != 0 {
		t.Error("listed before the wait was over")
	}
	if l, _ := s.ListOrdersToSync(ctx, t0.Add(time.Minute)); len(l) != 1 || l[0].SyncAttempts != 1 {
		t.Errorf("after the wait: %+v", l)
	}
}

func TestListsSplitAndSort(t *testing.T) {
	s := testmongo.New(t)
	add := func(name, status, due string) {
		f := fields()
		f.ClientName, f.Status, f.DueDate, f.StartDate = name, status, due, nil
		s.CreateOrder(ctx, f, t0)
	}
	add("late", "in_progress", "2026-12-20")
	add("soon", "waiting", "2026-12-10")
	add("old", "delivered", "2026-12-03")
	add("newer", "cancelled", "2026-12-05")

	names := func(l []store.Order, err error) (out []string) {
		for _, o := range l {
			out = append(out, o.ClientName)
		}
		return
	}
	if got := names(s.ListOpenOrders(ctx)); len(got) != 2 || got[0] != "soon" || got[1] != "late" {
		t.Errorf("open = %v", got)
	}
	if got := names(s.ListDoneOrders(ctx)); len(got) != 2 || got[0] != "newer" || got[1] != "old" {
		t.Errorf("done = %v", got)
	}
}

func TestEmptyListIsNotNil(t *testing.T) {
	s := testmongo.New(t)
	if l, err := s.ListOpenOrders(ctx); err != nil || l == nil {
		t.Errorf("got %v, %v; want an empty, non-nil slice", l, err)
	}
}

func TestResetCalendar(t *testing.T) {
	s := testmongo.New(t)
	s.SaveGoogleAccount(ctx, "user@example.com", []byte("x"), t0)
	cal := "cal1"
	s.SetCalendarID(ctx, &cal)
	o, _ := s.CreateOrder(ctx, fields(), t0)
	evt := "evt1"
	s.SetOrderEventID(ctx, o.ID, &evt)
	s.MarkOrderSynced(ctx, o.ID, 1, t0)

	if err := s.ResetCalendar(ctx); err != nil {
		t.Fatal(err)
	}
	acct, _ := s.GetGoogleAccount(ctx)
	got, _ := s.GetOrder(ctx, o.ID)
	if acct.CalendarID != nil || got.GoogleEventID != nil || got.SyncState != "pending" || got.Version != 2 {
		t.Errorf("after reset: calendar %v, order %+v", acct.CalendarID, got)
	}
}

// The validator is the safety net under the API's own checks.
func TestValidatorRejectsBadDocuments(t *testing.T) {
	s := testmongo.New(t)
	good := func() bson.M {
		return bson.M{"clientName": "Ana", "piece": "Touca", "status": "waiting", "dueDate": "2026-12-20",
			"startDate": nil, "priceCents": int64(0), "depositCents": int64(0), "depositPaid": false,
			"syncState": "pending", "version": int64(1), "createdAt": t0, "updatedAt": t0}
	}
	if _, err := s.Orders().InsertOne(ctx, good()); err != nil {
		t.Fatalf("valid document rejected: %v", err)
	}
	cases := map[string]func(bson.M){
		"unknown status":     func(d bson.M) { d["status"] = "done" },
		"negative price":     func(d bson.M) { d["priceCents"] = int64(-1) },
		"empty name":         func(d bson.M) { d["clientName"] = "" },
		"bad due date":       func(d bson.M) { d["dueDate"] = "15/12/2026" },
		"due before start":   func(d bson.M) { d["startDate"] = "2026-12-21" },
		"missing sync state": func(d bson.M) { delete(d, "syncState") },
	}
	for name, change := range cases {
		d := good()
		change(d)
		_, err := s.Orders().InsertOne(ctx, d)
		var we mongo.WriteException
		if !errors.As(err, &we) || len(we.WriteErrors) == 0 || we.WriteErrors[0].Code != 121 { // DocumentValidationFailure
			t.Errorf("%s: got %v, want a validation failure", name, err)
		}
	}
}

func TestSessions(t *testing.T) {
	s := testmongo.New(t)
	s.CreateSession(ctx, "hash1", store.RoleUser, t0, t0.Add(time.Hour))

	if ok, _ := s.SessionIsValid(ctx, "hash1", t0); !ok {
		t.Error("valid session refused")
	}
	// Expired but not yet removed by MongoDB's TTL monitor: still refused.
	if ok, _ := s.SessionIsValid(ctx, "hash1", t0.Add(2*time.Hour)); ok {
		t.Error("expired session accepted")
	}
	s.DeleteSession(ctx, "hash1")
	if ok, _ := s.SessionIsValid(ctx, "hash1", t0); ok {
		t.Error("deleted session accepted")
	}
}

func TestAccountKeepsCalendarOnReconnect(t *testing.T) {
	s := testmongo.New(t)
	if _, err := s.GetGoogleAccount(ctx); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("empty: %v", err)
	}
	s.SaveGoogleAccount(ctx, "user@example.com", []byte("t1"), t0)
	cal := "cal1"
	s.SetCalendarID(ctx, &cal)
	s.SetNeedsReconnect(ctx)
	s.SaveGoogleAccount(ctx, "user@example.com", []byte("t2"), t0)

	a, _ := s.GetGoogleAccount(ctx)
	if a.NeedsReconnect || string(a.RefreshTokenEnc) != "t2" || a.CalendarID == nil || *a.CalendarID != "cal1" {
		t.Errorf("after reconnect: %+v", a)
	}
}

func TestOpenTwiceIsFine(t *testing.T) {
	// testmongo.New already ran Open once; reopening the same database must
	// find the existing collection and refresh its validator.
	s := testmongo.New(t)
	if _, err := s.CreateOrder(ctx, fields(), t0); err != nil {
		t.Fatal(err)
	}
	// Reach the same database through a second Open.
	uri := testURIFor(t, s)
	s2, err := store.Open(ctx, uri)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s2.Close(ctx)
	if l, _ := s2.ListOpenOrders(ctx); len(l) != 1 {
		t.Errorf("second open sees %d orders", len(l))
	}
}

func TestOpenNeedsDatabaseName(t *testing.T) {
	if _, err := store.Open(ctx, "mongodb://127.0.0.1:1"); err == nil {
		t.Error("URI without a database accepted")
	}
}

// testURIFor builds a URI for the same database the test store uses.
func testURIFor(t *testing.T, s *store.Store) string {
	t.Helper()
	base, query, _ := strings.Cut(os.Getenv("MONGODB_TEST_URI"), "?")
	uri := strings.TrimRight(base, "/") + "/" + s.Name()
	if query != "" {
		uri += "?" + query
	}
	return uri
}

func TestSessionRoles(t *testing.T) {
	s := testmongo.New(t)
	s.CreateSession(ctx, "admin1", store.RoleAdmin, t0, t0.Add(time.Hour))
	if role, ok, err := s.SessionRole(ctx, "admin1", t0); err != nil || !ok || role != store.RoleAdmin {
		t.Errorf("admin session: %q %v %v", role, ok, err)
	}

	// A session saved before roles existed has no role field: it's a user.
	if _, err := s.Orders().Database().Collection("sessions").InsertOne(ctx,
		bson.M{"_id": "legacy", "createdAt": t0, "expiresAt": t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if role, ok, _ := s.SessionRole(ctx, "legacy", t0); !ok || role != store.RoleUser {
		t.Errorf("legacy session: %q %v, want user", role, ok)
	}

	if _, ok, _ := s.SessionRole(ctx, "admin1", t0.Add(2*time.Hour)); ok {
		t.Error("expired admin session accepted")
	}
	if _, ok, _ := s.SessionRole(ctx, "nope", t0); ok {
		t.Error("unknown session accepted")
	}
}

func TestOpenCreatesEverythingOnAFreshDatabase(t *testing.T) {
	// testmongo.New opens a brand-new, empty database.
	s := testmongo.New(t)
	if got := s.Created(); len(got) != 3 {
		t.Errorf("Created() = %v, want all three collections", got)
	}
	names, err := s.Orders().Database().ListCollectionNames(ctx, bson.D{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"orders", "google_account", "sessions"} {
		found := false
		for _, n := range names {
			found = found || n == want
		}
		if !found {
			t.Errorf("collection %q missing; have %v", want, names)
		}
	}

	// Opening the same database again creates nothing and fails on nothing.
	s2, err := store.Open(ctx, testURIFor(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close(ctx)
	if got := s2.Created(); len(got) != 0 {
		t.Errorf("second Open created %v, want nothing", got)
	}
}
