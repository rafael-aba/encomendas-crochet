// Package testmongo gives each test its own empty MongoDB database.
//
// The server comes from MONGODB_TEST_URI (no database in the path), which
// `make test` sets after starting a throwaway mongo container. Without it,
// tests that need a database are skipped with a message.
package testmongo

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rafael-aba/encomendas-crochet/backend/internal/store"
)

func New(t *testing.T) *store.Store {
	t.Helper()
	base := os.Getenv("MONGODB_TEST_URI")
	if base == "" {
		t.Skip("needs MongoDB: run `make test`, which starts one (or set MONGODB_TEST_URI)")
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "test_" + hex.EncodeToString(b)

	// Put the database name in the URI's path, keeping any query string.
	uri, query, _ := strings.Cut(base, "?")
	uri = strings.TrimRight(uri, "/") + "/" + name
	if query != "" {
		uri += "?" + query
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	s, err := store.Open(ctx, uri)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		s.Drop(ctx)
		s.Close(ctx)
	})
	return s
}
