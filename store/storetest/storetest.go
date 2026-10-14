// Package storetest checks a store.Store against the rules the server relies
// on: gapless seqs, revs in commit order, single-use invites, quota at the edge...
// Every implementation runs it from its own tests:
//
//	storetest.Run(t, func(t *testing.T) store.Store { return openFresh(t) })
package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Run runs every check, each on a fresh empty store from open.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	tests := map[string]func(*testing.T, store.Store){
		"Tx":       testTx,
		"Users":    testUsers,
		"Invites":  testInvites,
		"Channels": testChannels,
		"Messages": testMessages,
		"Changes":  testChanges,
		"Reads":    testReads,
		"Files":    testFiles,
		"Jobs":     testJobs,
		"Threads":  testThreads,
		"Sessions": testSessions,
		"Settings": testSettings,
		"Drops":    testDrops,
	}
	for name, f := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, open(t))
		})
	}
}

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// seed makes a workspace with an admin in a public channel.
func seed(t *testing.T, st store.Store) (ws, admin, ch int64) {
	t.Helper()
	ws, err := st.Workspaces().Create(ctx, "w")
	must(t, err)
	u, err := st.Users().Create(ctx, ws, "admin@x.co", "Admin", "x", "admin")
	must(t, err)
	ch, err = st.Channels().Create(ctx, ws, "public", "general", u.ID)
	must(t, err)
	must(t, st.Channels().AddMember(ctx, ch, u.ID, "all"))
	return ws, u.ID, ch
}

func user(t *testing.T, st store.Store, ws int64, email string) int64 {
	t.Helper()
	u, err := st.Users().Create(ctx, ws, email, "U", "x", "member")
	must(t, err)
	return u.ID
}

var n sync.Mutex
var next int

func clientID() string {
	n.Lock()
	defer n.Unlock()
	next++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", next)
}

func testTx(t *testing.T, st store.Store) {
	boom := errors.New("boom")
	err := st.Tx(ctx, func(tx store.Store) error {
		if _, err := tx.Workspaces().Create(ctx, "gone"); err != nil {
			return err
		}
		return boom
	})
	if any, _ := st.Workspaces().Any(ctx); !errors.Is(err, boom) || any {
		t.Fatalf("rollback: %v, workspace left %v", err, any)
	}
	// a Tx inside a Tx is the same transaction
	err = st.Tx(ctx, func(tx store.Store) error {
		return tx.Tx(ctx, func(tx store.Store) error {
			_, err := tx.Workspaces().Create(ctx, "kept")
			return err
		})
	})
	if ids, _ := st.Workspaces().IDs(ctx); err != nil || len(ids) != 1 {
		t.Fatalf("nested: %v, workspaces %v", err, ids)
	}
}

func testUsers(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	if _, err := st.Users().Create(ctx, ws, "ADMIN@x.co", "A", "x", "member"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("same email in other case: %v", err)
	}
	l, err := st.Users().Login(ctx, "Admin@X.co")
	if err != nil || l.ID != admin || l.Deactivated {
		t.Fatalf("login: %+v %v", l, err)
	}
	if _, err := st.Users().Login(ctx, "nobody@x.co"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown email: %v", err)
	}
	bob := user(t, st, ws, "bob@x.co")
	if err := st.Users().Deactivate(ctx, ws+1, bob); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other workspace: %v", err)
	}
	must(t, st.Users().Deactivate(ctx, ws, bob))
	if n, _ := st.Users().CountActive(ctx, ws, []int64{admin, bob, 999}); n != 1 {
		t.Fatalf("active: %d", n)
	}
	if id, deactivated, err := st.Users().ByEmail(ctx, ws, "BOB@x.co"); err != nil || id != bob || !deactivated {
		t.Fatalf("by email: %d %v %v", id, deactivated, err)
	}
	// deactivated people stay in the list, so old messages keep their names
	if list, _ := st.Users().List(ctx, ws); len(list) != 2 || list[0].ID != admin || !list[1].Deactivated {
		t.Fatalf("list: %+v", list)
	}
	if _, err := st.Users().Get(ctx, 999); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("get unknown: %v", err)
	}
	u, err := st.Users().Reactivate(ctx, bob, "Bob 2", "h", "admin")
	if err != nil || u.Deactivated || u.DisplayName != "Bob 2" || u.Role != "admin" {
		t.Fatalf("reactivate: %+v %v", u, err)
	}

	must(t, st.Users().SetPassword(ctx, ws, admin, "new hash"))
	if err := st.Users().SetPassword(ctx, ws+1, admin, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("password in other workspace: %v", err)
	}
	if l, _ := st.Users().Login(ctx, "admin@x.co"); string(l.PasswordHash) != "new hash" {
		t.Fatalf("hash %q", l.PasswordHash)
	}

	// name and dnd change only when asked; a nil dnd with setDND ends it
	name, until := "Ada", time.Now().Add(time.Hour).Truncate(time.Millisecond)
	must(t, st.Users().Update(ctx, admin, &name, true, &until))
	must(t, st.Users().Update(ctx, admin, nil, false, nil))
	if got, _ := st.Users().Get(ctx, admin); got.DisplayName != "Ada" || got.DNDUntil == nil || !got.DNDUntil.Equal(until) {
		t.Fatalf("update: %+v", got)
	}
	must(t, st.Users().Update(ctx, admin, nil, true, nil))
	if got, _ := st.Users().Get(ctx, admin); got.DNDUntil != nil {
		t.Fatalf("dnd not ended: %v", got.DNDUntil)
	}
	if names, _ := st.Users().Names(ctx, []int64{admin, bob}); names[admin] != "Ada" || names[bob] != "Bob 2" {
		t.Fatalf("names %v", names)
	}

	file, err := st.Files().Reserve(ctx, ws, admin, "avatar", "avatar", "image/png", 10, 0)
	must(t, err)
	must(t, st.Users().SetAvatar(ctx, admin, &file))
	if id, _ := st.Users().AvatarID(ctx, admin); id == nil || *id != file {
		t.Fatalf("avatar id %v", id)
	}
	if got, _ := st.Users().Get(ctx, admin); got.AvatarURL == nil || *got.AvatarURL != fmt.Sprintf("/api/files/%d", file) {
		t.Fatalf("avatar url %v", got.AvatarURL)
	}
}

