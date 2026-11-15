// Package testdb gives every test its own SQLite database file.
package testdb

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// New opens a fresh migrated database in a temp dir and closes it when the test ends.
func New(t testing.TB) *sqlite.Store {
	t.Helper()
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() }) // runs before the temp dir goes
	return db
}

// Seed adds a workspace with one admin user.
func Seed(t testing.TB, db *sqlite.Store) (ws, admin int64) {
	t.Helper()
	ctx := context.Background()
	ws, err := db.Workspaces().Create(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.Users().Create(ctx, ws, "admin@example.com", "Admin", "", "x", "admin")
	if err != nil {
		t.Fatal(err)
	}
	return ws, u.ID
}
