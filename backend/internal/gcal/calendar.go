// Package gcal is everything that talks to Google Calendar: the small
// Calendar interface the sync worker uses, the real client behind it, and
// renderEvent, which turns an order into an event.
package gcal

import (
	"context"
	"errors"
	"net/http"

	"golang.org/x/oauth2"
	"google.golang.org/api/calendar/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
)

// Scope lets the app create its own calendars and manage only their
// events; it can't see or change the user's other calendars.
const Scope = "https://www.googleapis.com/auth/calendar.app.created"

// CalendarName and TimeZone describe the calendar the app creates.
const (
	CalendarName = "Encomendas de crochê"
	TimeZone     = "America/Sao_Paulo"
)

var (
	// ErrNotFound: Google answered 404 or 410. For an event call it can
	// mean the event or the whole calendar is gone.
	ErrNotFound = errors.New("not found in Google Calendar")
	// ErrAuth: Google rejected the refresh token (access revoked, or the
	// token expired). Only reconnecting fixes it.
	ErrAuth = errors.New("Google rejected the stored access; reconnect needed")
)

// Calendar is all the sync worker needs from Google. Tests use a fake.
type Calendar interface {
	CreateCalendar(ctx context.Context, name, timeZone string) (id string, err error)
	InsertEvent(ctx context.Context, calendarID string, e *calendar.Event) (eventID string, err error)
	UpdateEvent(ctx context.Context, calendarID, eventID string, e *calendar.Event) error
	DeleteEvent(ctx context.Context, calendarID, eventID string) error
}

// Client is the real Calendar, acting as the user with a stored refresh token.
type Client struct {
	svc *calendar.Service
}

// NewClient builds a client from the OAuth app config and the user's refresh token.
// The oauth2 token source exchanges the refresh token for short-lived access
// tokens as needed and caches them.
func NewClient(ctx context.Context, cfg *oauth2.Config, refreshToken string) (*Client, error) {
	ts := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: refreshToken})
	svc, err := calendar.NewService(ctx, option.WithTokenSource(ts))
	if err != nil {
		return nil, err
	}
	return &Client{svc: svc}, nil
}

func (c *Client) CreateCalendar(ctx context.Context, name, timeZone string) (string, error) {
	cal, err := c.svc.Calendars.Insert(&calendar.Calendar{Summary: name, TimeZone: timeZone}).Context(ctx).Do()
	if err != nil {
		return "", classify(err)
	}
	return cal.Id, nil
}

func (c *Client) InsertEvent(ctx context.Context, calendarID string, e *calendar.Event) (string, error) {
	ev, err := c.svc.Events.Insert(calendarID, e).Context(ctx).Do()
	if err != nil {
		return "", classify(err)
	}
	return ev.Id, nil
}

func (c *Client) UpdateEvent(ctx context.Context, calendarID, eventID string, e *calendar.Event) error {
	_, err := c.svc.Events.Update(calendarID, eventID, e).Context(ctx).Do()
	return classify(err)
}

func (c *Client) DeleteEvent(ctx context.Context, calendarID, eventID string) error {
	return classify(c.svc.Events.Delete(calendarID, eventID).Context(ctx).Do())
}

// classify turns Google's errors into ErrNotFound / ErrAuth where they
// apply, keeping the original message for the log and the app.
func classify(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && (apiErr.Code == http.StatusNotFound || apiErr.Code == http.StatusGone) {
		return errors.Join(ErrNotFound, err)
	}
	// A failed token refresh surfaces as *oauth2.RetrieveError, wrapped in
	// the *url.Error of the API call.
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) && retrieveErr.ErrorCode == "invalid_grant" {
		return errors.Join(ErrAuth, err)
	}
	return err
}
