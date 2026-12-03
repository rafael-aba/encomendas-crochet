// Package store keeps the app's data in MongoDB: orders, the connected
// Google account and login sessions.
//
// MongoDB updates a single document atomically, and every rule here that
// must hold under concurrent changes (the version check, "delete only if
// never synced") is a single-document operation. A standalone MongoDB has
// no multi-document transactions, so nothing relies on them.
package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ErrNotFound means no document matched.
var ErrNotFound = errors.New("not found")

type Store struct {
	client   *mongo.Client
	db       *mongo.Database
	orders   *mongo.Collection
	accounts *mongo.Collection
	sessions *mongo.Collection
	created  []string // collections this Open created (empty if all existed)
}

// The app's collections. All are created on startup if missing.
const (
	collOrders   = "orders"
	collAccounts = "google_account"
	collSessions = "sessions"
)

// Open connects to the database named in the URI's path
// (mongodb://user:pass@host:27017/encomendas?authSource=encomendas),
// checks the connection, and makes sure everything the app needs exists:
// the database, its collections, the orders validator and the indexes. On a
// brand-new MongoDB this sets it all up; on an existing one it only adds
// what's missing and refreshes the validator. MongoDB has no separate
// "create database" step: the database comes into being with its first
// collection. Close the store with Close.
func Open(ctx context.Context, uri string) (*Store, error) {
	name, err := databaseName(uri)
	if err != nil {
		return nil, err
	}
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetServerSelectionTimeout(10 * time.Second))
	if err != nil {
		return nil, fmt.Errorf("connect to MongoDB: %w", err)
	}
	if err := client.Ping(ctx, nil); err != nil {
		client.Disconnect(context.Background())
		return nil, fmt.Errorf("reach MongoDB: %w", err)
	}
	s := &Store{client: client, db: client.Database(name)}
	s.orders = s.db.Collection(collOrders)
	s.accounts = s.db.Collection(collAccounts)
	s.sessions = s.db.Collection(collSessions)
	if err := s.ensureSchema(ctx); err != nil {
		client.Disconnect(context.Background())
		return nil, err
	}
	return s, nil
}

func (s *Store) Close(ctx context.Context) error { return s.client.Disconnect(ctx) }

// Drop deletes the whole database. Tests use it to clean up.
func (s *Store) Drop(ctx context.Context) error { return s.db.Drop(ctx) }

// Created lists the collections Open had to create (empty when the
// database was already set up). main logs it.
func (s *Store) Created() []string { return s.created }

// Name is the database's name.
func (s *Store) Name() string { return s.db.Name() }

// Orders is the raw collection, for tests and one-off maintenance only.
func (s *Store) Orders() *mongo.Collection { return s.orders }

func databaseName(uri string) (string, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return "", errors.New("MONGODB_URI is not a valid URI")
	}
	name := strings.Trim(u.Path, "/")
	if name == "" {
		return "", errors.New("MONGODB_URI must name the database, e.g. mongodb://host:27017/encomendas")
	}
	return name, nil
}

// ensureSchema is safe to run on every start: it creates what's missing
// and refreshes the validator, so a new app version can tighten it.
func (s *Store) ensureSchema(ctx context.Context) error {
	existing, err := s.db.ListCollectionNames(ctx, bson.D{})
	if err != nil {
		return fmt.Errorf("list collections: %w", err)
	}
	has := func(name string) bool { return slices.Contains(existing, name) }

	// orders: created with its validator, or its validator refreshed.
	validator := orderValidator()
	if has(collOrders) {
		err = s.db.RunCommand(ctx, bson.D{{Key: "collMod", Value: collOrders}, {Key: "validator", Value: validator}}).Err()
	} else {
		err = s.createCollection(ctx, collOrders, options.CreateCollection().SetValidator(validator))
	}
	if err != nil {
		return fmt.Errorf("set up %s collection: %w", collOrders, err)
	}
	for _, name := range []string{collAccounts, collSessions} {
		if !has(name) {
			if err := s.createCollection(ctx, name, nil); err != nil {
				return fmt.Errorf("set up %s collection: %w", name, err)
			}
		}
	}

	_, err = s.orders.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "status", Value: 1}, {Key: "dueDate", Value: 1}}},       // the list screen
		{Keys: bson.D{{Key: "syncState", Value: 1}, {Key: "nextSyncAt", Value: 1}}}, // the sync worker
	})
	if err != nil {
		return fmt.Errorf("create order indexes: %w", err)
	}

	// MongoDB deletes each session once expiresAt has passed (the TTL
	// monitor runs about once a minute; SessionIsValid also checks expiry).
	_, err = s.sessions.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "expiresAt", Value: 1}},
		Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return fmt.Errorf("create session TTL index: %w", err)
	}
	return nil
}

// createCollection creates a collection that didn't exist and records it.
// If another copy of the app created it in the meantime, that's fine too.
func (s *Store) createCollection(ctx context.Context, name string, opts *options.CreateCollectionOptionsBuilder) error {
	var err error
	if opts == nil {
		err = s.db.CreateCollection(ctx, name)
	} else {
		err = s.db.CreateCollection(ctx, name, opts)
	}
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Code == 48 { // NamespaceExists
		return nil
	}
	if err != nil {
		return err
	}
	s.created = append(s.created, name)
	return nil
}

// orderValidator mirrors the CHECK constraints the SQLite schema had. The
// API validates input first; this is the safety net underneath.
func orderValidator() bson.M {
	number := bson.A{"int", "long"}
	return bson.M{"$and": bson.A{
		bson.M{"$jsonSchema": bson.M{
			"bsonType": "object",
			"required": bson.A{"clientName", "piece", "status", "dueDate", "priceCents", "depositCents",
				"depositPaid", "syncState", "version", "createdAt", "updatedAt"},
			"properties": bson.M{
				"clientName":   bson.M{"bsonType": "string", "minLength": 1},
				"piece":        bson.M{"bsonType": "string", "minLength": 1},
				"status":       bson.M{"enum": bson.A{"waiting", "in_progress", "ready", "delivered", "cancelled"}},
				"syncState":    bson.M{"enum": bson.A{"pending", "synced", "error"}},
				"priceCents":   bson.M{"bsonType": number, "minimum": 0},
				"depositCents": bson.M{"bsonType": number, "minimum": 0},
				"depositPaid":  bson.M{"bsonType": "bool"},
				"dueDate":      bson.M{"bsonType": "string", "pattern": `^\d{4}-\d{2}-\d{2}$`},
				"startDate":    bson.M{"bsonType": bson.A{"string", "null"}, "pattern": `^\d{4}-\d{2}-\d{2}$`},
				"version":      bson.M{"bsonType": number},
			},
		}},
		// Due date not before the start date (when there is one). The dates
		// are "YYYY-MM-DD" strings, which compare correctly as text.
		bson.M{"$expr": bson.M{"$or": bson.A{
			bson.M{"$eq": bson.A{bson.M{"$ifNull": bson.A{"$startDate", nil}}, nil}},
			bson.M{"$lte": bson.A{"$startDate", "$dueDate"}},
		}}},
	}}
}

// Stamp is how the app takes "now": UTC and cut to milliseconds, which is
// what MongoDB stores, so a time read back equals the one written.
func Stamp(t time.Time) time.Time { return t.UTC().Truncate(time.Millisecond) }