func testInvites(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	now := time.Now()
	must(t, st.Invites().Create(ctx, ws, []byte("live"), "member", nil, admin, now.Add(time.Hour)))
	must(t, st.Invites().Create(ctx, ws, []byte("old"), "member", nil, admin, now.Add(-time.Second)))

	// accepts at the same time: one gets it
	var wg sync.WaitGroup
	var won int
	var mu sync.Mutex
	for range 5 {
		wg.Go(func() {
			err := st.Tx(ctx, func(tx store.Store) error {
				_, err := tx.Invites().Use(ctx, []byte("live"), now)
				return err
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				won++
			case !errors.Is(err, store.ErrNotFound):
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("used %d times", won)
	}
	if _, err := st.Invites().Use(ctx, []byte("old"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
}

func testChannels(t *testing.T, st store.Store) {
	ws, admin, general := seed(t, st)
	if _, err := st.Channels().Create(ctx, ws, "private", "GENERAL", admin); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("name in other case: %v", err)
	}
	priv, err := st.Channels().Create(ctx, ws, "private", "secret", admin)
	must(t, err)
	must(t, st.Channels().AddMember(ctx, priv, admin, "all"))
	bob := user(t, st, ws, "bob@x.co")

	// a member who joins late starts with nothing unread
	_, err = st.Messages().InsertTop(ctx, ws, general, admin, clientID(), "before bob")
	must(t, err)
	must(t, st.Channels().AddMember(ctx, general, bob, "mentions"))
	must(t, st.Channels().AddMember(ctx, general, bob, "all")) // twice is fine, and changes nothing
	c, err := st.Channels().Get(ctx, bob, general)
	if err != nil || c.LastReadSeq != c.LastSeq || c.NotifyLevel != "mentions" {
		t.Fatalf("joined: %+v %v", c, err)
	}
	if _, err := st.Channels().Get(ctx, bob, priv); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}

	for _, tt := range []struct {
		ch, user, ws    int64
		canRead, canWrt bool
	}{
		{general, bob, ws, true, true},
		{priv, bob, ws, false, false},
		{priv, admin, ws, true, true},
		{general, admin, ws + 1, false, false},
	} {
		r, err1 := st.Channels().CanRead(ctx, tt.ws, tt.ch, tt.user)
		w, err2 := st.Channels().CanWrite(ctx, tt.ws, tt.ch, tt.user)
		if errors.Join(err1, err2) != nil || r != tt.canRead || w != tt.canWrt {
			t.Errorf("channel %d user %d ws %d: read %v write %v", tt.ch, tt.user, tt.ws, r, w)
		}
	}

	// the same group opened at the same time is one dm
	ids := make(chan int64, 5)
	created := make(chan bool, 5)
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			id, c, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d", admin, bob), admin, []int64{admin, bob})
			if err != nil {
				t.Error(err)
			}
			ids <- id
			created <- c
		})
	}
	wg.Wait()
	close(ids)
	close(created)
	var all []int64
	for id := range ids {
		all = append(all, id)
	}
	news := 0
	for c := range created {
		if c {
			news++
		}
	}
	if len(slices.Compact(all)) != 1 || news != 1 {
		t.Fatalf("dm ids %v, created %d times", all, news)
	}
	members, _ := st.Channels().MemberIDs(ctx, all[0])
	slices.Sort(members)
	if !slices.Equal(members, []int64{admin, bob}) {
		t.Fatalf("dm members %v", members)
	}

	// public channels by name in any case, with the user's membership
	alpha, err := st.Channels().Create(ctx, ws, "public", "Alpha", admin)
	must(t, err)
	pub, err := st.Channels().Public(ctx, ws, bob)
	if err != nil || len(pub) != 2 || pub[0].ID != alpha || pub[0].Joined || pub[1].ID != general || !pub[1].Joined {
		t.Fatalf("public: %+v %v", pub, err)
	}
	a, err := st.Channels().Access(ctx, ws, priv, bob)
	if err != nil || a.Kind != "private" || a.Member || a.CreatedBy != admin {
		t.Fatalf("access: %+v %v", a, err)
	}
	if _, err := st.Channels().Access(ctx, ws+1, general, bob); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("access from other workspace: %v", err)
	}

	level, muted := "none", true
	must(t, st.Channels().SetPrefs(ctx, general, bob, &level, &muted))
	if c, _ := st.Channels().Get(ctx, bob, general); c.NotifyLevel != "none" || !c.Muted {
		t.Fatalf("prefs: %+v", c)
	}
	if err := st.Channels().SetPrefs(ctx, priv, bob, &level, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("prefs of a non member: %v", err)
	}
	must(t, st.Channels().RemoveMember(ctx, general, bob))
	if _, err := st.Channels().Get(ctx, bob, general); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("after leaving: %v", err)
	}
	must(t, st.Channels().JoinGeneral(ctx, ws, bob))
	if _, err := st.Channels().Get(ctx, bob, general); err != nil {
		t.Fatalf("join general: %v", err)
	}
	if list, _ := st.Channels().List(ctx, bob); len(list) != 2 || list[0].ID != general || list[1].Kind != "dm" || len(list[1].MemberIDs) != 2 {
		t.Fatalf("bob's list: %+v", list)
	}

	// a new workspace gets #general with its admin in it
	ws2, err := st.Workspaces().Create(ctx, "w2")
	must(t, err)
	admin2 := user(t, st, ws2, "admin@x.co")
	must(t, st.Channels().CreateGeneral(ctx, ws2, admin2))
	if list, _ := st.Channels().List(ctx, admin2); len(list) != 1 || list[0].Name == nil || *list[0].Name != "general" {
		t.Fatalf("new workspace: %+v", list)
	}
}

