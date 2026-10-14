package sqlite_test

import (
	"context"
	"testing"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

func TestBadge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	u, err := db.Users().Create(ctx, ws, "bob@x.co", "Bob", "x", "member")
	if err != nil {
		t.Fatal(err)
	}
	bob := u.ID
	channel := func(kind string, lastSeq, read int64, muted bool) int64 {
		var id int64
		name := any(nil)
		key := any(nil)
		if kind == "dm" {
			key = "k" + string(rune('a'+lastSeq))
		} else {
			name = kind + string(rune('a'+lastSeq))
		}
		err := db.DB().QueryRow(`INSERT INTO channels (workspace_id, kind, name, dm_key, created_by, last_seq)
			VALUES (?, ?, ?, ?, ?, ?) RETURNING id`, ws, kind, name, key, ada, lastSeq).Scan(&id)
		if err == nil {
			_, err = db.DB().Exec(`INSERT INTO channel_members (channel_id, user_id, last_read_seq, notify_level, muted)
				VALUES (?, ?, ?, 'all', ?)`, id, bob, read, muted)
		}
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	mention := func(ch, seq, root int64) {
		var s, r any
		if root == 0 {
			s = seq
		} else {
			r = root
		}
		var id int64
		err := db.DB().QueryRow(`INSERT INTO messages (workspace_id, channel_id, user_id, seq, parent_id, client_id, body)
			VALUES (?, ?, ?, ?, ?, randomblob(16), 'x') RETURNING id`, ws, ch, ada, s, r).Scan(&id)
		if err == nil {
			_, err = db.DB().Exec("INSERT INTO mentions (message_id, user_id, channel_id, seq, root_id) VALUES (?, ?, ?, ?, ?)", id, bob, ch, s, r)
		}
		if err != nil {
			t.Fatal(err)
		}
	}

	channel("dm", 5, 2, false) // 3 unread dm messages
	channel("dm", 9, 1, true)  // muted: not counted
	general := channel("public", 4, 1, false)
	mention(general, 3, 0) // unread mention
	mention(general, 1, 0) // already read
	quiet := channel("public", 7, 0, true)
	mention(quiet, 2, 0) // muted channel

	var root int64
	db.DB().QueryRow(`INSERT INTO messages (workspace_id, channel_id, user_id, seq, client_id, body)
		VALUES (?, ?, ?, 5, randomblob(16), 'root') RETURNING id`, ws, general, ada).Scan(&root)
	db.DB().Exec("INSERT INTO thread_follows (root_id, user_id, last_read_id) VALUES (?, ?, 0)", root, bob)
	mention(general, 0, root) // unread mention in a followed thread

	got, err := db.Notify().Badge(ctx, bob)
	if err != nil || got != 5 {
		t.Fatalf("badge %d, want 3 dm + 1 mention + 1 thread mention: %v", got, err)
	}
	if got, _ := db.Notify().Badge(ctx, ada); got != 0 {
		t.Fatalf("ada's badge: %d", got)
	}
}
