package store

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// The google_account collection holds a single document with this id.
const accountID = "google"

// GoogleAccount is the connected Google account.
type GoogleAccount struct {
	Email string `bson:"email"`
	// AES-256-GCM: 12-byte nonce followed by the ciphertext (internal/secret).
	RefreshTokenEnc []byte `bson:"refreshTokenEnc"`
	// nil until the sync worker has created the calendar.
	CalendarID *string `bson:"calendarId"`
	// Set when Google rejects the refresh token; the worker pauses until
	// the user reconnects.
	NeedsReconnect bool      `bson:"needsReconnect"`
	ConnectedAt    time.Time `bson:"connectedAt"`
}

func (s *Store) GetGoogleAccount(ctx context.Context) (GoogleAccount, error) {
	var a GoogleAccount
	err := s.accounts.FindOne(ctx, bson.D{{Key: "_id", Value: accountID}}).Decode(&a)
	return a, notFound(err)
}

// SaveGoogleAccount stores (or replaces) the connection after the user grants
// access. The calendar id, if any, is kept.
func (s *Store) SaveGoogleAccount(ctx context.Context, email string, refreshTokenEnc []byte, now time.Time) error {
	_, err := s.accounts.UpdateOne(ctx, bson.D{{Key: "_id", Value: accountID}},
		bson.D{{Key: "$set", Value: bson.D{
			{Key: "email", Value: email},
			{Key: "refreshTokenEnc", Value: refreshTokenEnc},
			{Key: "needsReconnect", Value: false},
			{Key: "connectedAt", Value: now},
		}}},
		options.UpdateOne().SetUpsert(true))
	return err
}

// SetCalendarID records (or, with nil, forgets) the app's calendar.
func (s *Store) SetCalendarID(ctx context.Context, calendarID *string) error {
	_, err := s.accounts.UpdateOne(ctx, bson.D{{Key: "_id", Value: accountID}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "calendarId", Value: calendarID}}}})
	return err
}

func (s *Store) SetNeedsReconnect(ctx context.Context) error {
	_, err := s.accounts.UpdateOne(ctx, bson.D{{Key: "_id", Value: accountID}},
		bson.D{{Key: "$set", Value: bson.D{{Key: "needsReconnect", Value: true}}}})
	return err
}

// DeleteGoogleAccount is for tests.
func (s *Store) DeleteGoogleAccount(ctx context.Context) error {
	_, err := s.accounts.DeleteOne(ctx, bson.D{{Key: "_id", Value: accountID}})
	return err
}

// ---------------------------------------------------------------------------
// Sessions. Only a hash of the cookie value is stored, so reading the
// database doesn't give anyone a usable session.

// Session roles. The user signs in with Google; the admin with ADMIN_USER
// and ADMIN_PASSWORD, read-only.
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

type session struct {
	TokenHash string    `bson:"_id"`
	Role      string    `bson:"role,omitempty"` // missing on sessions from before roles: user
	CreatedAt time.Time `bson:"createdAt"`
	ExpiresAt time.Time `bson:"expiresAt"`
}

func (s *Store) CreateSession(ctx context.Context, tokenHash, role string, now, expires time.Time) error {
	_, err := s.sessions.InsertOne(ctx, session{TokenHash: tokenHash, Role: role, CreatedAt: now, ExpiresAt: expires})
	return err
}

// SessionRole returns the role of a session that exists and hasn't
// expired; ok is false otherwise. It checks expiry itself: MongoDB's TTL
// cleanup only runs about once a minute.
func (s *Store) SessionRole(ctx context.Context, tokenHash string, now time.Time) (role string, ok bool, err error) {
	var sess session
	err = s.sessions.FindOne(ctx, bson.D{
		{Key: "_id", Value: tokenHash},
		{Key: "expiresAt", Value: bson.D{{Key: "$gt", Value: now}}},
	}).Decode(&sess)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if sess.Role == "" {
		sess.Role = RoleUser
	}
	return sess.Role, true, nil
}

// SessionIsValid reports whether the session exists and hasn't expired.
func (s *Store) SessionIsValid(ctx context.Context, tokenHash string, now time.Time) (bool, error) {
	_, ok, err := s.SessionRole(ctx, tokenHash, now)
	return ok, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.sessions.DeleteOne(ctx, bson.D{{Key: "_id", Value: tokenHash}})
	return err
}
