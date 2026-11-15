package message

import (
	"context"
	"fmt"
	"testing"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// member adds a user to the workspace and to the channel.
func member(t *testing.T, db *sqlite.Store, s auth.Session, channelID int64, email string) auth.Session {
	t.Helper()
	ctx := context.Background()
	u, err := db.Users().Create(ctx, s.WorkspaceID, email, "U", "", "x", "member")
	if err == nil {
		err = db.Channels().AddMember(ctx, channelID, u.ID, "mentions")
	}
	if err != nil {
		t.Fatal(err)
	}
	return auth.Session{UserID: u.ID, WorkspaceID: s.WorkspaceID, Role: "member"}
}

func TestThread(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, admin, channels := fixture(t, 2)
	ch := channels[0]
	bob := member(t, db, admin, ch, "bob@x.co")
	carol := member(t, db, admin, ch, "carol@x.co")

	root, _, _, err := h.send(ctx, admin, ch, 0, uuid(), "lunch?", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	// counts every update of the root row; writes all go through this one connection
	for _, q := range []string{"CREATE TEMP TABLE root_updates (n INTEGER)",
		fmt.Sprintf(`CREATE TEMP TRIGGER root_touched AFTER UPDATE ON messages WHEN old.id = %d
			BEGIN INSERT INTO root_updates VALUES (1); END`, root.ID)} {
		if _, err := db.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	rootUpdates := func() (n int64) {
		if err := db.DB().QueryRow("SELECT count(*) FROM root_updates").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	reply, _, _, err := h.send(ctx, bob, ch, root.ID, uuid(), "yes", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Seq != nil || *reply.ParentID != root.ID {
		t.Fatalf("reply: %+v", reply)
	}
	reply2, _, _, err := h.send(ctx, bob, ch, root.ID, uuid(), fmt.Sprintf("<@%d> too?", carol.UserID), nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}

	// the channel and the root row do not change
	var lastSeq int64
	db.DB().QueryRow("SELECT last_seq FROM channels WHERE id = ?", ch).Scan(&lastSeq)
	if n := rootUpdates(); lastSeq != 1 || n != 0 {
		t.Fatalf("last_seq %d, root row updated %d times", lastSeq, n)
	}
	db.DB().Exec("UPDATE messages SET body = body WHERE id = ?", root.ID)
	if rootUpdates() != 1 {
		t.Fatal("the update counter does not count")
	}

	// the thread row has the count; followers see unread replies
	got, err := db.Messages().Get(ctx, root.ID)
	if err != nil || got.ReplyCount != 2 || got.LastReplyAt == nil {
		t.Fatalf("root: %+v %v", got, err)
	}
	unread := map[int64]bool{}
	rows, _ := db.DB().Query(`SELECT f.user_id, t.last_reply_id > f.last_read_id FROM thread_follows f
		JOIN threads t ON t.root_id = f.root_id WHERE f.root_id = ?`, root.ID)
	var uid int64
	var u bool
	for rows.Next() {
		rows.Scan(&uid, &u)
		unread[uid] = u
	}
	if rows.Err() != nil || len(unread) != 3 || !unread[admin.UserID] || unread[bob.UserID] || !unread[carol.UserID] {
		t.Fatalf("follows (user: unread): %v %v", unread, rows.Err())
	}
	var n int
	db.DB().QueryRow("SELECT count(*) FROM changes WHERE message_id = ?", root.ID).Scan(&n)
	if n != 3 {
		t.Fatalf("root changes: %d, want 1 for itself and 2 for replies", n)
	}

	list, err := db.Messages().Replies(ctx, root.ID, reply.ID, 10)
	if err != nil || len(list) != 1 || list[0].ID != reply2.ID {
		t.Fatalf("replies after the first: %v %v", list, err)
	}

	// no replies to replies, to other channels or to unknown messages
	other, _, _, _ := h.send(ctx, admin, channels[1], 0, uuid(), "elsewhere", nil, nil, false, false)
	for _, parent := range []int64{reply.ID, other.ID, 999999} {
		if _, _, _, err := h.send(ctx, bob, ch, parent, uuid(), "x", nil, nil, false, false); err != errBadParent {
			t.Fatalf("parent %d: %v", parent, err)
		}
	}
}
