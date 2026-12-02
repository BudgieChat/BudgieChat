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

	"github.com/budgiechat/budgiechat/model"
)

func TestMigratePro(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budgie.db")
	pro := fstest.MapFS{"0001_x.sql": {Data: []byte("CREATE TABLE pro_x (message_id INTEGER REFERENCES messages)")}}
	s, err := OpenPro(ctx, path, pro)
	if err != nil {
		t.Fatal(err)
	}
	var applied int
	s.DB().QueryRow("SELECT count(*) FROM schema_migrations WHERE version = 'pro_0001_x'").Scan(&applied)
	s.Close()
	if applied != 1 {
		t.Fatal("pro migration not applied")
	}

	// the open build leaves pro tables alone, so it opens the database
	if s, err = Open(ctx, path); err != nil {
		t.Fatalf("open build: %v", err)
	}
	s.Close()
	// an older Pro build must not
	if _, err := OpenPro(ctx, path, fstest.MapFS{}); err == nil || !strings.Contains(err.Error(), "pro_0001_x") {
		t.Fatalf("older pro build: %v", err)
	}
}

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
	fsys := fstest.MapFS{"migrations/9001_x.sql": {Data: []byte("CREATE TABLE x (a INTEGER)")}}
	real, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, f := range real {
		body, _ := fs.ReadFile(migrations, f)
		fsys[f] = &fstest.MapFile{Data: body}
	}
	if err := migrateFS(ctx, s, fsys, nil); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(dir, "backups", "pre-9001_x.db")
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
	if err := migrateFS(ctx, s, migrations, nil); err == nil || !strings.Contains(err.Error(), "9001_x") {
		t.Fatalf("unknown migration: %v", err)
	}

	// a broken migration leaves nothing behind
	fsys["migrations/9002_y.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE y (a INTEGER); NOT SQL")}
	if err := migrateFS(ctx, s, fsys, nil); err == nil {
		t.Fatal("bad migration applied")
	}
	var y, applied int
	s.DB().QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'y'").Scan(&y)
	s.DB().QueryRow("SELECT count(*) FROM schema_migrations WHERE version = '9002_y'").Scan(&applied)
	if y != 0 || applied != 0 {
		t.Fatalf("after a failed migration: table %d, row %d", y, applied)
	}

	// fixed and tried again after more writes: the copy is taken again, with
	// them, and the copy of the upgrade before goes
	if _, err := s.Workspaces().Create(ctx, "after the failure"); err != nil {
		t.Fatal(err)
	}
	fsys["migrations/9002_y.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE y (a INTEGER)")}
	if err := migrateFS(ctx, s, fsys, nil); err != nil {
		t.Fatal(err)
	}
	// raw: Open would refuse it, it has 9001_x that the embedded files do not know
	copy3, err := sql.Open("sqlite3", filepath.Join(dir, "backups", "pre-9002_y.db"))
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

// a database at 0001 with data: 0002 marks the follows that have replies past
// their read cursor, 0003 indexes the old messages again, 0005 turns automerge on,
// 0006 gives the old workspaces each their own uid, 0010 a relay secret and the
// uid that belongs to it, 0012 a secret and no password hashes
func TestMigrateData(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budgie.db")
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	initSQL, _ := fs.ReadFile(migrations, "migrations/0001_init.sql")
	// foreign keys off: only the rows the migration reads
	for _, q := range []string{"PRAGMA foreign_keys = off", string(initSQL),
		"CREATE TABLE schema_migrations (version TEXT PRIMARY KEY, applied_at TIMESTAMP NOT NULL DEFAULT 0)",
		"INSERT INTO schema_migrations (version) VALUES ('0001_init')",
		"INSERT INTO threads (root_id, channel_id, last_reply_id, last_reply_at) VALUES (1, 1, 10, 0)",
		"INSERT INTO thread_follows (root_id, user_id, last_read_id) VALUES (1, 1, 10), (1, 2, 5), (1, 3, 0)",
		"INSERT INTO messages (id, workspace_id, channel_id, user_id, seq, client_id, body) VALUES (1, 1, 1, 1, 1, x'00', 'toplantı sonrası')",
		"INSERT INTO workspaces (id, name) VALUES (1, 'a'), (2, 'b')",
		"INSERT INTO users (id, workspace_id, email, display_name, password_hash, role) VALUES (1, 1, 'a@x.co', 'A', '$2a$10$old', 'admin')",
	} {
		if _, err := raw.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := query(ctx, s.DB(), scanInt, "SELECT user_id FROM thread_follows WHERE unread ORDER BY user_id")
	if err != nil || len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Fatalf("unread follows: %v %v", got, err)
	}
	var auto string
	s.DB().QueryRow("SELECT v FROM messages_fts_config WHERE k = 'automerge'").Scan(&auto)
	if auto != "4" {
		t.Fatalf("automerge is %q", auto)
	}
	ids, err := query(ctx, s.DB(), scanInt, `SELECT rowid FROM messages_fts WHERE messages_fts MATCH '"sonra"*'`)
	if err != nil || len(ids) != 1 {
		t.Fatalf("search after the rebuild: %v %v", ids, err)
	}
	var uids, distinct int
	s.DB().QueryRow("SELECT count(*), count(DISTINCT uid) FROM workspaces WHERE length(uid) = 32").Scan(&uids, &distinct)
	if uids != 2 || distinct != 2 {
		t.Fatalf("workspace uids: %d, distinct %d", uids, distinct)
	}
	rows, err := query(ctx, s.DB(), func(r *sql.Rows) (model.Workspace, error) {
		var w model.Workspace
		return w, r.Scan(&w.UID, &w.RelaySecret)
	}, "SELECT uid, relay_secret FROM workspaces")
	for _, w := range rows {
		if len(w.RelaySecret) != 64 || w.UID != model.RelayUID(w.RelaySecret) {
			t.Fatalf("relay secret %q, uid %q", w.RelaySecret, w.UID)
		}
	}
	if err != nil || len(rows) != 2 || rows[0].RelaySecret == rows[1].RelaySecret {
		t.Fatalf("relay secrets: %v %v", rows, err)
	}
	// old bcrypt hashes cannot check an auth_key: everyone needs a reset link
	var secrets, hashes int
	s.DB().QueryRow("SELECT count(DISTINCT secret) FROM workspaces WHERE length(secret) = 64").Scan(&secrets)
	s.DB().QueryRow("SELECT count(*) FROM users WHERE password_hash <> ''").Scan(&hashes)
	if secrets != 2 || hashes != 0 {
		t.Fatalf("workspace secrets %d, hashes left %d", secrets, hashes)
	}
}

