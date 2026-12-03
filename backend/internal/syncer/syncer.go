// Package syncer is the background worker that keeps Google Calendar in
// step with the orders table. The app is the source of truth; sync is one
// way, from the app to the calendar.
package syncer

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/gcal"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/secret"
	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

// How often to look for retries when nothing wakes the worker.
const tick = time.Minute

// Syncer pushes order changes to Google Calendar.
type Syncer struct {
	st      *store.Store
	box     *secret.Box
	baseURL string
	log     *slog.Logger
	// newCalendar builds a Calendar for a refresh token. The real one wraps
	// gcal.NewClient; tests return a fake.
	newCalendar func(refreshToken string) (gcal.Calendar, error)
	now         func() time.Time

	wake chan struct{}

	// The Calendar client is kept between passes so its cached access token
	// is reused; it is rebuilt when the refresh token changes (reconnect).
	cal      gcal.Calendar
	calToken string
}

func New(st *store.Store, box *secret.Box, baseURL string, log *slog.Logger,
	newCalendar func(refreshToken string) (gcal.Calendar, error)) *Syncer {
	return &Syncer{
		st:          st,
		box:         box,
		baseURL:     baseURL,
		log:         log,
		newCalendar: newCalendar,
		now:         func() time.Time { return store.Stamp(time.Now()) },
		wake:        make(chan struct{}, 1),
	}
}

// Nudge asks for a pass as soon as possible. It never blocks: if a nudge is
// already waiting, this one is folded into it.
func (s *Syncer) Nudge() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run syncs until ctx is cancelled: once at start, then on every nudge and
// every minute (for retries whose wait has passed).
func (s *Syncer) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		s.Pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

// errCalendarGone means inserting into the calendar returned 404: the user (or
// something) deleted the whole calendar.
var errCalendarGone = errors.New("the app's calendar no longer exists")

// Pass syncs every order that is due. It's exported for tests.
func (s *Syncer) Pass(ctx context.Context) {
	acct, err := s.st.GetGoogleAccount(ctx)
	if errors.Is(err, store.ErrNotFound) || (err == nil && acct.NeedsReconnect) {
		return // nothing connected yet, or waiting for the user to reconnect
	}
	if err != nil {
		s.log.Error("sync: read account", "error", err)
		return
	}

	cal, err := s.calendarFor(acct)
	if err != nil {
		s.log.Error("sync: build calendar client", "error", err)
		return
	}

	var calID string
	if acct.CalendarID != nil {
		calID = *acct.CalendarID
	} else {
		calID, err = cal.CreateCalendar(ctx, gcal.CalendarName, gcal.TimeZone)
		if err != nil {
			s.handleAccountError(ctx, "create calendar", err)
			return
		}
		if err := s.st.SetCalendarID(ctx, &calID); err != nil {
			s.log.Error("sync: save calendar id", "error", err)
			return
		}
		s.log.Info("sync: created calendar", "calendar_id", calID)
	}

	orders, err := s.st.ListOrdersToSync(ctx, s.now())
	if err != nil {
		s.log.Error("sync: list orders", "error", err)
		return
	}
	for _, o := range orders {
		if ctx.Err() != nil {
			return
		}
		err := s.syncOne(ctx, cal, calID, o)
		switch {
		case err == nil:
			continue
		case errors.Is(err, errCalendarGone):
			s.log.Warn("sync: calendar was deleted; recreating it and sending every order again")
			s.resetCalendar(ctx)
			s.Nudge()
			return
		case errors.Is(err, gcal.ErrAuth):
			s.handleAccountError(ctx, "sync order", err)
			return
		default:
			s.recordFailure(ctx, o, err)
		}
	}
}

func (s *Syncer) calendarFor(acct store.GoogleAccount) (gcal.Calendar, error) {
	token, err := s.box.Open(acct.RefreshTokenEnc)
	if err != nil {
		return nil, err
	}
	if s.cal == nil || s.calToken != string(token) {
		cal, err := s.newCalendar(string(token))
		if err != nil {
			return nil, err
		}
		s.cal, s.calToken = cal, string(token)
	}
	return s.cal, nil
}