func testMessages(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	other, err := st.Channels().Create(ctx, ws, "public", "other", admin)
	must(t, err)

	// sends at the same time, each in its own transaction: seqs have no gaps
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			err := st.Tx(ctx, func(tx store.Store) error {
				_, err := tx.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "hi")
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	page, err := st.Messages().Page(ctx, ch, 1<<62, 100)
	must(t, err)
	var seqs []int64
	for _, m := range page {
		seqs = append(seqs, *m.Seq)
	}
	if len(seqs) != 20 || seqs[0] != 20 || seqs[19] != 1 {
		t.Fatalf("seqs newest first: %v", seqs)
	}
	for i := range seqs[1:] {
		if seqs[i] != seqs[i+1]+1 {
			t.Fatalf("gap: %v", seqs)
		}
	}

	id := clientID()
	m, err := st.Messages().InsertTop(ctx, ws, ch, admin, id, "once")
	must(t, err)
	if _, err := st.Messages().InsertTop(ctx, ws, ch, admin, id, "twice"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("same client id: %v", err)
	}
	if got, err := st.Messages().ByClientID(ctx, admin, id); err != nil || got.ID != m.ID || got.ClientID != id {
		t.Fatalf("by client id: %+v %v", got, err)
	}
	if seq, err := st.Messages().SeqOf(ctx, m.ID, ch); err != nil || seq != 21 {
		t.Fatalf("seq of: %d %v", seq, err)
	}
	if _, err := st.Messages().SeqOf(ctx, m.ID, other); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("seq in other channel: %v", err)
	}

	// replies get no seq and count on the thread, not on the root row
	r1, err := st.Messages().InsertReply(ctx, ws, ch, m.ID, admin, clientID(), "r1")
	must(t, err)
	must(t, st.Messages().BumpThread(ctx, r1))
	r2, err := st.Messages().InsertReply(ctx, ws, ch, m.ID, admin, clientID(), "r2")
	must(t, err)
	must(t, st.Messages().BumpThread(ctx, r2))
	root, err := st.Messages().Get(ctx, m.ID)
	if err != nil || r1.Seq != nil || root.ReplyCount != 2 || root.LastReplyAt == nil || root.EditedAt != nil {
		t.Fatalf("thread: reply %+v root %+v %v", r1, root, err)
	}
	if list, _ := st.Messages().Replies(ctx, m.ID, r1.ID, 10); len(list) != 1 || list[0].ID != r2.ID {
		t.Fatalf("replies after r1: %v", list)
	}

	// edit, react, delete
	e, err := st.Messages().Edit(ctx, m.ID, "edited")
	if err != nil || e.Body != "edited" || e.EditedAt == nil {
		t.Fatalf("edit: %+v %v", e, err)
	}
	if done, _ := st.Messages().React(ctx, m.ID, admin, "👍"); !done {
		t.Fatal("react")
	}
	if done, _ := st.Messages().React(ctx, m.ID, admin, "👍"); done {
		t.Fatal("react twice changed something")
	}
	if got, _ := st.Messages().Get(ctx, m.ID); string(got.Reactions) != fmt.Sprintf(`[{"emoji":"👍","user_ids":["%d"]}]`, admin) {
		t.Fatalf("reactions %s", got.Reactions)
	}
	if done, _ := st.Messages().React(ctx, m.ID, admin, "🎉"); !done {
		t.Fatal("second emoji")
	}
	if done, _ := st.Messages().Unreact(ctx, m.ID, admin, "🎉"); !done {
		t.Fatal("unreact")
	}
	if done, _ := st.Messages().Unreact(ctx, m.ID, admin, "🎉"); done {
		t.Fatal("unreact twice changed something")
	}
	if done, _ := st.Messages().Delete(ctx, m.ID); !done {
		t.Fatal("delete")
	}
	if done, _ := st.Messages().Delete(ctx, m.ID); done {
		t.Fatal("delete twice changed something")
	}
	if _, err := st.Messages().Edit(ctx, m.ID, "again"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("edit deleted: %v", err)
	}
	if got, _ := st.Messages().Get(ctx, m.ID); !got.Deleted || got.Body != "" || string(got.Reactions) != "[]" {
		t.Fatalf("deleted: %+v", got)
	}

	// search: every word, as prefixes, newest first, only the user's channels
	for _, body := range []string{"deployed on friday", "deploy failed", "friday lunch"} {
		_, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), body)
		must(t, err)
	}
	bob := user(t, st, ws, "bob@x.co")
	found, err := st.Messages().Search(ctx, admin, []string{"Deploy", "fri"}, 1<<62, 10)
	if err != nil || len(found) != 1 || found[0].Body != "deployed on friday" {
		t.Fatalf("search: %v %v", found, err)
	}
	if found, _ := st.Messages().Search(ctx, admin, []string{"deploy"}, 1<<62, 10); len(found) != 2 || found[0].Body != "deploy failed" {
		t.Fatalf("search order: %v", found)
	}
	if found, _ := st.Messages().Search(ctx, bob, []string{"deploy"}, 1<<62, 10); len(found) != 0 {
		t.Fatalf("search outside the user's channels: %v", found)
	}
	// a one letter word is a whole word, not a prefix
	for _, body := range []string{"plan a", "apple pie"} {
		_, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), body)
		must(t, err)
	}
	if found, _ := st.Messages().Search(ctx, admin, []string{"a"}, 1<<62, 10); len(found) != 1 || found[0].Body != "plan a" {
		t.Fatalf("one letter: %v", found)
	}
}

