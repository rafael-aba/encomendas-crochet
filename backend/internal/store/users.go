package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// User is someone who signs in with Google. Each user has their own orders
// and their own calendar, in their own Google account.
type User struct {
	ID bson.ObjectID `bson:"_id"`
	// Google's stable id for the account (the "sub" claim). nil only for
	// the user carried over from the single-user version, until they next
	// sign in.
	GoogleSub *string `bson:"googleSub"`
	Email     string  `bson:"email"` // lower case; updated on every sign-in
	// AES-256-GCM: 12-byte nonce followed by the ciphertext
	// (internal/secret). nil until the user grants calendar access.
	RefreshTokenEnc []byte `bson:"refreshTokenEnc"`
	// nil until the sync worker has created the user's calendar.
	CalendarID *string `bson:"calendarId"`
	// Set when Google rejects the refresh token; the worker skips this
	// user until they reconnect.
	NeedsReconnect bool       `bson:"needsReconnect"`
	CreatedAt      time.Time  `bson:"createdAt"`
	ConnectedAt    *time.Time `bson:"connectedAt"`
}

// Connected reports whether the user's calendar can be synced: access was
// granted and Google hasn't rejected it since.
func (u User) Connected() bool { return len(u.RefreshTokenEnc) > 0 && !u.NeedsReconnect }

// SignInUser returns the user for a Google account, creating them on their
// first sign-in, and records their current email.
func (s *Store) SignInUser(ctx context.Context, sub, email string, now time.Time) (User, error) {
	email = strings.ToLower(email)
	after := options.FindOneAndUpdate().SetReturnDocument(options.After)
	setEmail := bson.D{{Key: "$set", Value: bson.D{{Key: "email", Value: email}}}}

	var u User
	err := s.users.FindOneAndUpdate(ctx, bson.D{{Key: "googleSub", Value: sub}}, setEmail, after).Decode(&u)
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return u, err
	}

	// The user carried over from the single-user version has no Google id
	// yet. Their first sign-in by email claims it.
	claim := bson.D{{Key: "$set", Value: bson.D{{Key: "googleSub", Value: sub}}}}
	err = s.users.FindOneAndUpdate(ctx, bson.D{{Key: "googleSub", Value: nil}, {Key: "email", Value: email}}, claim, after).Decode(&u)
	if !errors.Is(err, mongo.ErrNoDocuments) {
		return u, err
	}

	u = User{ID: bson.NewObjectID(), GoogleSub: &sub, Email: email, CreatedAt: now}
	_, err = s.users.InsertOne(ctx, u)
	if mongo.IsDuplicateKeyError(err) {
		// Two first sign-ins at once: the other one created the user.
		err = s.users.FindOne(ctx, bson.D{{Key: "googleSub", Value: sub}}).Decode(&u)
	}
	return u, err
}

func (s *Store) GetUser(ctx context.Context, id bson.ObjectID) (User, error) {
	var u User
	err := s.users.FindOne(ctx, bson.D{{Key: "_id", Value: id}}).Decode(&u)
	return u, notFound(err)
}

// UserEmails maps every user's id to their email, for the admin's view.
func (s *Store) UserEmails(ctx context.Context) (map[bson.ObjectID]string, error) {
	cur, err := s.users.Find(ctx, bson.D{}, options.Find().SetProjection(bson.D{{Key: "email", Value: 1}}))
	if err != nil {
		return nil, err
	}
	var users []User
	if err := cur.All(ctx, &users); err != nil {
		return nil, err
	}
	out := make(map[bson.ObjectID]string, len(users))
	for _, u := range users {
		out[u.ID] = u.Email
	}
	return out, nil
}

// ListConnectedUsers returns the users whose calendars can be synced.
func (s *Store) ListConnectedUsers(ctx context.Context) ([]User, error) {
	cur, err := s.users.Find(ctx, bson.D{
		{Key: "refreshTokenEnc", Value: bson.D{{Key: "$ne", Value: nil}}},
		{Key: "needsReconnect", Value: false},
	}, options.Find().SetSort(bson.D{{Key: "_id", Value: 1}}))
	if err != nil {
		return nil, err
	}
	users := []User{}
	if err := cur.All(ctx, &users); err != nil {
		return nil, err
	}
	return users, nil
}