// syncOne brings one order's event in line with the order.
func (s *Syncer) syncOne(ctx context.Context, cal gcal.Calendar, calID string, o store.Order) error {
	switch {
	case o.DeletedAt != nil:
		if o.GoogleEventID != nil {
			if err := cal.DeleteEvent(ctx, calID, *o.GoogleEventID); err != nil && !errors.Is(err, gcal.ErrNotFound) {
				return err
			}
		}
		return s.st.PurgeDeletedOrder(ctx, o.ID)

	case o.Status == "cancelled":
		if o.GoogleEventID != nil {
			if err := cal.DeleteEvent(ctx, calID, *o.GoogleEventID); err != nil && !errors.Is(err, gcal.ErrNotFound) {
				return err
			}
			if _, err := s.st.SetOrderEventID(ctx, o.ID, nil); err != nil {
				return err
			}
		}
		return s.markSynced(ctx, o)
	}

	event := gcal.RenderEvent(o, s.baseURL)

	if o.GoogleEventID != nil {
		err := cal.UpdateEvent(ctx, calID, *o.GoogleEventID, event)
		if err == nil {
			return s.markSynced(ctx, o)
		}
		if !errors.Is(err, gcal.ErrNotFound) {
			return err
		}
		// The event was deleted by hand in Google Calendar (or the whole
		// calendar was): fall through and create it again.
	}

	eventID, err := cal.InsertEvent(ctx, calID, event)
	if errors.Is(err, gcal.ErrNotFound) {
		return errCalendarGone
	}
	if err != nil {
		return err
	}
	found, err := s.st.SetOrderEventID(ctx, o.ID, &eventID)
	if err != nil {
		return err
	}
	if !found {
		// The order was deleted outright while the event was being
		// created. Remove the event again so it doesn't linger.
		if err := cal.DeleteEvent(ctx, calID, eventID); err != nil && !errors.Is(err, gcal.ErrNotFound) {
			s.log.Warn("sync: could not remove event of a deleted order", "event_id", eventID, "error", err)
		}
		return nil
	}
	return s.markSynced(ctx, o)
}

// markSynced only succeeds if the order still has the version that was
// sent. Otherwise it changed in the meantime, stays pending, and goes out
// again on the next pass.
func (s *Syncer) markSynced(ctx context.Context, o store.Order) error {
	return s.st.MarkOrderSynced(ctx, o.ID, o.Version, s.now())
}

// recordFailure marks the order as failed and schedules a retry: 1, 2, 4,
// 8 ... minutes after each failure, up to an hour.
func (s *Syncer) recordFailure(ctx context.Context, o store.Order, syncErr error) {
	s.log.Warn("sync: order failed", "order_id", o.ID, "attempt", o.SyncAttempts+1, "error", syncErr)
	msg := syncErr.Error()
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	next := s.now().Add(Backoff(int(o.SyncAttempts) + 1))
	err := s.st.MarkOrderSyncFailed(ctx, o.ID, o.Version, msg, next)
	if err != nil {
		s.log.Error("sync: record failure", "order_id", o.ID, "error", err)
	}
}

// Backoff is the wait before retry number attempt (1-based).
func Backoff(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 7 { // 2^6 = 64 minutes is already past the cap
		return time.Hour
	}
	return min(time.Duration(1<<(attempt-1))*time.Minute, time.Hour)
}

// handleAccountError deals with failures that affect the whole account.
func (s *Syncer) handleAccountError(ctx context.Context, what string, err error) {
	if errors.Is(err, gcal.ErrAuth) {
		s.log.Warn("sync: Google rejected the refresh token; pausing until the user reconnects", "error", err)
		if err := s.st.SetNeedsReconnect(ctx); err != nil {
			s.log.Error("sync: set needs_reconnect", "error", err)
		}
		return
	}
	s.log.Error("sync: "+what, "error", err)
}

// resetCalendar forgets the calendar and every event id, so the next pass
// creates a new calendar and sends every order again.
func (s *Syncer) resetCalendar(ctx context.Context) {
	if err := s.st.ResetCalendar(ctx); err != nil {
		s.log.Error("sync: reset calendar", "error", err)
	}
}