func testChanges(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	priv, err := st.Channels().Create(ctx, ws, "private", "secret", admin)
	must(t, err)
	if old, newest, err := st.Messages().ChangeRange(ctx, ws); err != nil || old != nil || newest != nil {
		t.Fatalf("empty range: %v %v %v", old, newest, err)
	}
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))

	// writers at the same time: revs follow commit order, so they only grow
	var wg sync.WaitGroup
	revs := make(chan int64, 10)
	for range 10 {
		wg.Go(func() {
			err := st.Tx(ctx, func(tx store.Store) error {
				m, err := tx.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
				if err != nil {
					return err
				}
				rev, err := tx.Messages().RecordChange(ctx, ws, ch, m.ID)
				revs <- rev
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	close(revs)
	var got []int64
	for r := range revs {
		got = append(got, r)
	}
	slices.Sort(got)
	if len(slices.Compact(got)) != 10 {
		t.Fatalf("revs %v", got)
	}

	page, _ := st.Messages().Page(ctx, ch, 1<<62, 1)
	again, err := st.Messages().RecordChange(ctx, ws, ch, page[0].ID)
	must(t, err)
	hidden, err := st.Messages().InsertTop(ctx, ws, priv, admin, clientID(), "secret")
	must(t, err)
	_, err = st.Messages().RecordChange(ctx, ws, priv, hidden.ID)
	must(t, err)

	changes, err := st.Messages().Changes(ctx, ws, 0, bob, 100)
	must(t, err)
	if len(changes) != 10 || changes[9].Rev != again || changes[9].Message.ID != page[0].ID {
		t.Fatalf("changes: %d, last %+v", len(changes), changes[len(changes)-1])
	}
	first, _ := st.Messages().Changes(ctx, ws, 0, bob, 4)
	rest, _ := st.Messages().Changes(ctx, ws, first[3].Rev, bob, 100)
	if len(first) != 4 || len(rest) != 6 || rest[0].Rev <= first[3].Rev {
		t.Fatalf("pages of %d and %d", len(first), len(rest))
	}
	oldest, newest, _ := st.Messages().ChangeRange(ctx, ws)
	if *oldest != got[0] || *newest <= again {
		t.Fatalf("range %d %d", *oldest, *newest)
	}
	must(t, st.Messages().PruneChanges(ctx, ws, time.Now().Add(time.Minute)))
	if old, _, _ := st.Messages().ChangeRange(ctx, ws); old != nil {
		t.Fatal("prune left rows")
	}
	// revs never come back after a prune
	rev, err := st.Messages().RecordChange(ctx, ws, ch, page[0].ID)
	if err != nil || rev <= *newest {
		t.Fatalf("rev after prune: %d %v", rev, err)
	}
}

func testReads(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	var last model.Message
	for range 3 {
		var err error
		last, err = st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
		must(t, err)
	}
	job := model.Job{UserID: bob, ChannelID: ch, MessageID: last.ID, RunAt: time.Now()}
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{job}))
	must(t, st.Notify().Pushed(ctx, model.JobKey{UserID: bob, ChannelID: ch}, time.Now()))

	if cur, pushed, err := st.Messages().ReadChannel(ctx, ch, bob, 2); err != nil || cur != 2 || pushed {
		t.Fatalf("read to 2: %d %v %v", cur, pushed, err)
	}
	// never back, never past last_seq; the read that covers the job closes it
	if cur, _, _ := st.Messages().ReadChannel(ctx, ch, bob, 1); cur != 2 {
		t.Fatalf("went back to %d", cur)
	}
	if cur, pushed, err := st.Messages().ReadChannel(ctx, ch, bob, 99); err != nil || cur != 3 || !pushed {
		t.Fatalf("read past the end: %d %v %v", cur, pushed, err)
	}
	other := user(t, st, ws, "o@x.co")
	if _, _, err := st.Messages().ReadChannel(ctx, ch, other, 1); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("not a member: %v", err)
	}
	if _, _, err := st.Messages().ReadThread(ctx, last.ID, bob, last.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("thread not followed: %v", err)
	}
	if b, _ := st.Notify().Badge(ctx, bob); b != 0 {
		t.Fatalf("badge after reading: %d", b)
	}
}

func testFiles(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	m, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "files")
	must(t, err)
	used := func() int64 {
		ready, _ := st.Files().Reconcile(ctx) // the ready bytes, after fixing the counter
		return ready
	}

	// two uploads of 60 bytes at the edge of a 100 byte quota: one gets in
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wg.Go(func() {
			_, err := st.Files().Reserve(ctx, ws, admin, "attachment", "a", "text/plain", 60, 100)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	var quota int
	for err := range errs {
		if errors.Is(err, store.ErrQuota) {
			quota++
		} else {
			must(t, err)
		}
	}
	if quota != 1 {
		t.Fatalf("%d uploads over the quota", quota)
	}

	id, err := st.Files().Reserve(ctx, ws, admin, "attachment", "b.txt", "text/plain", 30, 0)
	must(t, err)
	must(t, st.Files().Ready(ctx, ws, id, 30, 5, "key"))
	if err := st.Files().Ready(ctx, ws, id, 30, 5, "key"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ready twice: %v", err)
	}
	if meta, err := st.Files().Meta(ctx, ws, id); err != nil || meta.Name != "b.txt" || meta.ChannelID != nil {
		t.Fatalf("meta: %+v %v", meta, err)
	}
	if _, err := st.Files().Meta(ctx, ws+1, id); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("meta from other workspace: %v", err)
	}
	if n, err := st.Files().Attach(ctx, admin, m.ID, []int64{id, 999}); err != nil || n != 1 {
		t.Fatalf("attach: %d %v", n, err)
	}
	if n, _ := st.Files().Attach(ctx, admin, m.ID, []int64{id}); n != 0 {
		t.Fatal("attached twice")
	}
	if used() != 5 {
		t.Fatalf("ready bytes %d", used())
	}
	freed, err := st.Files().FreeForMessage(ctx, m.ID)
	if err != nil || !slices.Equal(freed, []int64{id}) || used() != 0 {
		t.Fatalf("free: %v %v, used %d", freed, err, used())
	}

	// a canceled upload is gone, twice is fine
	up, err := st.Files().Reserve(ctx, ws, admin, "attachment", "c", "text/plain", 40, 0)
	must(t, err)
	must(t, st.Files().Cancel(ctx, ws, up, 40))
	must(t, st.Files().Cancel(ctx, ws, up, 40))
	if _, err := st.Files().Meta(ctx, ws, up); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("canceled: %v", err)
	}
	// stale uploads go; ready files go only after unattachedBefore
	stuck, err := st.Files().Reserve(ctx, ws, admin, "attachment", "d", "text/plain", 10, 0)
	must(t, err)
	ready, err := st.Files().Reserve(ctx, ws, admin, "attachment", "e", "text/plain", 10, 0)
	must(t, err)
	must(t, st.Files().Ready(ctx, ws, ready, 10, 10, "k2"))
	gone, err := st.Files().FreeStale(ctx, time.Now().Add(time.Minute), time.Now().Add(-time.Hour))
	if err != nil || len(gone) != 2 || !slices.Contains(gone, stuck) || slices.Contains(gone, ready) {
		t.Fatalf("stale: %v %v", gone, err) // the 60 byte upload from the quota check is stuck too
	}
	if gone, _ := st.Files().Free(ctx, ready); !slices.Equal(gone, []int64{ready}) || used() != 0 {
		t.Fatalf("free one: %v, used %d", gone, used())
	}
}