// SaveUserToken stores (or replaces) the user's refresh token after they
// grant calendar access. The calendar id, if any, is kept.
func (s *Store) SaveUserToken(ctx context.Context, id bson.ObjectID, refreshTokenEnc []byte, now time.Time) error {
	return s.updateUser(ctx, id, bson.D{
		{Key: "refreshTokenEnc", Value: refreshTokenEnc},
		{Key: "needsReconnect", Value: false},
		{Key: "connectedAt", Value: now},
	})
}

// SetCalendarID records (or, with nil, forgets) the user's calendar.
func (s *Store) SetCalendarID(ctx context.Context, userID bson.ObjectID, calendarID *string) error {
	return s.updateUser(ctx, userID, bson.D{{Key: "calendarId", Value: calendarID}})
}

func (s *Store) SetNeedsReconnect(ctx context.Context, userID bson.ObjectID) error {
	return s.updateUser(ctx, userID, bson.D{{Key: "needsReconnect", Value: true}})
}

func (s *Store) updateUser(ctx context.Context, id bson.ObjectID, set bson.D) error {
	res, err := s.users.UpdateOne(ctx, bson.D{{Key: "_id", Value: id}}, bson.D{{Key: "$set", Value: set}})
	if err == nil && res.MatchedCount == 0 {
		err = ErrNotFound
	}
	return err
}

// ---------------------------------------------------------------------------
// Sessions. Only a hash of the cookie value is stored, so reading the
// database doesn't give anyone a usable session.

// Session roles. Users sign in with Google; the admin with ADMIN_USER and
// ADMIN_PASSWORD, and reads everyone's orders without changing them.
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// Session is who a valid session belongs to.
type Session struct {
	Role   string
	UserID bson.ObjectID // zero for the admin
}

type session struct {
	TokenHash string         `bson:"_id"`
	Role      string         `bson:"role,omitempty"` // missing on sessions from before roles: user
	UserID    *bson.ObjectID `bson:"userId,omitempty"`
	CreatedAt time.Time      `bson:"createdAt"`
	ExpiresAt time.Time      `bson:"expiresAt"`
}

// CreateSession stores a session. userID is nil for the admin.
func (s *Store) CreateSession(ctx context.Context, tokenHash, role string, userID *bson.ObjectID, now, expires time.Time) error {
	_, err := s.sessions.InsertOne(ctx, session{TokenHash: tokenHash, Role: role, UserID: userID, CreatedAt: now, ExpiresAt: expires})
	return err
}

// GetSession returns a session that exists and hasn't expired; ok is false
// otherwise. It checks expiry itself: MongoDB's TTL cleanup only runs about
// once a minute. A user session must name its user.
func (s *Store) GetSession(ctx context.Context, tokenHash string, now time.Time) (sess Session, ok bool, err error) {
	var doc session
	err = s.sessions.FindOne(ctx, bson.D{
		{Key: "_id", Value: tokenHash},
		{Key: "expiresAt", Value: bson.D{{Key: "$gt", Value: now}}},
	}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, err
	}
	sess.Role = doc.Role
	if sess.Role == "" {
		sess.Role = RoleUser
	}
	if sess.Role == RoleUser {
		if doc.UserID == nil {
			return Session{}, false, nil
		}
		sess.UserID = *doc.UserID
	}
	return sess, true, nil
}

// SessionIsValid reports whether the session exists and hasn't expired.
func (s *Store) SessionIsValid(ctx context.Context, tokenHash string, now time.Time) (bool, error) {
	_, ok, err := s.GetSession(ctx, tokenHash, now)
	return ok, err
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.sessions.DeleteOne(ctx, bson.D{{Key: "_id", Value: tokenHash}})
	return err
}
