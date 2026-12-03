package syncer

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"google.golang.org/api/calendar/v3"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/testmongo"
)

// fakeCalendar keeps calendars and events in memory and can be told to fail.
type fakeCalendar struct {
	calendars map[string]map[string]*calendar.Event // calendar id -> event id -> event
	nextID    int
	calls     []string

	failNext error                   // returned (once) by the next call
	onInsert func(calendarID string) // runs inside InsertEvent, before returning
}

func newFake() *fakeCalendar {
	return &fakeCalendar{calendars: map[string]map[string]*calendar.Event{}}
}

func (f *fakeCalendar) id(prefix string) string {
	f.nextID++
	return fmt.Sprintf("%s%d", prefix, f.nextID)
}

func (f *fakeCalendar) fail() error {
	err := f.failNext
	f.failNext = nil
	return err
}

func (f *fakeCalendar) CreateCalendar(_ context.Context, name, tz string) (string, error) {
	f.calls = append(f.calls, "create-calendar")
	if err := f.fail(); err != nil {
		return "", err
	}
	id := f.id("cal")
	f.calendars[id] = map[string]*calendar.Event{}
	return id, nil
}

func (f *fakeCalendar) InsertEvent(_ context.Context, calID string, e *calendar.Event) (string, error) {
	f.calls = append(f.calls, "insert")
	if err := f.fail(); err != nil {
		return "", err
	}
	events, ok := f.calendars[calID]
	if !ok {
		return "", gcal.ErrNotFound
	}
	id := f.id("evt")
	events[id] = e
	if f.onInsert != nil {
		f.onInsert(calID)
	}
	return id, nil
}

func (f *fakeCalendar) UpdateEvent(_ context.Context, calID, eventID string, e *calendar.Event) error {
	f.calls = append(f.calls, "update")
	if err := f.fail(); err != nil {
		return err
	}
	if _, ok := f.calendars[calID][eventID]; !ok {
		return gcal.ErrNotFound
	}
	f.calendars[calID][eventID] = e
	return nil
}

func (f *fakeCalendar) DeleteEvent(_ context.Context, calID, eventID string) error {
	f.calls = append(f.calls, "delete")
	if err := f.fail(); err != nil {
		return err
	}
	if _, ok := f.calendars[calID][eventID]; !ok {
		return gcal.ErrNotFound
	}
	delete(f.calendars[calID], eventID)
	return nil
}

// the only calendar the fake has, for tests that need to look inside it.
func (f *fakeCalendar) events(t *testing.T) map[string]*calendar.Event {
	t.Helper()
	if len(f.calendars) != 1 {
		t.Fatalf("fake has %d calendars, want 1", len(f.calendars))
	}
	for _, ev := range f.calendars {
		return ev
	}
	return nil
}