func testJobs(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	m, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
	must(t, err)
	now := time.Now().Truncate(time.Millisecond)
	key := model.JobKey{UserID: bob, ChannelID: ch}
	upsert := func(runAt time.Time) {
		t.Helper()
		must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: bob, ChannelID: ch, MessageID: m.ID, RunAt: runAt}}))
	}

	upsert(now.Add(time.Minute))
	upsert(now.Add(time.Hour)) // a pending job keeps its time and counts the message
	if due, _ := st.Notify().Due(ctx, now.Add(time.Minute), 10); len(due) != 1 || due[0].Count != 2 || due[0].Read {
		t.Fatalf("due: %+v", due)
	}
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 0 {
		t.Fatalf("due too early: %+v", due)
	}
	must(t, st.Notify().Pushed(ctx, key, now))
	if due, _ := st.Notify().Due(ctx, now.Add(time.Hour), 10); len(due) != 0 {
		t.Fatal("a pushed job is due")
	}
	upsert(now.Add(2 * time.Minute)) // a pushed job starts a new round
	due, _ := st.Notify().Due(ctx, now.Add(2*time.Minute), 10)
	if len(due) != 1 || due[0].Count != 1 {
		t.Fatalf("new round: %+v", due)
	}
	must(t, st.Notify().Delay(ctx, key, now.Add(time.Hour)))
	if due, _ := st.Notify().Due(ctx, now.Add(2*time.Minute), 10); len(due) != 0 {
		t.Fatal("delayed job is due")
	}
	must(t, st.Notify().Drop(ctx, key))
	if due, _ := st.Notify().Due(ctx, now.Add(24*time.Hour), 10); len(due) != 0 {
		t.Fatal("dropped job is due")
	}

	list, dm, err := st.Notify().Recipients(ctx, ch, m.ID, 0, []int64{bob})
	if err != nil || dm || len(list) != 1 || list[0].UserID != bob || list[0].NotifyLevel != "all" {
		t.Fatalf("recipients: %+v %v %v", list, dm, err)
	}
}

