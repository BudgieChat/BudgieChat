package sqlite_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

// Threads quiet for 30 days leave the badge and thread_mention_count. The store
// API cannot age a thread, so this one sets last_reply_at by hand; the rest of
// the badge is in storetest.
func TestBadgeLeavesOldThreads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	u, err := db.Users().Create(ctx, ws, "bob@x.co", "Bob", "", "x", "member")
	if err != nil {
		t.Fatal(err)
	}
	bob := u.ID
	ch, err := db.Channels().Create(ctx, ws, "public", "general", ada)
	if err == nil {
		err = db.Channels().AddMember(ctx, ch, bob, "all")
	}
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	clientID := func() string { n++; return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }
	thread := func(lastReply time.Time) {
		t.Helper()
		root, err := db.Messages().InsertTop(ctx, ws, ch, ada, clientID(), "root")
		if err != nil {
			t.Fatal(err)
		}
		reply, err := db.Messages().InsertReply(ctx, ws, ch, root.ID, ada, clientID(), "r")
		if err == nil {
			err = db.Messages().AddMentions(ctx, reply, []int64{bob}, false)
		}
		if err == nil {
			err = db.Messages().Follow(ctx, root.ID, reply.ID, nil)
		}
		if err == nil {
			err = db.Messages().BumpThread(ctx, reply)
		}
		if err != nil {
			t.Fatal(err)
		}
		db.DB().Exec("UPDATE threads SET last_reply_at = ? WHERE root_id = ?", lastReply, root.ID)
	}
	thread(time.Now())
	thread(time.Now().Add(-40 * 24 * time.Hour))
	if got, err := db.Notify().Badge(ctx, bob); err != nil || got != 1 {
		t.Fatalf("badge %d, want the recent thread only: %v", got, err)
	}
	if c, err := db.Channels().Get(ctx, bob, ch); err != nil || c.ThreadMentions != 1 {
		t.Fatalf("thread_mention_count %d, want the recent thread only: %v", c.ThreadMentions, err)
	}
}
