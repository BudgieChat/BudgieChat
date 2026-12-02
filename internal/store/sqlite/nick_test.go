package sqlite

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
)

// an older database with users keeps them, nick and title come as null, and the index then works.
func TestNickMigrationKeepsOldUsers(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, _ := s.Workspaces().Create(ctx, "w")
	for _, e := range []string{"a@x.co", "b@x.co", "c@x.co"} {
		if _, err := s.Users().Create(ctx, ws, e, "N", "", "h", "member"); err != nil {
			t.Fatal(err)
		}
	}
	// turn the database back into one from before 0024
	for _, q := range []string{"DROP INDEX users_nick_key", "ALTER TABLE users DROP COLUMN nick", "ALTER TABLE users DROP COLUMN title",
		"DELETE FROM schema_migrations WHERE version = '0024_nick_title'"} {
		if _, err := s.DB().ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrateFS(ctx, s, migrations, nil); err != nil {
		t.Fatal(err)
	}
	users, err := s.Users().List(ctx, ws)
	if err != nil || len(users) != 3 {
		t.Fatalf("users: %v %v", users, err)
	}
	for _, u := range users {
		if u.Nick != nil || u.Title != nil {
			t.Fatalf("old user got a value: %v", u)
		}
	}
	nick := "taken"
	if _, err := s.Users().Create(ctx, ws, "d@x.co", "D", nick, "h", "member"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Users().Create(ctx, ws, "e@x.co", "E", "TAKEN", "h", "member"); err == nil {
		t.Fatal("index missing after migration")
	}
	_ = fs.ValidPath
}