func testThreads(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	carol := user(t, st, ws, "carol@x.co")
	outsider := user(t, st, ws, "out@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "mentions"))
	must(t, st.Channels().AddMember(ctx, ch, carol, "mentions"))

	// mentions: members only, never the writer; everyone is <!channel>
	root, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "root")
	must(t, err)
	must(t, st.Messages().AddMentions(ctx, root, []int64{bob, outsider, admin}, false))
	if got, _ := st.Messages().Mentioned(ctx, root.ID); !slices.Equal(got, []int64{bob}) {
		t.Fatalf("mentioned: %v", got)
	}
	if got, err := st.Messages().ClearMentions(ctx, root.ID); err != nil || !slices.Equal(got, []int64{bob}) {
		t.Fatalf("cleared: %v %v", got, err)
	}
	must(t, st.Messages().AddMentions(ctx, root, nil, true))
	if got, _ := st.Messages().Mentioned(ctx, root.ID); !slices.Equal(got, []int64{bob, carol}) {
		t.Fatalf("everyone: %v", got)
	}

	// a reply: the root's writer and the mentioned follow; the replier has read up to the reply
	reply, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, bob, clientID(), "reply")
	must(t, err)
	must(t, st.Messages().AddMentions(ctx, reply, []int64{carol}, false))
	must(t, st.Messages().Follow(ctx, root.ID, reply.ID, []int64{admin}))
	must(t, st.Messages().FollowAndRead(ctx, root.ID, bob, reply.ID))
	must(t, st.Messages().BumpThread(ctx, reply))

	list, dm, err := st.Notify().Recipients(ctx, ch, reply.ID, root.ID, nil)
	flags := map[int64][2]bool{}
	for _, r := range list {
		flags[r.UserID] = [2]bool{r.Follows, r.Mentioned}
	}
	if err != nil || dm || len(flags) != 3 || flags[admin] != [2]bool{true, false} || flags[bob] != [2]bool{true, false} || flags[carol] != [2]bool{true, true} {
		t.Fatalf("recipients (follows, mentioned): %v %v %v", flags, dm, err)
	}

	// the channel list counts what each one has not read
	c, err := st.Channels().Get(ctx, carol, ch)
	if err != nil || c.Mentions != 1 || c.ThreadUnread != 1 || c.ThreadMentions != 1 {
		t.Fatalf("carol's counts: %+v %v", c, err)
	}
	if b, _ := st.Channels().Get(ctx, bob, ch); b.ThreadUnread != 0 || b.ThreadMentions != 0 {
		t.Fatalf("bob read his own reply: %+v", b)
	}

	// reading a thread: never past the last reply, never back; its jobs close
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: carol, ChannelID: ch, RootID: root.ID, MessageID: reply.ID, RunAt: time.Now()}}))
	if cur, pushed, err := st.Messages().ReadThread(ctx, root.ID, carol, 1<<62); err != nil || cur != reply.ID || pushed {
		t.Fatalf("read thread: %d %v %v", cur, pushed, err)
	}
	if cur, _, _ := st.Messages().ReadThread(ctx, root.ID, carol, 1); cur != reply.ID {
		t.Fatalf("went back to %d", cur)
	}
	if c, _ := st.Channels().Get(ctx, carol, ch); c.ThreadUnread != 0 || c.ThreadMentions != 0 {
		t.Fatalf("after reading the thread: %+v", c)
	}
	if due, _ := st.Notify().Due(ctx, time.Now().Add(time.Hour), 10); len(due) != 0 {
		t.Fatalf("thread job left: %+v", due)
	}
}

