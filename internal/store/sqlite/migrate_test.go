package sqlite

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestMigrate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "budgie.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()
	if _, err := os.Stat(filepath.Join(dir, "backups")); !os.IsNotExist(err) {
		t.Fatal("a new database was copied")
	}
	if _, err := s.Workspaces().Create(ctx, "w"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(ctx, path); err != nil { // nothing new to apply
		t.Fatal(err)
	}
	if err := s.Optimize(ctx); err != nil {
		t.Fatal(err)
	}

	// a new migration: the database is copied first, as it was
	initSQL, _ := fs.ReadFile(migrations, "migrations/0001_init.sql")
	fsys := fstest.MapFS{
		"migrations/0001_init.sql": {Data: initSQL},
		"migrations/0002_x.sql":    {Data: []byte("CREATE TABLE x (a INTEGER)")},
	}
	if err := migrateFS(ctx, s, fsys); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(dir, "backups", "pre-0002_x.db")
	old, err := Open(ctx, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	var tables int
	old.DB().QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'x'").Scan(&tables)
	if any, _ := old.Workspaces().Any(ctx); !any || tables != 0 {
		t.Fatalf("copy has data %v, table x %d", any, tables)
	}
	old.Close()

	// an older binary must not open a newer database
	if err := migrateFS(ctx, s, migrations); err == nil || !strings.Contains(err.Error(), "0002_x") {
		t.Fatalf("unknown migration: %v", err)
	}

	// a broken migration leaves nothing behind
	fsys["migrations/0003_y.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE y (a INTEGER); NOT SQL")}
	if err := migrateFS(ctx, s, fsys); err == nil {
		t.Fatal("bad migration applied")
	}
	var y, applied int
	s.DB().QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'y'").Scan(&y)
	s.DB().QueryRow("SELECT count(*) FROM schema_migrations WHERE version = '0003_y'").Scan(&applied)
	if y != 0 || applied != 0 {
		t.Fatalf("after a failed migration: table %d, row %d", y, applied)
	}

	// fixed and tried again after more writes: the copy is taken again, with
	// them, and the copy of the upgrade before goes
	if _, err := s.Workspaces().Create(ctx, "after the failure"); err != nil {
		t.Fatal(err)
	}
	fsys["migrations/0003_y.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE y (a INTEGER)")}
	if err := migrateFS(ctx, s, fsys); err != nil {
		t.Fatal(err)
	}
	// raw: Open would refuse it, it has 0002_x that the embedded files do not know
	copy3, err := sql.Open("sqlite3", filepath.Join(dir, "backups", "pre-0003_y.db"))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	copy3.QueryRow("SELECT count(*) FROM workspaces").Scan(&n)
	copy3.Close()
	if _, err := os.Stat(copyPath); n != 2 || !os.IsNotExist(err) {
		t.Fatalf("copy has %d workspaces, old copy: %v", n, err)
	}
}
