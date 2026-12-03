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
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	// The user most tests act as. Orders only need an owner id; the user
	// document itself matters only to the user tests.
	u1   = bson.NewObjectID()
	mine = store.OwnedBy(u1)
)

func fields() store.OrderFields {
	start := "2026-12-02"
	return store.OrderFields{ClientName: "Maria", Piece: "Touca", Status: "waiting", StartDate: &start, DueDate: "2026-12-15"}
}

func TestCreateGetRoundTrip(t *testing.T) {
	s := testmongo.New(t)
	o, err := s.CreateOrder(ctx, u1, fields(), t0)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetOrder(ctx, mine, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientName != "Maria" || *got.StartDate != "2026-12-02" || !got.CreatedAt.Equal(t0) ||
		got.Version != 1 || got.SyncState != "pending" || got.GoogleEventID != nil || got.DeletedAt != nil {
		t.Errorf("round trip: %+v", got)
	}
	if _, err := s.GetOrder(ctx, mine, bson.NewObjectID()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
}

func TestUpdateBumpsVersionAndClearsRetryWait(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	s.MarkOrderSyncFailed(ctx, o.ID, o.Version, "boom", t0.Add(time.Hour))

	f := fields()
	f.StartDate = nil
	got, err := s.UpdateOrder(ctx, u1, o.ID, f, t0.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.SyncState != "pending" || got.NextSyncAt != nil || got.StartDate != nil {
		t.Errorf("after update: %+v", got)
	}
	if _, err := s.UpdateOrder(ctx, u1, bson.NewObjectID(), f, t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update unknown: %v", err)
	}
}

func TestDeleteNeverSyncedIsImmediate(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	if found, err := s.DeleteOrder(ctx, u1, o.ID, t0); !found || err != nil {
		t.Fatal(found, err)
	}
	if n, _ := s.Orders().CountDocuments(ctx, bson.D{}); n != 0 {
		t.Errorf("%d documents left", n)
	}
	if found, _ := s.DeleteOrder(ctx, u1, o.ID, t0); found {
		t.Error("deleted twice")
	}
}

func TestDeleteSyncedOnlyMarks(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	evt := "evt1"
	s.SetOrderEventID(ctx, o.ID, &evt)

	if found, err := s.DeleteOrder(ctx, u1, o.ID, t0); !found || err != nil {
		t.Fatal(found, err)
	}
	if _, err := s.GetOrder(ctx, mine, o.ID); !errors.Is(err, store.ErrNotFound) {
		t.Error("marked order still visible")
	}
	toSync, _ := s.ListOrdersToSync(ctx, u1, t0)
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
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	s.UpdateOrderStatus(ctx, u1, o.ID, "ready", t0) // version 2

	s.MarkOrderSynced(ctx, o.ID, 1, t0) // stale version
	if got, _ := s.GetOrder(ctx, mine, o.ID); got.SyncState != "pending" {
		t.Fatal("stale version marked synced")
	}
	s.MarkOrderSynced(ctx, o.ID, 2, t0)
	if got, _ := s.GetOrder(ctx, mine, o.ID); got.SyncState != "synced" {
		t.Fatal("current version not marked synced")
	}
}

func TestListOrdersToSyncRespectsWait(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	s.MarkOrderSyncFailed(ctx, o.ID, 1, "boom", t0.Add(time.Minute))

	if l, _ := s.ListOrdersToSync(ctx, u1, t0); len(l) != 0 {
		t.Error("listed before the wait was over")
	}
	if l, _ := s.ListOrdersToSync(ctx, u1, t0.Add(time.Minute)); len(l) != 1 || l[0].SyncAttempts != 1 {
		t.Errorf("after the wait: %+v", l)
	}
}

func TestListsSplitAndSort(t *testing.T) {
	s := testmongo.New(t)
	add := func(name, status, due string) {
		f := fields()
		f.ClientName, f.Status, f.DueDate, f.StartDate = name, status, due, nil
		s.CreateOrder(ctx, u1, f, t0)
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
	if got := names(s.ListOpenOrders(ctx, mine)); len(got) != 2 || got[0] != "soon" || got[1] != "late" {
		t.Errorf("open = %v", got)
	}
	if got := names(s.ListDoneOrders(ctx, mine)); len(got) != 2 || got[0] != "newer" || got[1] != "old" {
		t.Errorf("done = %v", got)
	}
}

func TestEmptyListIsNotNil(t *testing.T) {
	s := testmongo.New(t)
	if l, err := s.ListOpenOrders(ctx, mine); err != nil || l == nil {
		t.Errorf("got %v, %v; want an empty, non-nil slice", l, err)
	}
}

func TestResetCalendar(t *testing.T) {
	s := testmongo.New(t)
	u, _ := s.SignInUser(ctx, "sub-1", "user@example.com", t0)
	other, _ := s.SignInUser(ctx, "sub-2", "outra@example.com", t0)
	cal := "cal1"
	s.SetCalendarID(ctx, u.ID, &cal)
	s.SetCalendarID(ctx, other.ID, &cal)
	evt := "evt1"
	o, _ := s.CreateOrder(ctx, u.ID, fields(), t0)
	s.SetOrderEventID(ctx, o.ID, &evt)
	s.MarkOrderSynced(ctx, o.ID, 1, t0)
	theirs, _ := s.CreateOrder(ctx, other.ID, fields(), t0)
	s.SetOrderEventID(ctx, theirs.ID, &evt)
	s.MarkOrderSynced(ctx, theirs.ID, 1, t0)

	if err := s.ResetCalendar(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	u, _ = s.GetUser(ctx, u.ID)
	got, _ := s.GetOrder(ctx, store.OwnedBy(u.ID), o.ID)
	if u.CalendarID != nil || got.GoogleEventID != nil || got.SyncState != "pending" || got.Version != 2 {
		t.Errorf("after reset: calendar %v, order %+v", u.CalendarID, got)
	}

	// The other user's calendar and orders are untouched.
	other, _ = s.GetUser(ctx, other.ID)
	got, _ = s.GetOrder(ctx, store.OwnedBy(other.ID), theirs.ID)
	if other.CalendarID == nil || got.GoogleEventID == nil || got.SyncState != "synced" {
		t.Errorf("other user changed: calendar %v, order %+v", other.CalendarID, got)
	}
}

func TestOrdersBelongToTheirOwner(t *testing.T) {
	s := testmongo.New(t)
	o, _ := s.CreateOrder(ctx, u1, fields(), t0)
	u2 := bson.NewObjectID()
	theirs := store.OwnedBy(u2)
	s.CreateOrder(ctx, u2, fields(), t0)

	if l, _ := s.ListOpenOrders(ctx, mine); len(l) != 1 || l[0].ID != o.ID || l[0].UserID != u1 {
		t.Errorf("own list = %+v", l)
	}
	if l, _ := s.ListOpenOrders(ctx, store.AnyOwner()); len(l) != 2 {
		t.Errorf("everyone's list has %d orders, want 2", len(l))
	}
	if l, _ := s.ListOpenOrders(ctx, store.Owner{}); len(l) != 0 {
		t.Errorf("the zero Owner matched %d orders, want none", len(l))
	}
	if _, err := s.GetOrder(ctx, store.AnyOwner(), o.ID); err != nil {
		t.Errorf("admin read: %v", err)
	}

	// Another user can't see or change it.
	if _, err := s.GetOrder(ctx, theirs, o.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("read by another user: %v", err)
	}
	if _, err := s.UpdateOrder(ctx, u2, o.ID, fields(), t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("update by another user: %v", err)
	}
	if _, err := s.UpdateOrderStatus(ctx, u2, o.ID, "ready", t0); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("status change by another user: %v", err)
	}
	if found, _ := s.RetryOrderSync(ctx, u2, o.ID); found {
		t.Error("retry by another user")
	}
	if found, _ := s.DeleteOrder(ctx, u2, o.ID, t0); found {
		t.Error("deleted by another user")
	}
	if got, err := s.GetOrder(ctx, mine, o.ID); err != nil || got.Version != 1 {
		t.Errorf("order changed: %+v %v", got, err)
	}
	if l, _ := s.ListOrdersToSync(ctx, u2, t0); len(l) != 1 {
		t.Errorf("sync list of the other user has %d orders, want only their own", len(l))
	}
}

// The validator is the safety net under the API's own checks.
func TestValidatorRejectsBadDocuments(t *testing.T) {
	s := testmongo.New(t)
	good := func() bson.M {
		return bson.M{"userId": u1, "clientName": "Ana", "piece": "Touca", "status": "waiting", "dueDate": "2026-12-20",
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
		"missing owner":      func(d bson.M) { delete(d, "userId") },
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
	s.CreateSession(ctx, "hash1", store.RoleUser, &u1, t0, t0.Add(time.Hour))

	if sess, ok, _ := s.GetSession(ctx, "hash1", t0); !ok || sess.UserID != u1 || sess.Role != store.RoleUser {
		t.Errorf("valid session: %+v %v", sess, ok)
	}
	// Expired but not yet removed by MongoDB's TTL monitor: still refused.
	if ok, _ := s.SessionIsValid(ctx, "hash1", t0.Add(2*time.Hour)); ok {
		t.Error("expired session accepted")
	}
	s.DeleteSession(ctx, "hash1")
	if ok, _ := s.SessionIsValid(ctx, "hash1", t0); ok {
		t.Error("deleted session accepted")
	}

	// A user session that names no user isn't valid.
	s.CreateSession(ctx, "nobody", store.RoleUser, nil, t0, t0.Add(time.Hour))
	if ok, _ := s.SessionIsValid(ctx, "nobody", t0); ok {
		t.Error("user session without a user accepted")
	}
}

func TestSignInUser(t *testing.T) {
	s := testmongo.New(t)
	a, err := s.SignInUser(ctx, "sub-1", "User@Example.com", t0)
	if err != nil || a.Email != "user@example.com" || a.GoogleSub == nil || *a.GoogleSub != "sub-1" || a.Connected() {
		t.Fatalf("new user: %+v %v", a, err)
	}
	again, _ := s.SignInUser(ctx, "sub-1", "novo@example.com", t0)
	if again.ID != a.ID || again.Email != "novo@example.com" {
		t.Errorf("same account again: %+v", again)
	}
	b, _ := s.SignInUser(ctx, "sub-2", "user@example.com", t0)
	if b.ID == a.ID {
		t.Error("another Google account got the same user")
	}
	if n, _ := s.Orders().Database().Collection("users").CountDocuments(ctx, bson.D{}); n != 2 {
		t.Errorf("%d users, want 2", n)
	}
}

func TestUserKeepsCalendarOnReconnect(t *testing.T) {
	s := testmongo.New(t)
	if _, err := s.GetUser(ctx, bson.NewObjectID()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	u, _ := s.SignInUser(ctx, "sub-1", "user@example.com", t0)
	s.SaveUserToken(ctx, u.ID, []byte("t1"), t0)
	cal := "cal1"
	s.SetCalendarID(ctx, u.ID, &cal)
	s.SetNeedsReconnect(ctx, u.ID)
	if l, _ := s.ListConnectedUsers(ctx); len(l) != 0 {
		t.Errorf("user needing reconnect listed as connected: %+v", l)
	}
	s.SaveUserToken(ctx, u.ID, []byte("t2"), t0)

	u, _ = s.GetUser(ctx, u.ID)
	if !u.Connected() || string(u.RefreshTokenEnc) != "t2" || u.CalendarID == nil || *u.CalendarID != "cal1" {
		t.Errorf("after reconnect: %+v", u)
	}
	if l, _ := s.ListConnectedUsers(ctx); len(l) != 1 || l[0].ID != u.ID {
		t.Errorf("connected users: %+v", l)
	}
}

func TestOpenTwiceIsFine(t *testing.T) {
	// testmongo.New already ran Open once; reopening the same database must
	// find the existing collection and refresh its validator.
	s := testmongo.New(t)
	if _, err := s.CreateOrder(ctx, u1, fields(), t0); err != nil {
		t.Fatal(err)
	}
	// Reach the same database through a second Open.
	uri := testURIFor(t, s)
	s2, err := store.Open(ctx, uri)
	if err != nil {
		t.Fatalf("second open: %v", err)
	}
	defer s2.Close(ctx)
	if l, _ := s2.ListOpenOrders(ctx, mine); len(l) != 1 {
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
	s.CreateSession(ctx, "admin1", store.RoleAdmin, nil, t0, t0.Add(time.Hour))
	if sess, ok, err := s.GetSession(ctx, "admin1", t0); err != nil || !ok || sess.Role != store.RoleAdmin {
		t.Errorf("admin session: %+v %v %v", sess, ok, err)
	}

	// A session saved before roles existed has no role field: it's a user.
	if _, err := s.Orders().Database().Collection("sessions").InsertOne(ctx,
		bson.M{"_id": "legacy", "userId": u1, "createdAt": t0, "expiresAt": t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if sess, ok, _ := s.GetSession(ctx, "legacy", t0); !ok || sess.Role != store.RoleUser || sess.UserID != u1 {
		t.Errorf("legacy session: %+v %v, want user", sess, ok)
	}

	if _, ok, _ := s.GetSession(ctx, "admin1", t0.Add(2*time.Hour)); ok {
		t.Error("expired admin session accepted")
	}
	if _, ok, _ := s.GetSession(ctx, "nope", t0); ok {
		t.Error("unknown session accepted")
	}
}

// An installation of the single-user version: its one Google account, and
// orders and sessions with no owner. Opening it with this version makes
// that account the first user and gives them everything.
func TestOpenMigratesTheSingleUserData(t *testing.T) {
	s := testmongo.New(t)
	db := s.Orders().Database()
	bypass := options.InsertOne().SetBypassDocumentValidation(true) // no userId: the old schema
	cal := "cal-old"
	if _, err := db.Collection("google_account").InsertOne(ctx, bson.M{"_id": "google", "email": "User@Example.com",
		"refreshTokenEnc": []byte("sealed"), "calendarId": cal, "needsReconnect": false, "connectedAt": t0}); err != nil {
		t.Fatal(err)
	}
	var orderIDs []bson.ObjectID
	for _, name := range []string{"Ana", "Bia"} {
		id := bson.NewObjectID()
		orderIDs = append(orderIDs, id)
		_, err := s.Orders().InsertOne(ctx, bson.M{"_id": id, "clientName": name, "piece": "Touca", "status": "waiting",
			"dueDate": "2026-12-20", "startDate": nil, "priceCents": int64(0), "depositCents": int64(0), "depositPaid": false,
			"syncState": "synced", "version": int64(3), "createdAt": t0, "updatedAt": t0}, bypass)
		if err != nil {
			t.Fatal(err)
		}
	}
	sessions := db.Collection("sessions")
	sessions.InsertOne(ctx, bson.M{"_id": "user-session", "role": "user", "createdAt": t0, "expiresAt": t0.Add(time.Hour)})
	sessions.InsertOne(ctx, bson.M{"_id": "admin-session", "role": "admin", "createdAt": t0, "expiresAt": t0.Add(time.Hour)})
	s.Orders().Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "status", Value: 1}, {Key: "dueDate", Value: 1}}})

	s2, err := store.Open(ctx, testURIFor(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close(ctx)
	if got := s2.Migrated(); got != "user@example.com" {
		t.Errorf("Migrated() = %q", got)
	}

	// The account is now a user who keeps the token and the calendar.
	var users []store.User
	cur, _ := db.Collection("users").Find(ctx, bson.D{})
	cur.All(ctx, &users)
	if len(users) != 1 {
		t.Fatalf("%d users, want 1", len(users))
	}
	u := users[0]
	if u.Email != "user@example.com" || u.GoogleSub != nil || string(u.RefreshTokenEnc) != "sealed" ||
		u.CalendarID == nil || *u.CalendarID != cal || !u.Connected() {
		t.Errorf("migrated user: %+v", u)
	}

	// Their orders, untouched otherwise: no resync.
	list, _ := s2.ListOpenOrders(ctx, store.OwnedBy(u.ID))
	if len(list) != 2 || list[0].SyncState != "synced" || list[0].Version != 3 {
		t.Errorf("migrated orders: %+v", list)
	}
	// They stay signed in; the admin session needs no user.
	if sess, ok, _ := s2.GetSession(ctx, "user-session", t0); !ok || sess.UserID != u.ID {
		t.Errorf("user session after migration: %+v %v", sess, ok)
	}
	if sess, ok, _ := s2.GetSession(ctx, "admin-session", t0); !ok || !sess.UserID.IsZero() {
		t.Errorf("admin session after migration: %+v %v", sess, ok)
	}
	names, _ := db.ListCollectionNames(ctx, bson.D{{Key: "name", Value: "google_account"}})
	if len(names) != 0 {
		t.Error("google_account not dropped")
	}
	specs, _ := s2.Orders().Indexes().ListSpecifications(ctx)
	for _, spec := range specs {
		if spec.Name == "status_1_dueDate_1" {
			t.Error("old list index not dropped")
		}
	}

	// Their first sign-in claims the user, with the same id.
	claimed, err := s2.SignInUser(ctx, "sub-1", "user@example.com", t0)
	if err != nil || claimed.ID != u.ID || claimed.GoogleSub == nil {
		t.Errorf("first sign-in after migration: %+v %v", claimed, err)
	}

	// Nothing to migrate the next time.
	s3, err := store.Open(ctx, testURIFor(t, s))
	if err != nil {
		t.Fatal(err)
	}
	defer s3.Close(ctx)
	if got := s3.Migrated(); got != "" {
		t.Errorf("second Open migrated %q", got)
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
	for _, want := range []string{"orders", "users", "sessions"} {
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
