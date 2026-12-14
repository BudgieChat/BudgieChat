package sqlite

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// 0028 drops encrypted dm messages, their keys and every key pair; plain
// messages, accounts and channels stay, files go back to the cleanup. Epoch
// tables come instead of message_keys.
func TestXWingMigration(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, err := s.Workspaces().Create(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		// back to the schema before 0028, then 0029 runs too
		"ALTER TABLE user_keys DROP COLUMN recovery_locked",
		"ALTER TABLE users ADD COLUMN pins TEXT",
		`CREATE TABLE key_requests (channel_id INTEGER NOT NULL, user_id INTEGER NOT NULL, kid INTEGER NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT 0, closed_at TIMESTAMP, dismissed TEXT NOT NULL DEFAULT '[]',
			PRIMARY KEY (channel_id, user_id)) WITHOUT ROWID`,
		`CREATE TABLE message_keys (message_id INTEGER NOT NULL, user_id INTEGER NOT NULL, kid INTEGER NOT NULL,
			given_by INTEGER NOT NULL, enc TEXT NOT NULL, PRIMARY KEY (message_id, user_id, kid, given_by)) WITHOUT ROWID`,
		"CREATE INDEX message_keys_user_idx ON message_keys (user_id, message_id)",
		"INSERT INTO users (id, workspace_id, email, display_name, password_hash, role) VALUES (1, ?1, 'a@x.co', 'A', 'v1$s$h', 'admin'), (2, ?1, 'b@x.co', 'B', 'v1$s$h', 'member')",
		"INSERT INTO channels (id, workspace_id, kind, name, dm_key, created_by) VALUES (1, ?1, 'public', 'general', NULL, 1), (2, ?1, 'dm', NULL, '1:2', 1)",
		"UPDATE channels SET encrypted = 1 WHERE id = 2",
		// 10 plain channel message; 20 encrypted root with encrypted reply 21; 22 plain root
		// with plain reply 23 and encrypted reply 24
		`INSERT INTO messages (id, workspace_id, channel_id, user_id, parent_id, seq, client_id, body, e2e) VALUES
			(10, ?1, 1, 1, NULL, 1, randomblob(16), 'hello', NULL),
			(20, ?1, 2, 1, NULL, 1, randomblob(16), '', '{}'),
			(21, ?1, 2, 2, 20, NULL, randomblob(16), '', '{}'),
			(22, ?1, 2, 1, NULL, 2, randomblob(16), 'before', NULL),
			(23, ?1, 2, 2, 22, NULL, randomblob(16), 'plain reply', NULL),
			(24, ?1, 2, 1, 22, NULL, randomblob(16), '', '{}')`,
		"INSERT INTO threads (root_id, channel_id, reply_count, last_reply_id, last_reply_at) VALUES (20, 2, 1, 21, 5), (22, 2, 2, 24, 5)",
		"INSERT INTO thread_follows (root_id, user_id, last_read_id, unread) VALUES (22, 2, 23, 1)",
		`INSERT INTO files (id, workspace_id, uploader_id, message_id, kind, state, name, mime, size, storage_key) VALUES
			(1, ?1, 1, 20, 'attachment', 'ready', 'a.bin', 'application/octet-stream', 3, 'k1'),
			(2, ?1, 1, 10, 'attachment', 'ready', 'b.png', 'image/png', 3, 'k2')`,
		"INSERT INTO reactions (message_id, user_id, emoji) VALUES (20, 2, '👍'), (10, 2, '👍')",
		"INSERT INTO user_keys (id, user_id, box, sign, locked) VALUES (1, 1, 'b', 's', 'l'), (2, 2, 'b', 's', 'l')",
		"INSERT INTO message_keys (message_id, user_id, kid, given_by, enc) VALUES (20, 1, 1, 1, 'e'), (20, 2, 2, 1, 'e')",
		"INSERT INTO key_requests (channel_id, user_id, kid) VALUES (2, 2, 2)",
		"INSERT INTO sessions (user_id, token_hash, platform) VALUES (1, x'01', 'web')",
		"INSERT INTO changes (workspace_id, rev, channel_id, message_id) VALUES (?1, 1, 2, 20)",
		"UPDATE users SET pins = 'sealed'",
		"DELETE FROM schema_migrations WHERE version IN ('0028_xwing_keys', '0029_e2ee_v2')",
	} {
		var args []any
		if strings.Contains(q, "?1") {
			args = append(args, ws)
		}
		if _, err := s.DB().ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := migrateFS(ctx, s, migrations, nil); err != nil {
		t.Fatal(err)
	}

	one := func(q string) (n int64) {
		t.Helper()
		if err := s.DB().QueryRowContext(ctx, q).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}
	for q, want := range map[string]int64{
		"SELECT count(*) FROM messages WHERE deleted_at IS NULL AND id IN (10, 22, 23)":     3,
		"SELECT count(*) FROM messages WHERE deleted_at IS NOT NULL AND id IN (20, 21, 24)": 3,
		"SELECT count(*) FROM messages WHERE e2e IS NOT NULL":                               0,
		"SELECT count(*) FROM files WHERE message_id IS NULL":                               1,
		"SELECT message_id FROM files WHERE id = 2":                                         10,
		"SELECT count(*) FROM reactions":                                                    1,
		"SELECT count(*) FROM threads WHERE root_id = 20":                                   0,
		"SELECT reply_count FROM threads WHERE root_id = 22":                                1,
		"SELECT last_reply_id FROM threads WHERE root_id = 22":                              23,
		"SELECT unread FROM thread_follows WHERE root_id = 22":                              0,
		"SELECT count(*) FROM user_keys":                                                    0,
		"SELECT count(*) FROM sqlite_master WHERE name LIKE 'message_keys%'":                0,
		// 0029 takes away what 0028 made
		"SELECT count(*) FROM sqlite_master WHERE name IN ('epochs', 'epoch_keys', 'key_requests')": 0,
		"SELECT count(*) FROM pragma_table_info('messages') WHERE name = 'epoch_id'":                0,
		"SELECT count(*) FROM pragma_table_info('users') WHERE name = 'pins'":                       0,
		"SELECT count(*) FROM pragma_table_info('user_keys') WHERE name = 'recovery_locked'":        1,
		"SELECT count(*) FROM sessions":                               0,
		"SELECT count(*) FROM changes":                                0,
		"SELECT count(*) FROM users WHERE password_hash = ''":         2,
		"SELECT encrypted FROM channels WHERE id = 2":                 1,
		"SELECT count(*) FROM sqlite_temp_master WHERE name = 'gone'": 0,
	} {
		if got := one(q); got != want {
			t.Errorf("%s: %d, want %d", q, got, want)
		}
	}
}