type env struct {
	t    *testing.T
	st   *store.Store
	box  *secret.Box
	cal  *fakeCalendar // the main user's Google account
	cals map[string]*fakeCalendar
	s    *Syncer
	now  time.Time
	uid  bson.ObjectID // the main user
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st := testmongo.New(t)

	key := make([]byte, 32)
	rand.Read(key)
	box, _ := secret.New(base64.StdEncoding.EncodeToString(key))

	e := &env{t: t, st: st, box: box, cal: newFake(), now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	// One fake Google account per refresh token.
	e.cals = map[string]*fakeCalendar{"refresh": e.cal}
	e.s = New(st, box, "http://localhost:8080", slog.New(slog.NewTextHandler(io.Discard, nil)),
		func(token string) (gcal.Calendar, error) {
			if e.cals[token] == nil {
				e.cals[token] = newFake()
			}
			return e.cals[token], nil
		})
	e.s.now = func() time.Time { return e.now }
	e.uid = e.addUser("sub-1", "refresh")
	return e
}

// addUser signs a user in and connects their calendar with the given
// refresh token.
func (e *env) addUser(sub, refreshToken string) bson.ObjectID {
	e.t.Helper()
	u, err := e.st.SignInUser(context.Background(), sub, sub+"@example.com", e.now)
	if err == nil && refreshToken != "" {
		err = e.st.SaveUserToken(context.Background(), u.ID, e.box.Seal([]byte(refreshToken)), e.now)
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

func (e *env) user(id bson.ObjectID) store.User {
	e.t.Helper()
	u, err := e.st.GetUser(context.Background(), id)
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *env) pass() { e.s.Pass(context.Background()) }

func (e *env) create(client, status string) store.Order {
	e.t.Helper()
	return e.createFor(e.uid, client, status)
}

func (e *env) createFor(uid bson.ObjectID, client, status string) store.Order {
	e.t.Helper()
	o, err := e.st.CreateOrder(context.Background(), uid, store.OrderFields{
		ClientName: client, Piece: "Touca", Status: status, DueDate: "2026-12-20",
	}, e.now.Add(-2*time.Hour))
	if err != nil {
		e.t.Fatal(err)
	}
	return o
}

// get reads an order straight from the collection, deleted or not.
func (e *env) get(id bson.ObjectID) store.Order {
	e.t.Helper()
	var o store.Order
	if err := e.st.Orders().FindOne(context.Background(), bson.D{{Key: "_id", Value: id}}).Decode(&o); err != nil {
		e.t.Fatalf("order %s: %v", id.Hex(), err)
	}
	return o
}

func (e *env) count() int64 {
	n, _ := e.st.Orders().CountDocuments(context.Background(), bson.D{})
	return n
}

func (e *env) setStatus(id bson.ObjectID, status string) {
	e.t.Helper()
	if _, err := e.st.UpdateOrderStatus(context.Background(), e.uid, id, status, e.now.Add(-time.Hour)); err != nil {
		e.t.Fatal(err)
	}
}

func TestFirstPassCreatesCalendarAndInsertsEvent(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")

	e.pass()

	if e.user(e.uid).CalendarID == nil {
		t.Fatal("calendar id not saved")
	}
	got := e.get(o.ID)
	if got.SyncState != "synced" || got.GoogleEventID == nil {
		t.Fatalf("order after pass: %+v", got)
	}
	ev := e.cal.events(t)[*got.GoogleEventID]
	if ev == nil || !strings.Contains(ev.Summary, "Maria") || ev.ColorId != "5" {
		t.Errorf("event = %+v", ev)
	}

	// Nothing left to do: a second pass makes no calls.
	before := len(e.cal.calls)
	e.pass()
	if len(e.cal.calls) != before {
		t.Errorf("second pass made calls: %v", e.cal.calls[before:])
	}
}

func TestChangeUpdatesEvent(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	e.pass()

	e.setStatus(o.ID, "ready")
	e.pass()

	got := e.get(o.ID)
	if got.SyncState != "synced" {
		t.Fatalf("sync_state = %s", got.SyncState)
	}
	if ev := e.cal.events(t)[*got.GoogleEventID]; ev.ColorId != "10" {
		t.Errorf("colour after Pronto = %s, want 10", ev.ColorId)
	}
}

func TestEventDeletedInGoogleIsRecreated(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	e.pass()
	oldID := *e.get(o.ID).GoogleEventID
	delete(e.cal.events(t), oldID) // deleted by hand in Google Calendar

	e.setStatus(o.ID, "in_progress")
	e.pass()

	got := e.get(o.ID)
	if got.SyncState != "synced" || got.GoogleEventID == nil || *got.GoogleEventID == oldID {
		t.Fatalf("not recreated: %+v", got)
	}
	if len(e.cal.events(t)) != 1 {
		t.Errorf("%d events, want 1", len(e.cal.events(t)))
	}
}

func TestCancelRemovesEventAndUncancelBringsItBack(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	e.pass()

	e.setStatus(o.ID, "cancelled")
	e.pass()
	got := e.get(o.ID)
	if got.GoogleEventID != nil || got.SyncState != "synced" || len(e.cal.events(t)) != 0 {
		t.Fatalf("after cancel: %+v, %d events", got, len(e.cal.events(t)))
	}

	e.setStatus(o.ID, "waiting")
	e.pass()
	if got := e.get(o.ID); got.GoogleEventID == nil || len(e.cal.events(t)) != 1 {
		t.Fatalf("after un-cancel: %+v", got)
	}
}

func TestSoftDeletedOrderLosesEventAndRow(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	e.pass()

	// It has an event now, so DeleteOrder only marks it.
	found, err := e.st.DeleteOrder(context.Background(), e.uid, o.ID, e.now)
	if err != nil || !found || e.count() != 1 {
		t.Fatal(found, err, e.count())
	}
	e.pass()

	if len(e.cal.events(t)) != 0 {
		t.Error("event not deleted")
	}
	if e.count() != 0 {
		t.Error("document not purged")
	}
}

func TestEditDuringSyncStaysPending(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	// While the insert is "in flight", the order is changed.
	e.cal.onInsert = func(string) {
		e.cal.onInsert = nil
		e.setStatus(o.ID, "in_progress")
	}

	e.pass()
	got := e.get(o.ID)
	if got.SyncState != "pending" || got.GoogleEventID == nil {
		t.Fatalf("after racing edit: %+v (want pending with an event id)", got)
	}

	e.pass()
	got = e.get(o.ID)
	if got.SyncState != "synced" {
		t.Fatalf("second pass: %+v", got)
	}
	if ev := e.cal.events(t)[*got.GoogleEventID]; ev.ColorId != "7" {
		t.Errorf("event colour %s, want 7 (Em produção)", ev.ColorId)
	}
}

func TestOrderDeletedDuringInsertLeavesNoEvent(t *testing.T) {
	e := newEnv(t)
	o := e.create("Maria", "waiting")
	e.cal.onInsert = func(string) {
		e.cal.onInsert = nil
		// No event id saved yet, so the API deletes it outright.
		e.st.DeleteOrder(context.Background(), e.uid, o.ID, e.now)
	}

	e.pass()
	if n := len(e.cal.events(t)); n != 0 {
		t.Errorf("%d events left for a deleted order", n)
	}
}

func TestFailureBacksOffThenRecovers(t *testing.T) {
	e := newEnv(t)
	e.pass() // create the calendar first
	o := e.create("Maria", "waiting")
	e.cal.failNext = errors.New("googleapi: Error 503: backend error")

	e.pass()
	got := e.get(o.ID)
	if got.SyncState != "error" || got.SyncAttempts != 1 || !strings.Contains(got.SyncError, "503") {
		t.Fatalf("after failure: %+v", got)
	}
	if got.NextSyncAt == nil || !got.NextSyncAt.Equal(e.now.Add(time.Minute)) {
		t.Errorf("nextSyncAt = %v, want one minute later", got.NextSyncAt)
	}

	// Not due yet: no call.
	calls := len(e.cal.calls)
	e.pass()
	if len(e.cal.calls) != calls {
		t.Error("retried before the wait was over")
	}

	e.now = e.now.Add(time.Minute)
	e.pass()
	got = e.get(o.ID)
	if got.SyncState != "synced" || got.SyncAttempts != 0 || got.SyncError != "" || got.NextSyncAt != nil {
		t.Fatalf("after recovery: %+v", got)
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour, time.Hour}
	for i, w := range want {
		if got := Backoff(i + 1); got != w {
			t.Errorf("Backoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestDeletedCalendarIsRecreatedAndEverythingResent(t *testing.T) {
	e := newEnv(t)
	a := e.create("Ana", "waiting")
	b := e.create("Bia", "ready")
	e.pass()
	e.cal.calendars = map[string]map[string]*calendar.Event{} // the whole calendar was deleted

	e.setStatus(a.ID, "in_progress") // the next change discovers it
	e.pass()                         // update 404 -> insert 404 -> reset
	e.pass()                         // new calendar, both orders resent

	if got := e.get(a.ID); got.SyncState != "synced" {
		t.Errorf("a: %+v", got)
	}
	if got := e.get(b.ID); got.SyncState != "synced" {
		t.Errorf("b: %+v", got)
	}
	if n := len(e.cal.events(t)); n != 2 {
		t.Errorf("%d events in the new calendar, want 2", n)
	}
}

func TestRevokedAccessPausesUntilReconnect(t *testing.T) {
	e := newEnv(t)
	e.pass()
	o := e.create("Maria", "waiting")
	e.cal.failNext = errors.Join(gcal.ErrAuth, errors.New("oauth2: invalid_grant"))

	e.pass()
	if !e.user(e.uid).NeedsReconnect {
		t.Fatal("needs_reconnect not set")
	}
	if got := e.get(o.ID); got.SyncState != "pending" {
		t.Errorf("order should stay pending (not failed) while disconnected: %+v", got)
	}

	calls := len(e.cal.calls)
	e.pass()
	if len(e.cal.calls) != calls {
		t.Error("worker kept calling Google while disconnected")
	}
}

func TestUnconnectedUserIsSkipped(t *testing.T) {
	e := newEnv(t)
	e.pass()                        // the main user's calendar
	other := e.addUser("sub-2", "") // signed in, never granted calendar access
	e.createFor(other, "Maria", "waiting")
	e.pass()
	if len(e.cals) != 1 || len(e.cal.calls) != 1 {
		t.Errorf("calls for a user without access: %v (%d accounts)", e.cal.calls, len(e.cals))
	}
}

func TestEachUserSyncsToTheirOwnCalendar(t *testing.T) {
	e := newEnv(t)
	other := e.addUser("sub-2", "refresh-2")
	mine := e.create("Ana", "waiting")
	theirs := e.createFor(other, "Bia", "ready")

	e.pass()

	a, b := e.user(e.uid), e.user(other)
	if a.CalendarID == nil || b.CalendarID == nil {
		t.Fatalf("calendars: %v / %v", a.CalendarID, b.CalendarID)
	}
	if ev := e.cal.calendars[*a.CalendarID][*e.get(mine.ID).GoogleEventID]; ev == nil || !strings.Contains(ev.Summary, "Ana") {
		t.Errorf("main user's event: %+v", ev)
	}
	theirCal := e.cals["refresh-2"]
	if ev := theirCal.calendars[*b.CalendarID][*e.get(theirs.ID).GoogleEventID]; ev == nil || !strings.Contains(ev.Summary, "Bia") {
		t.Errorf("other user's event: %+v", ev)
	}
	if len(e.cal.events(t)) != 1 || len(theirCal.events(t)) != 1 {
		t.Error("an order went to the wrong account")
	}
}

func TestOneUsersProblemsDontStopTheOthers(t *testing.T) {
	e := newEnv(t)
	other := e.addUser("sub-2", "refresh-2")
	e.pass() // both calendars exist

	// The main user revoked access; the other one deleted their calendar.
	e.cal.failNext = errors.Join(gcal.ErrAuth, errors.New("oauth2: invalid_grant"))
	e.cals["refresh-2"].calendars = map[string]map[string]*calendar.Event{}
	e.create("Ana", "waiting")
	theirs := e.createFor(other, "Bia", "waiting")
	third := e.addUser("sub-3", "refresh-3")
	fine := e.createFor(third, "Cora", "waiting")

	e.pass()
	if !e.user(e.uid).NeedsReconnect {
		t.Error("main user not marked for reconnect")
	}
	if e.user(other).NeedsReconnect {
		t.Error("other user marked for reconnect")
	}
	if got := e.get(fine.ID); got.SyncState != "synced" {
		t.Errorf("third user's order: %+v", got)
	}

	e.pass() // the other user's calendar is recreated
	if got := e.get(theirs.ID); got.SyncState != "synced" {
		t.Errorf("other user's order after their calendar was recreated: %+v", got)
	}
}

func TestNudgeNeverBlocks(t *testing.T) {
	e := newEnv(t)
	for range 5 {
		e.s.Nudge()
	}
}