func testSessions(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	session := func(user int64, hash, platform string) int64 {
		t.Helper()
		must(t, st.Sessions().Create(ctx, user, []byte(hash), platform, "device"))
		se, seen, err := st.Sessions().Lookup(ctx, []byte(hash))
		if err != nil || se.UserID != user || se.WorkspaceID != ws || se.Platform != platform || time.Since(seen) > time.Minute {
			t.Fatalf("lookup %s: %+v %v %v", hash, se, seen, err)
		}
		return se.ID
	}
	gone := func(hash string) bool {
		_, _, err := st.Sessions().Lookup(ctx, []byte(hash))
		return errors.Is(err, store.ErrNotFound)
	}
	phone := session(admin, "phone", "ios")
	mac := session(admin, "mac", "macos")
	tablet := session(bob, "tablet", "android")
	if !gone("nope") {
		t.Fatal("unknown token found")
	}

	// a token belongs to one session of the workspace; macs get no pushes
	tok, macTok := "device-token", "mac-token"
	must(t, st.Sessions().SetPushToken(ctx, phone, &tok))
	must(t, st.Sessions().SetPushToken(ctx, mac, &macTok))
	must(t, st.Tx(ctx, func(tx store.Store) error {
		if err := tx.Sessions().ClearPushToken(ctx, ws, tok, tablet); err != nil {
			return err
		}
		return tx.Sessions().SetPushToken(ctx, tablet, &tok)
	}))
	if ts, _ := st.Sessions().PushTokens(ctx, admin); len(ts) != 0 {
		t.Fatalf("admin still has %v", ts)
	}
	if ts, _ := st.Sessions().PushTokens(ctx, bob); len(ts) != 1 || ts[0].SessionID != tablet || ts[0].Value != tok || ts[0].Platform != "android" {
		t.Fatalf("bob's tokens: %v", ts)
	}
	must(t, st.Sessions().DropPushToken(ctx, tablet, "an older token")) // the app sent a new one meanwhile
	if ts, _ := st.Sessions().PushTokens(ctx, bob); len(ts) != 1 {
		t.Fatal("a newer token was dropped")
	}
	must(t, st.Sessions().DropPushToken(ctx, tablet, tok))
	if ts, _ := st.Sessions().PushTokens(ctx, bob); len(ts) != 0 {
		t.Fatal("dead token kept")
	}

	// idle sessions go; touched ones stay
	must(t, st.Sessions().Touch(ctx, []int64{mac}, time.Now().Add(time.Hour)))
	must(t, st.Sessions().DropIdle(ctx, ws, time.Now().Add(time.Minute)))
	if !gone("phone") || gone("mac") || !gone("tablet") {
		t.Fatal("drop idle")
	}
	web := session(admin, "web", "web")
	must(t, st.Sessions().DeleteForUser(ctx, admin, mac))
	if !gone("web") || gone("mac") {
		t.Fatal("delete for user, keeping one")
	}
	must(t, st.Sessions().Delete(ctx, mac))
	if !gone("mac") || web == 0 {
		t.Fatal("delete")
	}
	// a deactivated user's sessions do not work
	session(bob, "again", "web")
	must(t, st.Users().Deactivate(ctx, ws, bob))
	if !gone("again") {
		t.Fatal("deactivated user's session works")
	}
}