// SQLite's 12 step rebuild of users keeps the sessions that cascade from it; a
// migration that leaves a broken reference is rolled back; keys are on after.
func TestMigrateRebuild(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, _ := s.Workspaces().Create(ctx, "w")
	u, err := s.Users().Create(ctx, ws, "a@x.co", "A", "", "x", "admin")
	if err == nil {
		err = s.Sessions().Create(ctx, u.ID, []byte("t"), "macos", "mac")
	}
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{}
	real, _ := fs.Glob(migrations, "migrations/*.sql")
	for _, f := range real {
		body, _ := fs.ReadFile(migrations, f)
		fsys[f] = &fstest.MapFile{Data: body}
	}
	fsys["migrations/9101_guest.sql"] = &fstest.MapFile{Data: []byte(`
		CREATE TABLE users_new (
			id INTEGER PRIMARY KEY,
			workspace_id INTEGER NOT NULL REFERENCES workspaces,
			email TEXT NOT NULL,
			display_name TEXT NOT NULL,
			password_hash TEXT NOT NULL,
			role TEXT NOT NULL CHECK (role IN ('admin', 'member', 'guest')),
			avatar_file_id INTEGER REFERENCES files ON DELETE SET NULL,
			dnd_until TIMESTAMP,
			deactivated_at TIMESTAMP,
			created_at TIMESTAMP NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
			reset_hash BLOB,
			reset_until TIMESTAMP,
			reset_by INTEGER REFERENCES users,
			pins TEXT,
			bot BOOLEAN NOT NULL DEFAULT 0,
			dnd_since TIMESTAMP,
			nick TEXT,
			title TEXT,
			dnd_mode TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO users_new SELECT * FROM users;
		DROP TABLE users;
		ALTER TABLE users_new RENAME TO users;
		CREATE UNIQUE INDEX users_email_key ON users (workspace_id, lower(email));
		CREATE INDEX users_avatar_file_id_idx ON users (avatar_file_id) WHERE avatar_file_id IS NOT NULL;
		CREATE UNIQUE INDEX users_bot_key ON users (workspace_id) WHERE bot;
		CREATE UNIQUE INDEX users_nick_key ON users (workspace_id, lower(nick)) WHERE nick IS NOT NULL;`)}
	if err := migrateFS(ctx, s, fsys, nil); err != nil {
		t.Fatal(err)
	}
	var sessions int
	s.DB().QueryRow("SELECT count(*) FROM sessions").Scan(&sessions)
	if sessions != 1 {
		t.Fatalf("sessions after the rebuild: %d", sessions)
	}

	fsys["migrations/9102_broken.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE y (a INTEGER); DELETE FROM users")}
	if err := migrateFS(ctx, s, fsys, nil); err == nil || !strings.Contains(err.Error(), "9102") {
		t.Fatalf("broken migration: %v", err)
	}
	var users, y int
	s.DB().QueryRow("SELECT count(*) FROM users").Scan(&users)
	s.DB().QueryRow("SELECT count(*) FROM sqlite_schema WHERE name = 'y'").Scan(&y)
	if users != 1 || y != 0 {
		t.Fatalf("not rolled back: users %d, table y %d", users, y)
	}
	var on int
	s.DB().QueryRow("PRAGMA foreign_keys").Scan(&on)
	if on != 1 {
		t.Fatal("foreign keys left off")
	}
}

func TestWritesRows(t *testing.T) {
	for body, want := range map[string]bool{
		"CREATE INDEX a ON b (c);":                            false,
		"ALTER TABLE a ADD COLUMN b TEXT NOT NULL DEFAULT ''": false,
		"update a set b = 1":                                  true,
		"INSERT INTO a SELECT * FROM b; DROP TABLE b":         true,
	} {
		if got := writesRows(body); got != want {
			t.Errorf("writesRows(%q) = %v", body, got)
		}
	}
}