func testSettings(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	must(t, st.Settings().Put(ctx, ws, "a.b", []byte(`5`), admin))
	must(t, st.Settings().Put(ctx, ws, "a.b", []byte(`7`), admin))
	must(t, st.Settings().Put(ctx, ws, "c", []byte(`"x"`), admin))
	all, err := st.Settings().All(ctx)
	values := map[string]string{}
	for _, s := range all {
		values[s.Key] = string(s.Value)
		if s.WorkspaceID != ws {
			t.Fatalf("workspace %d", s.WorkspaceID)
		}
	}
	if err != nil || len(values) != 2 || values["a.b"] != "7" || values["c"] != `"x"` {
		t.Fatalf("all: %v %v", values, err)
	}
	must(t, st.Settings().Delete(ctx, ws, "a.b"))
	if all, _ := st.Settings().All(ctx); len(all) != 1 {
		t.Fatalf("after delete: %v", all)
	}
}

// testDrops: the ways jobs end besides the worker
func testDrops(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	carol := user(t, st, ws, "carol@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	must(t, st.Channels().AddMember(ctx, ch, carol, "all"))
	send := func() model.Message {
		t.Helper()
		m, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
		must(t, err)
		return m
	}
	now := time.Now()
	jobs := func(m model.Message, users ...int64) {
		t.Helper()
		var list []model.Job
		for _, u := range users {
			list = append(list, model.Job{UserID: u, ChannelID: ch, MessageID: m.ID, RunAt: now})
		}
		must(t, st.Notify().UpsertJobs(ctx, list))
	}
	due := func() int {
		list, err := st.Notify().Due(ctx, now.Add(time.Second), 100)
		must(t, err)
		return len(list)
	}
	bobKey := model.JobKey{UserID: bob, ChannelID: ch}

	// one batch, two jobs; muting drops only what is not pushed yet
	jobs(send(), bob, carol)
	if due() != 2 {
		t.Fatalf("batch: %d due", due())
	}
	must(t, st.Notify().Pushed(ctx, bobKey, now))
	must(t, st.Notify().DropPending(ctx, carol, ch))
	must(t, st.Notify().DropPending(ctx, bob, ch))
	if due() != 0 {
		t.Fatal("pending job left")
	}
	if _, pushed, _ := st.Messages().ReadChannel(ctx, ch, bob, 1<<62); !pushed {
		t.Fatal("the pushed job was dropped with the pending ones")
	}

	// old pushed jobs go
	jobs(send(), bob)
	must(t, st.Notify().Pushed(ctx, bobKey, now))
	must(t, st.Notify().DropOld(ctx, ws, time.Now().Add(time.Minute)))
	if _, pushed, _ := st.Messages().ReadChannel(ctx, ch, bob, 1<<62); pushed {
		t.Fatal("old pushed job kept")
	}

	// a deleted message takes its jobs; so does a deactivated user
	m := send()
	jobs(m, carol)
	if _, err := st.Messages().Delete(ctx, m.ID); err != nil || due() != 0 {
		t.Fatalf("delete: %v, %d due", err, due())
	}
	jobs(send(), bob)
	must(t, st.Notify().DropForUser(ctx, bob))
	if due() != 0 {
		t.Fatal("user's job left")
	}
}
