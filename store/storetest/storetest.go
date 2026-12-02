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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Run runs every check, each on a fresh empty store from open.
func Run(t *testing.T, open func(t *testing.T) store.Store) {
	tests := map[string]func(*testing.T, store.Store){
		"Tx":        testTx,
		"Users":     testUsers,
		"Invites":   testInvites,
		"Channels":  testChannels,
		"Messages":  testMessages,
		"Changes":   testChanges,
		"Reads":     testReads,
		"Files":     testFiles,
		"Jobs":      testJobs,
		"Threads":   testThreads,
		"Sessions":  testSessions,
		"Settings":  testSettings,
		"Drops":     testDrops,
		"Deletes":   testDeletes,
		"CallLines": testCallLines,
		"ReadJobs":  testReadJobs,
		"Isolated":  testIsolation,
		"Badge":     testBadge,
		"SyncPage":  testSyncPaging,
		"Keys":      testKeys,
		"Resets":    testResets,
		"E2E":       testE2E,
		"Recovery":  testRecovery,
		"Reminders": testReminders,
		"IDs":       testIDs,
		"Revs":      testRevs,
		"Webhooks":  testWebhooks,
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
	u, err := st.Users().Create(ctx, ws, "admin@x.co", "Admin", "", "x", "admin")
	must(t, err)
	ch, err = st.Channels().Create(ctx, ws, "public", "general", u.ID)
	must(t, err)
	must(t, st.Channels().AddMember(ctx, ch, u.ID, "all"))
	return ws, u.ID, ch
}

func user(t *testing.T, st store.Store, ws int64, email string) int64 {
	t.Helper()
	u, err := st.Users().Create(ctx, ws, email, "U", "", "x", "member")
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
	w, err := st.Workspaces().Get(ctx, ws)
	other, _, _ := seed(t, st)
	w2, _ := st.Workspaces().Get(ctx, other)
	if err != nil || w.ID != ws || w.Name != "w" || len(w.UID) != 32 || w2.UID == w.UID ||
		len(w.RelaySecret) != 64 || w2.RelaySecret == w.RelaySecret || w.UID != model.RelayUID(w.RelaySecret) ||
		len(w.Secret) != 64 || w.Secret == w.RelaySecret || w2.Secret == w.Secret {
		t.Fatalf("workspace: %+v %+v %v", w, w2, err)
	}
	if _, err := st.Workspaces().Get(ctx, 1<<40); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown workspace: %v", err)
	}
	must(t, st.Workspaces().SetLicense(ctx, ws, "file"))
	if w, _ := st.Workspaces().Get(ctx, ws); w.License != "file" || w2.License != "" {
		t.Fatalf("license %q", w.License)
	}
	if err := st.Workspaces().SetLicense(ctx, 1<<40, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("license of an unknown workspace: %v", err)
	}
	if _, err := st.Users().Create(ctx, ws, "ADMIN@x.co", "A", "", "x", "member"); !errors.Is(err, store.ErrConflict) {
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
	// a session left by a login racing the deactivation does not come back
	must(t, st.Sessions().Create(ctx, bob, []byte("left over"), "macos", "mac"))
	u, err := st.Users().Reactivate(ctx, bob, "Bob 2", "", "h", "admin")
	if err != nil || u.Deactivated || u.DisplayName != "Bob 2" || u.Role != "admin" {
		t.Fatalf("reactivate: %+v %v", u, err)
	}
	if _, _, err := st.Sessions().Lookup(ctx, []byte("left over")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old session after reactivate: %v", err)
	}

	must(t, st.Users().SetPassword(ctx, ws, admin, "new hash"))
	if err := st.Users().SetPassword(ctx, ws+1, admin, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("password in other workspace: %v", err)
	}
	if l, _ := st.Users().Login(ctx, "admin@x.co"); string(l.PasswordHash) != "new hash" {
		t.Fatalf("hash %q", l.PasswordHash)
	}

	// name and dnd change only when asked; a nil dnd with setDND ends it
	name, since := "Ada", time.Now().Truncate(time.Millisecond)
	until := since.Add(time.Hour)
	must(t, st.Users().Update(ctx, admin, &name, nil, false, nil, true, &model.DND{Since: since, Until: &until, Mode: "meeting"}))
	must(t, st.Users().Update(ctx, admin, nil, nil, false, nil, false, nil))
	if got, _ := st.Users().Get(ctx, admin); got.DisplayName != "Ada" || got.DND == nil || !got.DND.Since.Equal(since) ||
		got.DND.Until == nil || !got.DND.Until.Equal(until) || got.DND.Mode != "meeting" {
		t.Fatalf("update: %+v %+v", got, got.DND)
	}
	must(t, st.Users().Update(ctx, admin, nil, nil, false, nil, true, &model.DND{Since: since}))
	if got, _ := st.Users().Get(ctx, admin); got.DND == nil || got.DND.Until != nil || got.DND.Mode != "" {
		t.Fatalf("dnd until turned off: %+v", got.DND)
	}
	must(t, st.Users().Update(ctx, admin, nil, nil, false, nil, true, nil))
	if got, _ := st.Users().Get(ctx, admin); got.DND != nil {
		t.Fatalf("dnd not ended: %v", got.DND)
	}
	// a name from another workspace never comes back, even when its id is asked for
	_, stranger, _ := seed(t, st)
	if names, _ := st.Users().Names(ctx, ws, []int64{admin, bob, stranger}); names[admin] != "Ada" || names[bob] != "Bob 2" ||
		len(names) != 2 {
		t.Fatalf("names %v", names)
	}

	f, err := st.Files().Reserve(ctx, ws, admin, "avatar", "avatar", "image/png", 10, 0, "disk", diskKey)
	must(t, err)
	file := f.ID
	must(t, st.Users().SetAvatar(ctx, admin, &file))
	if id, _ := st.Users().AvatarID(ctx, admin); id == nil || *id != file {
		t.Fatalf("avatar id %v", id)
	}
	if got, _ := st.Users().Get(ctx, admin); got.AvatarURL == nil || *got.AvatarURL != fmt.Sprintf("/api/files/%d", file) {
		t.Fatalf("avatar url %v", got.AvatarURL)
	}
}

func testKeys(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	k1, err := st.Keys().Add(ctx, admin, "box1", "sign1", "locked1")
	must(t, err)
	k2, err := st.Keys().Add(ctx, admin, "box2", "sign2", "locked2")
	must(t, err)
	kb, err := st.Keys().Add(ctx, bob, "boxb", "signb", "lockedb")
	must(t, err)
	list, err := st.Keys().List(ctx, admin)
	if err != nil || len(list) != 2 || list[0].ID != k1 || list[1].ID != k2 || list[1].Box != "box2" ||
		list[1].Sign != "sign2" || *list[1].Locked != "locked2" || list[0].CreatedAt.IsZero() {
		t.Fatalf("list: %+v %v", list, err)
	}
	// relock sets the given kids and clears the others; another user's kid is left alone
	must(t, st.Keys().Relock(ctx, admin, map[int64]string{k2: "new2", kb: "stolen"}))
	list, _ = st.Keys().List(ctx, admin)
	if list[0].Locked != nil || *list[1].Locked != "new2" {
		t.Fatalf("relock: %+v", list)
	}
	if b, _ := st.Keys().List(ctx, bob); len(b) != 1 || *b[0].Locked != "lockedb" {
		t.Fatalf("bob's key: %+v", b)
	}
	must(t, st.Keys().Relock(ctx, admin, nil))
	if list, _ = st.Keys().List(ctx, admin); list[1].Locked != nil {
		t.Fatalf("relock nil: %+v", list)
	}
}

func testE2E(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	if u, _ := st.Users().Get(ctx, bob); u.Key != nil {
		t.Fatalf("key before any: %s", u.Key)
	}
	ka, _ := st.Keys().Add(ctx, admin, "boxa", "signa", "l")
	st.Keys().Add(ctx, bob, "boxb0", "signb0", "l")
	kb, _ := st.Keys().Add(ctx, bob, "boxb", "signb", "l")
	if kids, err := st.Keys().Current(ctx, []int64{admin, bob, 999}); err != nil || len(kids) != 2 || kids[admin] != ka || kids[bob] != kb {
		t.Fatalf("current: %v %v", kids, err)
	}
	// nothing is sealed to a deactivated account
	carol := user(t, st, ws, "carol@x.co")
	st.Keys().Add(ctx, carol, "boxc", "signc", "l")
	must(t, st.Users().Deactivate(ctx, ws, carol))
	if kids, _ := st.Keys().Current(ctx, []int64{admin, carol}); len(kids) != 1 {
		t.Fatalf("current of a deactivated account: %v", kids)
	}
	// the user object carries the newest key
	if u, _ := st.Users().Get(ctx, bob); string(u.Key) != fmt.Sprintf(`{"kid":"%d","box":"boxb","sign":"signb"}`, kb) {
		t.Fatalf("user key: %s", u.Key)
	}
	if list, _ := st.Users().List(ctx, ws); list[0].Key == nil || list[1].Key == nil {
		t.Fatal("list without keys")
	}

	dm, _, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d", admin, bob), admin, []int64{admin, bob})
	must(t, err)
	m, err := st.Messages().InsertTop(ctx, ws, dm, admin, clientID(), "")
	must(t, err)
	if m.E2E != nil {
		t.Fatalf("plain message: %s", m.E2E)
	}
	if a, _ := st.Channels().Access(ctx, ws, dm, admin); a.Encrypted {
		t.Fatal("dm encrypted before any encrypted message")
	}
	keys := []model.MessageKey{{UserID: admin, Kid: ka, Enc: "ea"}, {UserID: bob, Kid: kb, Enc: "eb"}}
	must(t, st.Messages().SetE2E(ctx, m.ID, `{"v":1,"ct":"x"}`, keys))
	got, _ := st.Messages().Get(ctx, m.ID)
	want := fmt.Sprintf(`{"v":1,"ct":"x","keys":[{"user_id":"%d","kid":"%d","enc":"ea"},{"user_id":"%d","kid":"%d","enc":"eb"}]}`, admin, ka, bob, kb)
	if string(got.E2E) != want {
		t.Fatalf("e2e:\n got %s\nwant %s", got.E2E, want)
	}
	if a, _ := st.Channels().Access(ctx, ws, dm, admin); !a.Encrypted {
		t.Fatal("dm not encrypted")
	}
	if c, _ := st.Channels().Get(ctx, bob, dm); !c.Encrypted {
		t.Fatal("channel list does not say encrypted")
	}
	// the sync log carries it too
	if ch, _ := st.Messages().Changes(ctx, ws, 0, bob, 10); len(ch) != 0 && ch[len(ch)-1].Message.E2E == nil {
		t.Fatal("change without e2e")
	}
	// an edit replaces the keys
	must(t, st.Messages().SetE2E(ctx, m.ID, `{"v":1,"ct":"y"}`, keys[:1]))
	if got, _ := st.Messages().Get(ctx, m.ID); !strings.Contains(string(got.E2E), `"ct":"y"`) || strings.Contains(string(got.E2E), `"eb"`) {
		t.Fatalf("after edit: %s", got.E2E)
	}
	if err := st.Messages().SetE2E(ctx, 1<<40, "{}", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown message: %v", err)
	}
	if _, err := st.Messages().Delete(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Messages().Get(ctx, m.ID); got.E2E != nil {
		t.Fatalf("deleted: %s", got.E2E)
	}

	if p, err := st.Users().Pins(ctx, bob); p != "" || err != nil {
		t.Fatalf("no pins: %q %v", p, err)
	}
	must(t, st.Users().SetPins(ctx, bob, "sealed"))
	if p, _ := st.Users().Pins(ctx, bob); p != "sealed" {
		t.Fatalf("pins %q", p)
	}
	if err := st.Users().SetPins(ctx, 1<<40, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("pins of nobody: %v", err)
	}
}

// After a reset, the other member of a dm seals the old message keys to the new kid.
func testRecovery(t *testing.T, st store.Store) {
	ws, ada, _ := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	adaOld, _ := st.Keys().Add(ctx, ada, "a1", "s1", "l")
	bk, _ := st.Keys().Add(ctx, bob, "b1", "s1", "l")
	dm, _, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d", ada, bob), ada, []int64{ada, bob})
	must(t, err)
	other, _, _ := st.Channels().OpenDM(ctx, ws, fmt.Sprint(bob), bob, []int64{bob})
	var ids []int64
	for range 3 {
		m, err := st.Messages().InsertTop(ctx, ws, dm, ada, clientID(), "")
		must(t, err)
		must(t, st.Messages().SetE2E(ctx, m.ID, "{}", []model.MessageKey{{UserID: ada, Kid: adaOld, Enc: "a"}, {UserID: bob, Kid: bk, Enc: "b"}}))
		ids = append(ids, m.ID)
	}
	plain, _ := st.Messages().InsertTop(ctx, ws, dm, ada, clientID(), "plain")
	elsewhere, _ := st.Messages().InsertTop(ctx, ws, other, bob, clientID(), "")
	must(t, st.Messages().SetE2E(ctx, elsewhere.ID, "{}", []model.MessageKey{{UserID: bob, Kid: bk, Enc: "x"}}))

	// a device that still has the old key seals it again, only where nothing opens it
	must(t, st.Keys().Relock(ctx, ada, nil))
	adaNew, _ := st.Keys().Add(ctx, ada, "a2", "s2", "l2")
	must(t, st.Keys().Lock(ctx, ada, adaOld, "again"))
	if err := st.Keys().Lock(ctx, ada, adaOld, "twice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("lock a locked key: %v", err)
	}
	if err := st.Keys().Lock(ctx, bob, adaOld, "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("lock someone else's key: %v", err)
	}

	if _, err := st.Keys().KeyRequest(ctx, dm, ada); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("no request: %v", err)
	}
	opened := func(kid int64, again, want bool) {
		t.Helper()
		if ok, err := st.Keys().RequestKeys(ctx, dm, ada, kid, again); err != nil || ok != want {
			t.Fatalf("request %d again=%v: %v %v", kid, again, ok, err)
		}
	}
	opened(adaOld, false, true)
	opened(adaNew, false, true)
	opened(adaNew, false, false) // already open
	if kid, err := st.Keys().KeyRequest(ctx, dm, ada); err != nil || kid != adaNew {
		t.Fatalf("request: %d %v", kid, err)
	}
	if list, _ := st.Keys().KeyRequests(ctx, bob); len(list) != 1 || list[0].UserID != ada || list[0].Kid != adaNew {
		t.Fatalf("bob's requests: %+v", list)
	}
	if list, _ := st.Keys().KeyRequests(ctx, ada); len(list) != 1 {
		t.Fatalf("ada's own request: %+v", list)
	}

	// bob's keys of the dm's encrypted messages, in pages
	held, err := st.Keys().Held(ctx, dm, bob, ada, adaNew, 0, 2)
	if err != nil || len(held) != 2 || held[0].ID != ids[0] || !strings.Contains(string(held[0].E2E), `"enc":"b"`) {
		t.Fatalf("held: %+v %v", held, err)
	}
	if held, _ = st.Keys().Held(ctx, dm, bob, ada, adaNew, held[1].ID, 2); len(held) != 1 || held[0].ID != ids[2] {
		t.Fatalf("second page: %+v", held)
	}
	if gave, err := st.Keys().Gave(ctx, dm, bob, ada, adaNew); gave || err != nil {
		t.Fatalf("gave before: %v %v", gave, err)
	}
	n, err := st.Keys().AddMessageKeys(ctx, dm, ada, adaNew, bob, map[int64]string{ids[0]: "n0", ids[1]: "n1", plain.ID: "p", elsewhere.ID: "e"})
	if err != nil || n != 2 {
		t.Fatalf("added %d, %v", n, err)
	}
	if gave, _ := st.Keys().Gave(ctx, dm, bob, ada, adaNew); !gave {
		t.Fatal("bob gave")
	}
	// added ones are no longer missing for bob, and a second upload adds nothing
	if held, _ = st.Keys().Held(ctx, dm, bob, ada, adaNew, 0, 10); len(held) != 1 || held[0].ID != ids[2] {
		t.Fatalf("still missing: %+v", held)
	}
	if n, _ := st.Keys().AddMessageKeys(ctx, dm, ada, adaNew, bob, map[int64]string{ids[0]: "again"}); n != 0 {
		t.Fatalf("added again: %d", n)
	}
	// another member's copy sits beside bob's: junk from one cannot block the other
	carol := user(t, st, ws, "carol@x.co")
	if n, _ := st.Keys().AddMessageKeys(ctx, dm, ada, adaNew, carol, map[int64]string{ids[0]: "junk"}); n != 1 {
		t.Fatalf("carol's copy: %d", n)
	}
	if m, _ := st.Messages().Get(ctx, ids[0]); !strings.Contains(string(m.E2E), `"enc":"n0"`) || !strings.Contains(string(m.E2E), `"enc":"junk"`) {
		t.Fatalf("message keys: %s", m.E2E)
	}
	must(t, st.Keys().CloseKeyRequest(ctx, dm, ada))
	if list, _ := st.Keys().KeyRequests(ctx, bob); len(list) != 0 {
		t.Fatalf("closed: %+v", list)
	}
	// the next login does not ask for the same kid again; asking again does
	opened(adaNew, false, false)
	opened(adaNew, true, true)
	if _, err := st.Keys().KeyRequest(ctx, dm, ada); err != nil {
		t.Fatalf("asked again: %v", err)
	}
	// in a group, another member only hides the request from themselves; it
	// closes once every other member did, and asking again shows it to all
	group, _, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d:%d", ada, bob, carol), ada, []int64{ada, bob, carol})
	must(t, err)
	if _, err := st.Keys().RequestKeys(ctx, group, ada, adaNew, false); err != nil {
		t.Fatal(err)
	}
	dismiss := func(member int64, want bool) {
		t.Helper()
		if closed, err := st.Keys().DismissKeyRequest(ctx, group, ada, member); err != nil || closed != want {
			t.Fatalf("dismiss by %d: %v %v", member, closed, err)
		}
	}
	sees := func(member int64, want int) {
		t.Helper()
		if list, _ := st.Keys().KeyRequests(ctx, member); len(list) != want {
			t.Fatalf("requests of %d: %+v", member, list)
		}
	}
	dismiss(bob, false)
	dismiss(bob, false) // twice is once
	sees(bob, 1)        // only the 1:1 request, asked again above
	sees(carol, 1)
	dismiss(carol, true)
	sees(carol, 0)
	// a deactivated member is not waited for; a deactivated requester's ends
	if _, err := st.Keys().RequestKeys(ctx, group, ada, adaNew, true); err != nil {
		t.Fatal(err)
	}
	dismiss(bob, false)
	must(t, st.Users().Deactivate(ctx, ws, carol))
	dismiss(bob, true)
	if _, err := st.Keys().RequestKeys(ctx, group, bob, bk, false); err != nil {
		t.Fatal(err)
	}
	sees(ada, 2) // her own 1:1 request, and bob's
	must(t, st.Users().Deactivate(ctx, ws, bob))
	sees(ada, 1)
	for _, id := range []int64{bob, carol} {
		if _, err := st.Users().Reactivate(ctx, id, "x", "", "", "member"); err != nil {
			t.Fatal(err)
		}
	}
	if again, _ := st.Keys().RequestKeys(ctx, group, ada, adaNew, true); !again {
		t.Fatal("asked again in the group")
	}
	sees(bob, 2)

	// an edit seals a new message key: copies given back go with the old one
	must(t, st.Messages().SetE2E(ctx, ids[0], "{}", []model.MessageKey{{UserID: ada, Kid: adaNew, Enc: "e"}}))
	if m, _ := st.Messages().Get(ctx, ids[0]); strings.Contains(string(m.E2E), `"enc":"n0"`) {
		t.Fatalf("given copies left after an edit: %s", m.E2E)
	}
}

func testResets(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	now := time.Now()
	if err := st.Users().SetReset(ctx, ws+1, admin, []byte("x"), now.Add(time.Hour), admin); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("other workspace: %v", err)
	}
	must(t, st.Users().SetReset(ctx, ws, admin, []byte("old"), now.Add(time.Hour), admin))
	must(t, st.Users().SetReset(ctx, ws, admin, []byte("new"), now.Add(time.Hour), admin))
	if _, _, err := st.Users().UseReset(ctx, []byte("old"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("replaced token: %v", err)
	}
	valid := func(token string, want bool) {
		t.Helper()
		if ok, err := st.Users().ResetValid(ctx, []byte(token), now); err != nil || ok != want {
			t.Fatalf("valid %q: %v %v", token, ok, err)
		}
	}
	valid("old", false)
	valid("new", true)
	if id, w, err := st.Users().UseReset(ctx, []byte("new"), now); err != nil || id != admin || w != ws {
		t.Fatalf("use: %d %d %v", id, w, err)
	}
	valid("new", false)
	if _, _, err := st.Users().UseReset(ctx, []byte("new"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second use: %v", err)
	}
	must(t, st.Users().SetReset(ctx, ws, bob, []byte("late"), now.Add(time.Minute), admin))
	if _, _, err := st.Users().UseReset(ctx, []byte("late"), now.Add(time.Hour)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	must(t, st.Users().SetReset(ctx, ws, bob, []byte("gone"), now.Add(time.Hour), admin))
	must(t, st.Users().Deactivate(ctx, ws, bob))
	if _, _, err := st.Users().UseReset(ctx, []byte("gone"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deactivated: %v", err)
	}
	if err := st.Users().SetReset(ctx, ws, bob, []byte("x"), now.Add(time.Hour), admin); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("set for deactivated: %v", err)
	}

	// a link stops working when its admin is no longer an active admin; the shell's
	// links have no admin
	carol, dave := user(t, st, ws, "carol@x.co"), user(t, st, ws, "dave@x.co")
	must(t, st.Users().SetReset(ctx, ws, carol, []byte("by bob"), now.Add(time.Hour), bob))
	valid("by bob", false)
	if _, _, err := st.Users().UseReset(ctx, []byte("by bob"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link of a deactivated admin: %v", err)
	}
	must(t, st.Users().SetReset(ctx, ws, carol, []byte("by dave"), now.Add(time.Hour), dave))
	if _, _, err := st.Users().UseReset(ctx, []byte("by dave"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link of a member: %v", err)
	}
	must(t, st.Users().SetReset(ctx, ws, carol, []byte("shell"), now.Add(time.Hour), 0))
	if id, _, err := st.Users().UseReset(ctx, []byte("shell"), now); err != nil || id != carol {
		t.Fatalf("shell link: %d %v", id, err)
	}
	// a new password drops the link
	must(t, st.Users().SetReset(ctx, ws, carol, []byte("stale"), now.Add(time.Hour), admin))
	must(t, st.Users().SetPassword(ctx, ws, carol, "h"))
	if _, _, err := st.Users().UseReset(ctx, []byte("stale"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("link after a password change: %v", err)
	}
}

func testInvites(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	now := time.Now()
	must(t, st.Invites().Create(ctx, ws, []byte("live"), "member", nil, admin, now.Add(time.Hour)))
	must(t, st.Invites().Create(ctx, ws, []byte("old"), "member", nil, admin, now.Add(-time.Second)))
	for hash, want := range map[string]bool{"live": true, "old": false, "nope": false} {
		if ok, err := st.Invites().Valid(ctx, []byte(hash), now); err != nil || ok != want {
			t.Fatalf("valid %s: %v %v", hash, ok, err)
		}
	}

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
	if ok, _ := st.Invites().Valid(ctx, []byte("live"), now); ok {
		t.Fatal("used invite is still valid")
	}
	if _, err := st.Invites().Use(ctx, []byte("old"), now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}

	// a member's invite (no endpoint makes one) and a deactivated admin's do not work
	other, err := st.Users().Create(ctx, ws, "admin2@x.co", "Admin 2", "", "x", "admin")
	must(t, err)
	member := user(t, st, ws, "member@x.co")
	must(t, st.Invites().Create(ctx, ws, []byte("by-member"), "admin", nil, member, now.Add(time.Hour)))
	must(t, st.Invites().Create(ctx, ws, []byte("by-other"), "admin", nil, other.ID, now.Add(time.Hour)))
	must(t, st.Invites().Create(ctx, ws, []byte("mine"), "member", nil, admin, now.Add(time.Hour)))
	list, err := st.Invites().List(ctx, ws, now)
	must(t, err)
	if len(list) != 2 || list[0].CreatedBy != other.ID || list[1].CreatedBy != admin || list[1].ExpiresAt.Before(now) {
		t.Fatalf("list: %+v", list)
	}
	must(t, st.Users().Deactivate(ctx, ws, other.ID))
	for _, hash := range []string{"by-member", "by-other"} {
		if ok, _ := st.Invites().Valid(ctx, []byte(hash), now); ok {
			t.Fatalf("%s is valid", hash)
		}
		if _, err := st.Invites().Use(ctx, []byte(hash), now); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("use %s: %v", hash, err)
		}
	}
	if list, _ = st.Invites().List(ctx, ws, now); len(list) != 1 {
		t.Fatalf("list after deactivate: %+v", list)
	}
	// an admin who comes back does not bring back their old links
	if _, err := st.Users().Reactivate(ctx, other.ID, "Admin 2", "", "x", "admin"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.Invites().Valid(ctx, []byte("by-other"), now); ok {
		t.Fatal("invite came back with its admin")
	}

	// delete: only in its workspace, only unused
	ws2, _, _ := seed(t, st)
	if err := st.Invites().Delete(ctx, ws2, list[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete from another workspace: %v", err)
	}
	must(t, st.Invites().Delete(ctx, ws, list[0].ID))
	if ok, _ := st.Invites().Valid(ctx, []byte("mine"), now); ok {
		t.Fatal("deleted invite is valid")
	}
	if err := st.Invites().Delete(ctx, ws, list[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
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
	carol := user(t, st, ws, "carol@x.co") // in no channel

	// the writer has read up to their own message; a member who joins late starts with nothing unread
	_, err = st.Messages().InsertTop(ctx, ws, general, admin, clientID(), "before bob")
	must(t, err)
	if c, err := st.Channels().Get(ctx, admin, general); err != nil || c.LastReadSeq != c.LastSeq {
		t.Fatalf("writer's cursor: %+v %v", c, err)
	}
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
		{general, carol, ws, true, false}, // public: anyone reads, members write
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
	if done, _ := st.Messages().Pin(ctx, m.ID, admin); !done {
		t.Fatal("pin")
	}
	if done, _ := st.Messages().Pin(ctx, m.ID, admin); done {
		t.Fatal("pin twice changed something")
	}
	if got, _ := st.Messages().Pinned(ctx, ch); len(got) != 1 || got[0].ID != m.ID || got[0].PinnedBy == nil || *got[0].PinnedBy != admin {
		t.Fatalf("pinned: %+v", got)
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
	if got, _ := st.Messages().Get(ctx, m.ID); !got.Deleted || got.Body != "" || string(got.Reactions) != "[]" || got.PinnedBy != nil {
		t.Fatalf("deleted: %+v", got)
	}
	if got, _ := st.Messages().Pinned(ctx, ch); len(got) != 0 {
		t.Fatalf("a deleted message stays pinned: %+v", got)
	}

	// pins per channel: the last pinned first, up to MaxPins
	var last int64
	for range store.MaxPins {
		p, err := st.Messages().InsertTop(ctx, ws, other, admin, clientID(), "pin me")
		must(t, err)
		if done, err := st.Messages().Pin(ctx, p.ID, admin); !done || err != nil {
			t.Fatalf("pin %d: %v", p.ID, err)
		}
		last = p.ID
	}
	more, err := st.Messages().InsertTop(ctx, ws, other, admin, clientID(), "one more")
	must(t, err)
	if _, err := st.Messages().Pin(ctx, more.ID, admin); !errors.Is(err, store.ErrQuota) {
		t.Fatalf("past MaxPins: %v", err)
	}
	if got, _ := st.Messages().Pinned(ctx, other); len(got) != store.MaxPins || got[0].ID != last {
		t.Fatalf("pinned list: %d, first %d", len(got), got[0].ID)
	}
	if done, _ := st.Messages().Unpin(ctx, last); !done {
		t.Fatal("unpin")
	}
	if done, _ := st.Messages().Unpin(ctx, last); done {
		t.Fatal("unpin twice changed something")
	}
	if done, _ := st.Messages().Pin(ctx, more.ID, admin); !done {
		t.Fatal("pin after an unpin")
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
			_, err := st.Files().Reserve(ctx, ws, admin, "attachment", "a", "text/plain", 60, 100, "disk", diskKey)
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

	f, err := st.Files().Reserve(ctx, ws, admin, "attachment", "b.txt", "text/plain", 30, 0, "s3", func(id int64) string { return fmt.Sprintf("bucket/%d-x", id) })
	must(t, err)
	id := f.ID
	if f.Storage != "s3" || f.Key != fmt.Sprintf("bucket/%d-x", id) || f.WS != ws {
		t.Fatalf("reserved: %+v", f)
	}
	must(t, st.Files().Ready(ctx, ws, id, 30, 5))
	if err := st.Files().Ready(ctx, ws, id, 30, 5); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ready twice: %v", err)
	}
	if meta, err := st.Files().Meta(ctx, ws, id); err != nil || meta.Name != "b.txt" || meta.ChannelID != nil || meta.Storage != "s3" || meta.Key != f.Key || meta.Size != 5 {
		t.Fatalf("meta: %+v %v", meta, err)
	}
	// the db always knows where a file is: a move points the row elsewhere, once
	if use, err := st.Files().Use(ctx, ws); err != nil || len(use) != 1 || use[0] != (model.StorageUse{Storage: "s3", Files: 1, Bytes: 5}) {
		t.Fatalf("use: %+v %v", use, err)
	}
	if on, err := st.Files().On(ctx, ws, "s3", 0, 10); err != nil || len(on) != 1 || on[0].ID != id {
		t.Fatalf("on s3: %+v %v", on, err)
	}
	moved := f
	moved.Size = 5
	must(t, st.Files().Move(ctx, moved, "disk", "aa/bb/1"))
	if err := st.Files().Move(ctx, moved, "disk", "aa/bb/2"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("moved from a place it is not: %v", err)
	}
	if meta, _ := st.Files().Meta(ctx, ws, id); meta.Storage != "disk" || meta.Key != "aa/bb/1" {
		t.Fatalf("after move: %+v", meta)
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
	if err != nil || len(freed) != 1 || freed[0] != (model.StoredFile{ID: id, WS: ws, Storage: "disk", Key: "aa/bb/1", Size: 5}) || used() != 0 {
		t.Fatalf("free: %v %v, used %d", freed, err, used())
	}

	// a canceled upload is gone, twice is fine
	upf, err := st.Files().Reserve(ctx, ws, admin, "attachment", "c", "text/plain", 40, 0, "disk", diskKey)
	must(t, err)
	up := upf.ID
	must(t, st.Files().Cancel(ctx, ws, up, 40))
	must(t, st.Files().Cancel(ctx, ws, up, 40))
	if _, err := st.Files().Meta(ctx, ws, up); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("canceled: %v", err)
	}
	// stale uploads go; ready files go only after unattachedBefore
	stuckf, err := st.Files().Reserve(ctx, ws, admin, "attachment", "d", "text/plain", 10, 0, "disk", diskKey)
	must(t, err)
	readyf, err := st.Files().Reserve(ctx, ws, admin, "attachment", "e", "text/plain", 10, 0, "disk", diskKey)
	must(t, err)
	stuck, ready := stuckf.ID, readyf.ID
	must(t, st.Files().Ready(ctx, ws, ready, 10, 10))
	gone, err := st.Files().FreeStale(ctx, time.Now().Add(time.Minute), time.Now().Add(-time.Hour))
	if err != nil || len(gone) != 2 || !slices.Contains(ids(gone), stuck) || slices.Contains(ids(gone), ready) || gone[1].Key != diskKey(stuck) {
		t.Fatalf("stale: %v %v", gone, err) // the 60 byte upload from the quota check is stuck too
	}
	if gone, _ := st.Files().Free(ctx, ready); !slices.Equal(ids(gone), []int64{ready}) || used() != 0 {
		t.Fatalf("free one: %v, used %d", gone, used())
	}
	// Known: any state on disk counts, a freed id or a file in s3 does not
	againf, err := st.Files().Reserve(ctx, ws, admin, "attachment", "f", "text/plain", 1, 0, "disk", diskKey)
	must(t, err)
	inS3, err := st.Files().Reserve(ctx, ws, admin, "attachment", "g", "text/plain", 1, 0, "s3", diskKey)
	must(t, err)
	again := againf.ID
	if known, err := st.Files().Known(ctx, []int64{ready, again, inS3.ID}); err != nil || !slices.Equal(known, []int64{again}) {
		t.Fatalf("known: %v %v", known, err)
	}
	if known, err := st.Files().Known(ctx, nil); err != nil || len(known) != 0 {
		t.Fatalf("known of none: %v %v", known, err)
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
	upsert(now) // the user left the desk: a sooner message brings the job's time closer
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 1 || due[0].Count != 3 {
		t.Fatalf("sooner message: %+v", due)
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

	// dnd modes: a held job keeps its break time; an urgent message ends the
	// hold and brings the time closer; Release makes held jobs due now
	put := func(j model.Job) {
		t.Helper()
		j.UserID, j.ChannelID, j.MessageID = bob, ch, m.ID
		must(t, st.Notify().UpsertJobs(ctx, []model.Job{j}))
	}
	put(model.Job{RunAt: now.Add(time.Hour), Held: true})
	put(model.Job{RunAt: now.Add(time.Hour), Held: true})
	if due, _ := st.Notify().Due(ctx, now.Add(time.Hour), 10); len(due) != 1 || !due[0].Held || due[0].Urgent || due[0].Count != 2 {
		t.Fatalf("held: %+v", due)
	}
	put(model.Job{RunAt: now.Add(time.Minute), Urgent: true})
	if due, _ := st.Notify().Due(ctx, now.Add(time.Minute), 10); len(due) != 1 || due[0].Held || !due[0].Urgent {
		t.Fatalf("urgent on a held job: %+v", due)
	}
	later, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "lunch?")
	must(t, err)
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: bob, ChannelID: ch, MessageID: later.ID, RunAt: now.Add(time.Hour), Held: true}}))
	// still urgent, so not held, and the push stays the urgent message
	if due, _ := st.Notify().Due(ctx, now.Add(time.Minute), 10); len(due) != 1 || due[0].Held || due[0].MessageID != m.ID {
		t.Fatalf("held after urgent: %+v", due)
	}
	must(t, st.Notify().Pushed(ctx, key, now))
	put(model.Job{RunAt: now.Add(time.Hour), Held: true}) // a new round starts clean
	if due, _ := st.Notify().Due(ctx, now.Add(time.Hour), 10); len(due) != 1 || !due[0].Held || due[0].Urgent || due[0].Count != 1 {
		t.Fatalf("new round after urgent: %+v", due)
	}
	must(t, st.Notify().Drop(ctx, key))
	put(model.Job{RunAt: now.Add(time.Minute)})
	must(t, st.Notify().Hold(ctx, key, now.Add(time.Hour)))
	if due, _ := st.Notify().Due(ctx, now.Add(time.Minute), 10); len(due) != 0 {
		t.Fatalf("hold did not delay: %+v", due)
	}
	must(t, st.Notify().Release(ctx, bob, now))
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 1 || !due[0].Held {
		t.Fatalf("release: %+v", due)
	}
	since := now.Add(-time.Minute)
	must(t, st.Users().Update(ctx, bob, nil, nil, false, nil, true, &model.DND{Since: since, Mode: "meeting"}))
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 1 || due[0].DND == nil || !due[0].DND.Since.Equal(since) || due[0].DND.Mode != "meeting" {
		t.Fatalf("dnd of a due job: %+v", due)
	}
	if list, _, _ := st.Notify().Recipients(ctx, ch, m.ID, 0, []int64{bob}); len(list) != 1 || list[0].DND == nil || list[0].DND.Mode != "meeting" {
		t.Fatalf("dnd of a recipient: %+v", list)
	}
	must(t, st.Users().Update(ctx, bob, nil, nil, false, nil, true, nil))
	must(t, st.Notify().Drop(ctx, key))

	list, dm, err := st.Notify().Recipients(ctx, ch, m.ID, 0, []int64{bob})
	if err != nil || dm || len(list) != 1 || list[0].UserID != bob || list[0].NotifyLevel != "all" {
		t.Fatalf("recipients: %+v %v %v", list, dm, err)
	}

	// bob follows a thread with an unread reply; removing him from the channel
	// drops his job and his follow, so the reply never reaches his phone
	reply, err := st.Messages().InsertReply(ctx, ws, ch, m.ID, admin, clientID(), "secret")
	must(t, err)
	must(t, st.Messages().Follow(ctx, m.ID, reply.ID, []int64{bob}))
	thread := []model.Job{{UserID: bob, ChannelID: ch, RootID: m.ID, MessageID: reply.ID, RunAt: now}}
	must(t, st.Notify().UpsertJobs(ctx, thread))
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 1 || due[0].Read {
		t.Fatalf("thread job: %+v", due)
	}
	must(t, st.Channels().RemoveMember(ctx, ch, bob))
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 0 {
		t.Fatalf("job after remove: %+v", due)
	}
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	if list, _, _ := st.Notify().Recipients(ctx, ch, reply.ID, m.ID, []int64{bob}); len(list) != 1 || list[0].Follows {
		t.Fatalf("follow kept after remove: %+v", list)
	}
	// a follow and a job made while he was being removed: the job counts as read
	must(t, st.Channels().RemoveMember(ctx, ch, bob))
	must(t, st.Messages().Follow(ctx, m.ID, reply.ID, []int64{bob}))
	must(t, st.Notify().UpsertJobs(ctx, thread))
	if due, _ := st.Notify().Due(ctx, now, 10); len(due) != 1 || !due[0].Read {
		t.Fatalf("job of a non member: %+v", due)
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

	// a new reply makes the thread unread again for everyone but its writer
	reply2, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, admin, clientID(), "reply 2")
	must(t, err)
	must(t, st.Messages().Follow(ctx, root.ID, reply2.ID, []int64{admin}))
	must(t, st.Messages().FollowAndRead(ctx, root.ID, admin, reply2.ID))
	must(t, st.Messages().BumpThread(ctx, reply2))
	for u, want := range map[int64]int{admin: 0, bob: 1, carol: 1} {
		if c, _ := st.Channels().Get(ctx, u, ch); c.ThreadUnread != want {
			t.Fatalf("user %d after reply 2: %+v", u, c)
		}
	}
	// read up to the first reply only: still unread
	if _, _, err := st.Messages().ReadThread(ctx, root.ID, carol, reply.ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.Channels().Get(ctx, carol, ch); c.ThreadUnread != 1 {
		t.Fatalf("carol read half: %+v", c)
	}
	if _, _, err := st.Messages().ReadThread(ctx, root.ID, carol, reply2.ID); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.Channels().Get(ctx, carol, ch); c.ThreadUnread != 0 {
		t.Fatalf("carol read all: %+v", c)
	}

	// a thread quiet for 30 days is not counted, even unread
	old, err := st.Messages().InsertTop(ctx, ws, ch, bob, clientID(), "old root")
	must(t, err)
	oldReply, err := st.Messages().InsertReply(ctx, ws, ch, old.ID, bob, clientID(), "old reply")
	must(t, err)
	must(t, st.Messages().Follow(ctx, old.ID, oldReply.ID, []int64{carol}))
	must(t, st.Messages().FollowAndRead(ctx, old.ID, bob, oldReply.ID))
	oldReply.CreatedAt = time.Now().Add(-31 * 24 * time.Hour)
	must(t, st.Messages().BumpThread(ctx, oldReply))
	if c, _ := st.Channels().Get(ctx, carol, ch); c.ThreadUnread != 0 {
		t.Fatalf("quiet thread counted: %+v", c)
	}
	if list, _ := st.Channels().List(ctx, carol); len(list) != 1 || list[0].ThreadUnread != 0 {
		t.Fatalf("quiet thread in the list: %+v", list)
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

	// a deleted message hands its job to the message before it while the job
	// counted more; the job of one message alone goes. So does a deactivated user's
	first, m := send(), send()
	jobs(first, carol)
	jobs(m, carol)
	if _, err := st.Messages().Delete(ctx, m.ID); err != nil || due() != 1 {
		t.Fatalf("delete the last of two: %v, %d due", err, due())
	}
	if list, _ := st.Notify().Due(ctx, now.Add(time.Second), 100); list[0].MessageID != first.ID || list[0].Count != 1 || list[0].Deleted {
		t.Fatalf("job after the delete: %+v", list[0])
	}
	if _, err := st.Messages().Delete(ctx, first.ID); err != nil || due() != 0 {
		t.Fatalf("delete the only one: %v, %d due", err, due())
	}
	jobs(send(), bob)
	must(t, st.Notify().DropForUser(ctx, bob))
	if due() != 0 {
		t.Fatal("user's job left")
	}
}

func testDeletes(t *testing.T, st store.Store) {
	ws, admin, _ := seed(t, st)
	ch, err := st.Channels().Create(ctx, ws, "public", "quiet", admin)
	must(t, err)
	carol := user(t, st, ws, "carol@x.co") // all
	dave := user(t, st, ws, "dave@x.co")   // mentions
	must(t, st.Channels().AddMember(ctx, ch, admin, "all"))
	must(t, st.Channels().AddMember(ctx, ch, carol, "all"))
	must(t, st.Channels().AddMember(ctx, ch, dave, "mentions"))
	send := func(by int64, mention ...int64) model.Message {
		t.Helper()
		m, err := st.Messages().InsertTop(ctx, ws, ch, by, clientID(), "x")
		must(t, err)
		must(t, st.Messages().AddMentions(ctx, m, mention, false))
		return m
	}
	now := time.Now()
	job := func(u int64, m model.Message) {
		t.Helper()
		must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: u, ChannelID: ch, MessageID: m.ID, RunAt: now}}))
	}
	jobOf := func(u int64) *model.DueJob {
		t.Helper()
		list, err := st.Notify().Due(ctx, now.Add(time.Second), 100)
		must(t, err)
		for _, j := range list {
			if j.UserID == u {
				return &j
			}
		}
		return nil
	}

	// a deleted message hands its job only to a message that notifies the user:
	// not carol's own, and for dave one that mentions him
	send(carol)
	mentionsDave := send(admin, dave)
	plain := send(admin)
	last := send(admin, dave)
	job(dave, mentionsDave)
	job(dave, last)
	job(carol, plain)
	job(carol, last)
	if _, err := st.Messages().Delete(ctx, last.ID); err != nil {
		t.Fatal(err)
	}
	if j := jobOf(dave); j == nil || j.MessageID != mentionsDave.ID || j.Count != 1 {
		t.Fatalf("dave's job: %+v", j)
	}
	if j := jobOf(carol); j == nil || j.MessageID != plain.ID {
		t.Fatalf("carol's job: %+v", j)
	}
	must(t, st.Notify().Drop(ctx, model.JobKey{UserID: carol, ChannelID: ch}))
	job(carol, send(carol))
	tail := send(admin)
	job(carol, tail)
	if _, err := st.Messages().Delete(ctx, tail.ID); err != nil {
		t.Fatal(err)
	}
	if j := jobOf(carol); j == nil || j.MessageID != plain.ID {
		t.Fatalf("carol's job skips her own message: %+v", j)
	}

	// deleting replies: the count and the follower's unread flag follow, and
	// the last one takes the thread with it
	root := send(admin)
	var replies []model.Message
	for range 2 {
		r, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, admin, clientID(), "r")
		must(t, err)
		must(t, st.Messages().BumpThread(ctx, r))
		replies = append(replies, r)
	}
	must(t, st.Messages().Follow(ctx, root.ID, replies[0].ID, []int64{carol}))
	must(t, st.Messages().FollowAndRead(ctx, root.ID, dave, replies[0].ID))
	unread := func(u int64) int {
		t.Helper()
		c, err := st.Channels().Get(ctx, u, ch)
		must(t, err)
		return c.ThreadUnread
	}
	if unread(carol) != 1 || unread(dave) != 1 {
		t.Fatalf("before: %d %d", unread(carol), unread(dave))
	}
	if _, err := st.Messages().Delete(ctx, replies[1].ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.Messages().Get(ctx, root.ID); m.ReplyCount != 1 || m.LastReplyAt == nil || !m.LastReplyAt.Equal(replies[0].CreatedAt) {
		t.Fatalf("root after one delete: %+v", m)
	}
	if unread(carol) != 1 || unread(dave) != 0 {
		t.Fatalf("after one delete: %d %d", unread(carol), unread(dave))
	}
	if _, err := st.Messages().Delete(ctx, replies[0].ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := st.Messages().Get(ctx, root.ID); m.ReplyCount != 0 || m.LastReplyAt != nil {
		t.Fatalf("root after both: %+v", m)
	}
	if unread(carol) != 0 {
		t.Fatalf("carol after both: %d", unread(carol))
	}
}

// Reading a channel ends its channel jobs and leaves its threads' jobs; reading a
// thread ends only the jobs its cursor covers.
func testReadJobs(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	top, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "top")
	must(t, err)
	root, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "root")
	must(t, err)
	var replies []model.Message
	for range 2 {
		r, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, admin, clientID(), "r")
		must(t, err)
		must(t, st.Messages().BumpThread(ctx, r))
		replies = append(replies, r)
	}
	must(t, st.Messages().Follow(ctx, root.ID, replies[0].ID, []int64{bob}))
	now := time.Now()
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{
		{UserID: bob, ChannelID: ch, MessageID: top.ID, RunAt: now},
		{UserID: bob, ChannelID: ch, RootID: root.ID, MessageID: replies[1].ID, RunAt: now},
	}))
	jobs := func() (channel, thread bool) {
		t.Helper()
		list, err := st.Notify().Due(ctx, now.Add(time.Second), 10)
		must(t, err)
		for _, j := range list {
			channel = channel || j.RootID == 0
			thread = thread || j.RootID == root.ID
		}
		return
	}
	_, _, err = st.Messages().ReadThread(ctx, root.ID, bob, replies[0].ID)
	must(t, err)
	if c, th := jobs(); !c || !th {
		t.Fatalf("after reading the thread up to the first reply: channel job %v, thread job %v", c, th)
	}
	_, _, err = st.Messages().ReadChannel(ctx, ch, bob, 1<<40)
	must(t, err)
	if c, th := jobs(); c || !th {
		t.Fatalf("after reading the channel: channel job %v, thread job %v", c, th)
	}
	_, _, err = st.Messages().ReadThread(ctx, root.ID, bob, replies[1].ID)
	must(t, err)
	if _, th := jobs(); th {
		t.Fatal("thread job left after reading it all")
	}
}

// Every method that takes a workspace keeps to it: another implementation of the
// store passes or fails here, not in production.
func testIsolation(t *testing.T, st store.Store) {
	wsA, adminA, chA := seed(t, st)
	wsB, adminB, chB := seed(t, st) // same names and emails, another workspace
	now := time.Now()
	if list, _ := st.Users().List(ctx, wsA); len(list) != 1 || list[0].ID != adminA {
		t.Fatalf("users of A: %+v", list)
	}
	if id, _, err := st.Users().ByEmail(ctx, wsA, "admin@x.co"); err != nil || id != adminA {
		t.Fatalf("by email in A: %d %v", id, err)
	}
	if n, _ := st.Users().CountActive(ctx, wsA, []int64{adminA, adminB}); n != 1 {
		t.Fatalf("active in A: %d", n)
	}
	if list, _ := st.Channels().Public(ctx, wsA, adminA); len(list) != 1 || list[0].ID != chA {
		t.Fatalf("public channels of A: %+v", list)
	}
	for _, check := range []func(context.Context, int64, int64, int64) (bool, error){st.Channels().CanRead, st.Channels().CanWrite} {
		if ok, _ := check(ctx, wsA, chB, adminB); ok {
			t.Fatal("B's channel is open through workspace A")
		}
	}
	fb, err := st.Files().Reserve(ctx, wsB, adminB, "avatar", "a", "image/png", 1, 0, "disk", diskKey)
	must(t, err)
	must(t, st.Files().Ready(ctx, wsB, fb.ID, 1, 1))
	if _, err := st.Files().Meta(ctx, wsA, fb.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("B's file through A: %v", err)
	}
	m, err := st.Messages().InsertTop(ctx, wsB, chB, adminB, clientID(), "b")
	must(t, err)
	_, err = st.Messages().RecordChange(ctx, wsB, chB, m.ID)
	must(t, err)
	if list, _ := st.Messages().Changes(ctx, wsA, 0, adminB, 10); len(list) != 0 {
		t.Fatalf("B's changes through A: %+v", list)
	}
	// B's pushed job and idle session survive A's cleanups
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: adminB, ChannelID: chB, MessageID: m.ID, RunAt: now}}))
	must(t, st.Notify().Pushed(ctx, model.JobKey{UserID: adminB, ChannelID: chB}, now))
	must(t, st.Notify().DropOld(ctx, wsA, now.Add(time.Hour)))
	if _, pushed, _ := st.Messages().ReadChannel(ctx, chB, adminB, 1<<40); !pushed {
		t.Fatal("A's DropOld took B's job")
	}
	must(t, st.Sessions().Create(ctx, adminB, []byte("b-token"), "ios", "phone"))
	must(t, st.Sessions().DropIdle(ctx, wsA, now.Add(time.Hour)))
	if _, _, err := st.Sessions().Lookup(ctx, []byte("b-token")); err != nil {
		t.Fatalf("A's DropIdle took B's session: %v", err)
	}
}

// The badge is unread dm messages plus unread mentions, muted channels left out.
func testBadge(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	carol := user(t, st, ws, "carol@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "mentions"))
	send := func(ch, by int64, mention ...int64) model.Message {
		t.Helper()
		m, err := st.Messages().InsertTop(ctx, ws, ch, by, clientID(), "x")
		must(t, err)
		must(t, st.Messages().AddMentions(ctx, m, mention, false))
		return m
	}
	muted := true
	dm, _, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d", admin, bob), admin, []int64{admin, bob})
	must(t, err)
	for range 3 {
		send(dm, admin) // 3 unread dm messages
	}
	quietDM, _, err := st.Channels().OpenDM(ctx, ws, fmt.Sprintf("%d:%d", bob, carol), carol, []int64{bob, carol})
	must(t, err)
	send(quietDM, carol)
	must(t, st.Channels().SetPrefs(ctx, quietDM, bob, nil, &muted)) // muted: not counted

	read := send(ch, admin, bob)
	_, _, err = st.Messages().ReadChannel(ctx, ch, bob, *read.Seq) // read: not counted
	must(t, err)
	send(ch, admin, bob) // 1 unread mention
	quiet, err := st.Channels().Create(ctx, ws, "public", "quiet", admin)
	must(t, err)
	must(t, st.Channels().AddMember(ctx, quiet, bob, "all"))
	send(quiet, admin, bob)
	must(t, st.Channels().SetPrefs(ctx, quiet, bob, nil, &muted))

	root := send(ch, admin)
	reply, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, admin, clientID(), "r")
	must(t, err)
	must(t, st.Messages().AddMentions(ctx, reply, []int64{bob}, false))
	must(t, st.Messages().Follow(ctx, root.ID, reply.ID, nil))
	must(t, st.Messages().BumpThread(ctx, reply)) // 1 unread thread mention

	if got, err := st.Notify().Badge(ctx, bob); err != nil || got != 5 {
		t.Fatalf("badge %d, want 3 dm + 1 mention + 1 thread mention: %v", got, err)
	}
	if got, _ := st.Notify().Badge(ctx, carol); got != 0 {
		t.Fatalf("carol's badge: %d", got)
	}
}

// An old message edited after a newer one comes after it in sync, with its last
// rev: a page that ends on the newer one must not skip the old one.
func testSyncPaging(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	old, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "old")
	must(t, err)
	_, err = st.Messages().RecordChange(ctx, ws, ch, old.ID)
	must(t, err)
	newer, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "newer")
	must(t, err)
	_, err = st.Messages().RecordChange(ctx, ws, ch, newer.ID)
	must(t, err)
	_, err = st.Messages().Edit(ctx, old.ID, "old, edited")
	must(t, err)
	_, err = st.Messages().RecordChange(ctx, ws, ch, old.ID)
	must(t, err)

	var got []int64
	var since int64
	for range 5 {
		page, err := st.Messages().Changes(ctx, ws, since, admin, 1)
		must(t, err)
		if len(page) == 0 {
			break
		}
		got = append(got, page[0].Message.ID)
		since = page[0].Rev
	}
	if !slices.Equal(got, []int64{newer.ID, old.ID}) {
		t.Fatalf("pages of one: %v, want %d then %d", got, newer.ID, old.ID)
	}
}

func testReminders(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob := user(t, st, ws, "bob@x.co")
	msg, err := st.Messages().InsertTop(ctx, ws, ch, bob, clientID(), "hi")
	must(t, err)

	// the bot: one per workspace, no login, not countable, not deactivatable.
	// A user with the address a bot could have does not block it.
	user(t, st, ws, "budgie@bot.invalid")
	bot, err := st.Users().Bot(ctx, ws)
	must(t, err)
	again, err := st.Users().Bot(ctx, ws)
	if err != nil || again.ID != bot.ID || !bot.Bot || bot.DisplayName != "Budgie" {
		t.Fatalf("bot: %+v %+v %v", bot, again, err)
	}
	other, _, _ := seed(t, st)
	if b2, _ := st.Users().Bot(ctx, other); b2.ID == bot.ID {
		t.Fatal("bot shared across workspaces")
	}
	if _, err := st.Users().Login(ctx, ""); !errors.Is(err, store.ErrNotFound) || bot.Email != "" {
		t.Fatalf("bot login: %v", err)
	}
	if n, _ := st.Users().CountActive(ctx, ws, []int64{bot.ID, bob}); n != 1 {
		t.Fatalf("bot counted: %d", n)
	}
	if err := st.Users().Deactivate(ctx, ws, bot.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bot deactivated: %v", err)
	}
	if err := st.Users().SetReset(ctx, ws, bot.ID, []byte("h"), time.Now().Add(time.Hour), 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bot reset: %v", err)
	}
	if list, _ := st.Users().List(ctx, ws); !slices.ContainsFunc(list, func(u model.User) bool { return u.Bot }) {
		t.Fatal("bot not in the list")
	}

	// only the bot writes in its dm
	dm, _, err := st.Channels().OpenDM(ctx, ws, "budgie", bot.ID, []int64{bot.ID, admin})
	must(t, err)
	if ok, _ := st.Channels().CanWrite(ctx, ws, dm, admin); ok {
		t.Fatal("user writes in the bot dm")
	}
	if ok, _ := st.Channels().CanWrite(ctx, ws, dm, bot.ID); !ok {
		t.Fatal("bot cannot write in its dm")
	}
	if ok, _ := st.Channels().CanWrite(ctx, ws, ch, admin); !ok {
		t.Fatal("channel not writable")
	}
	note, err := st.Messages().InsertTop(ctx, ws, dm, bot.ID, clientID(), "Reminder")
	must(t, err)
	must(t, st.Messages().SetRef(ctx, note.ID, msg.ID))
	if got, _ := st.Messages().Get(ctx, note.ID); got.RefID == nil || *got.RefID != msg.ID {
		t.Fatalf("ref: %v", got.RefID)
	}
	if got, _ := st.Messages().Get(ctx, msg.ID); got.RefID != nil {
		t.Fatalf("plain message has a ref: %v", *got.RefID)
	}
	if a, _ := st.Channels().Access(ctx, ws, ch, admin); a.Name != "general" {
		t.Fatalf("access name %q", a.Name)
	}

	now := time.Now()
	later, err := st.Reminders().Create(ctx, admin, msg.ID, now.Add(2*time.Hour))
	must(t, err)
	due, err := st.Reminders().Create(ctx, admin, msg.ID, now.Add(-time.Minute))
	must(t, err)
	bobs, err := st.Reminders().Create(ctx, bob, msg.ID, now.Add(-2*time.Minute))
	must(t, err)
	if later.State != "pending" || later.MessageID != msg.ID || !later.RemindAt.Equal(now.Add(2*time.Hour).Truncate(time.Millisecond)) {
		t.Fatalf("created: %+v", later)
	}
	if n, _ := st.Reminders().CountPending(ctx, admin); n != 2 {
		t.Fatalf("pending %d", n)
	}
	if list, _ := st.Reminders().List(ctx, admin, false); len(list) != 2 || list[0].ID != due.ID || list[1].ID != later.ID {
		t.Fatalf("open list: %+v", list)
	}
	if err := st.Reminders().Done(ctx, bob, later.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("done by someone else: %v", err)
	}
	if err := st.Reminders().Delete(ctx, bob, later.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete by someone else: %v", err)
	}

	list, err := st.Reminders().Due(ctx, now, 10)
	if err != nil || len(list) != 2 || list[0].ID != bobs.ID || list[1].ID != due.ID ||
		list[1].UserID != admin || list[1].WS != ws || list[1].MessageID != msg.ID || list[1].Deactivated {
		t.Fatalf("due: %+v %v", list, err)
	}
	must(t, st.Reminders().MarkSent(ctx, due.ID, now))
	if err := st.Reminders().MarkSent(ctx, due.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("sent twice: %v", err)
	}
	must(t, st.Users().Deactivate(ctx, ws, bob))
	if list, _ := st.Reminders().Due(ctx, now, 10); len(list) != 1 || !list[0].Deactivated {
		t.Fatalf("deactivated: %+v", list)
	}
	must(t, st.Reminders().Drop(ctx, bobs.ID))
	if list, _ := st.Reminders().Due(ctx, now, 10); len(list) != 0 {
		t.Fatalf("due after drop: %+v", list)
	}

	// done: a pending one never fires, a sent one closes
	must(t, st.Reminders().Done(ctx, admin, later.ID, now))
	if err := st.Reminders().Done(ctx, admin, later.ID, now); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("done twice: %v", err)
	}
	if list, _ := st.Reminders().Due(ctx, now.Add(3*time.Hour), 10); len(list) != 0 {
		t.Fatalf("done reminder still due: %+v", list)
	}
	if list, _ := st.Reminders().List(ctx, admin, false); len(list) != 1 || list[0].State != "sent" || list[0].SentAt == nil {
		t.Fatalf("open after done: %+v", list)
	}
	must(t, st.Reminders().Done(ctx, admin, due.ID, now.Add(time.Second)))
	if list, _ := st.Reminders().List(ctx, admin, true); len(list) != 2 || list[0].ID != due.ID || list[1].DoneAt == nil {
		t.Fatalf("done list: %+v", list)
	}

	gone, err := st.Reminders().Create(ctx, admin, msg.ID, now.Add(time.Hour))
	must(t, err)
	must(t, st.Reminders().Delete(ctx, admin, gone.ID))
	must(t, st.Reminders().DropOld(ctx, now.Add(-time.Hour)))
	if list, _ := st.Reminders().List(ctx, admin, true); len(list) != 2 {
		t.Fatalf("dropped too early: %+v", list)
	}
	must(t, st.Reminders().DropOld(ctx, now.Add(time.Hour)))
	if list, _ := st.Reminders().List(ctx, admin, true); len(list) != 0 {
		t.Fatalf("old ones left: %+v", list)
	}
	if n, _ := st.Reminders().CountPending(ctx, admin); n != 0 {
		t.Fatalf("pending left: %d", n)
	}
}

func diskKey(id int64) string { return fmt.Sprintf("%02x/%02x/%d", id&0xff, (id>>8)&0xff, id) }

func ids(files []model.StoredFile) []int64 {
	out := make([]int64, len(files))
	for i, f := range files {
		out[i] = f.ID
	}
	return out
}

func testCallLines(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	bob, carol := user(t, st, ws, "bob@x.co"), user(t, st, ws, "carol@x.co")
	must(t, st.Channels().AddMember(ctx, ch, bob, "all"))
	must(t, st.Channels().AddMember(ctx, ch, carol, "all"))
	cursor := func(u int64) int64 {
		t.Helper()
		c, err := st.Channels().Get(ctx, u, ch)
		must(t, err)
		return c.LastReadSeq
	}
	first, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "started")
	must(t, err)
	if _, _, err := st.Messages().ReadChannel(ctx, ch, bob, 1); err != nil {
		t.Fatal(err)
	}

	// who read everything still has; carol is behind and stays where she is
	const started = `{"event":"started","by":"1"}`
	line, err := st.Messages().InsertCall(ctx, ws, ch, admin, started, false)
	must(t, err)
	if line.Seq == nil || *line.Seq != 2 || line.Body != "" || string(line.Call) != started || line.ClientID == "" {
		t.Fatalf("line: %+v", line)
	}
	if cursor(admin) != 2 || cursor(bob) != 2 || cursor(carol) != 0 {
		t.Fatalf("cursors: %d %d %d", cursor(admin), cursor(bob), cursor(carol))
	}
	if got, _ := st.Messages().Get(ctx, first.ID); got.Call != nil {
		t.Fatalf("plain message has a call: %s", got.Call)
	}

	// a writer who is behind is not moved past what they did not read, and two lines
	// of one writer have their own client ids
	other, err := st.Messages().InsertCall(ctx, ws, ch, carol, started, false)
	must(t, err)
	again, err := st.Messages().InsertCall(ctx, ws, ch, carol, started, false)
	must(t, err)
	if other.ClientID == again.ClientID {
		t.Fatalf("same client id: %s", other.ClientID)
	}
	if cursor(carol) != 0 || cursor(bob) != 4 {
		t.Fatalf("cursors: carol %d, bob %d", cursor(carol), cursor(bob))
	}

	// a missed call moves only its writer
	missed, err := st.Messages().InsertCall(ctx, ws, ch, admin, `{"event":"ended","by":"1","missed":true}`, true)
	must(t, err)
	if cursor(admin) != 5 || cursor(bob) != 4 {
		t.Fatalf("after missed: admin %d, bob %d", cursor(admin), cursor(bob))
	}

	// no text, so no search finds it
	found, err := st.Messages().Search(ctx, admin, []string{"started"}, 1<<62, 10)
	if err != nil || len(found) != 1 || found[0].ID != first.ID {
		t.Fatalf("search: %v %v", found, err)
	}

	// a job goes back to a message that notifies: a missed call or a start does, an end does not
	now := time.Now()
	job := func(m model.Message) {
		t.Helper()
		must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: bob, ChannelID: ch, MessageID: m.ID, RunAt: now}}))
	}
	back := func(m model.Message) int64 {
		t.Helper()
		if _, err := st.Messages().Delete(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		list, err := st.Notify().Due(ctx, now.Add(time.Second), 10)
		must(t, err)
		if len(list) != 1 {
			t.Fatalf("jobs: %+v", list)
		}
		return list[0].MessageID
	}
	job(missed)
	plain, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
	must(t, err)
	job(plain)
	if got := back(plain); got != missed.ID {
		t.Fatalf("job went to %d, not the missed call %d", got, missed.ID)
	}
	must(t, st.Notify().Drop(ctx, model.JobKey{UserID: bob, ChannelID: ch}))
	before, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
	must(t, err)
	job(before)
	_, err = st.Messages().InsertCall(ctx, ws, ch, admin, `{"event":"ended","by":"1","seconds":5,"people":2}`, false)
	must(t, err)
	last, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
	must(t, err)
	job(last)
	if got := back(last); got != before.ID {
		t.Fatalf("job went to %d, past the line to %d", got, before.ID)
	}

	// the end of a call drops the jobs still waiting on its start, and only those
	must(t, st.Notify().Drop(ctx, model.JobKey{UserID: bob, ChannelID: ch}))
	start, err := st.Messages().InsertCall(ctx, ws, ch, admin, started, true)
	must(t, err)
	if cursor(bob) == *start.Seq {
		t.Fatal("an unread line moved bob")
	}
	job(start)
	must(t, st.Notify().UpsertJobs(ctx, []model.Job{{UserID: carol, ChannelID: ch, MessageID: last.ID, RunAt: now}}))
	must(t, st.Notify().DropCallPending(ctx, ch))
	list, err := st.Notify().Due(ctx, now.Add(time.Second), 10)
	must(t, err)
	if len(list) != 1 || list[0].UserID != carol {
		t.Fatalf("jobs after the end: %+v", list)
	}
}

// Every new row gets an app made id: above 1<<40 and above the table's row before.
// Each insert of a table is used once at least.
func testIDs(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	root, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "root")
	must(t, err)
	n := 0
	token := func() []byte { n++; return fmt.Appendf(nil, "ids-%d", n) }
	newID := func(id int64, err error) int64 {
		t.Helper()
		must(t, err)
		return id
	}
	tables := map[string][]func() int64{
		"workspaces": {
			func() int64 { return newID(st.Workspaces().Create(ctx, "a")) },
			func() int64 { return newID(st.Workspaces().Create(ctx, "b")) },
		},
		"users": {
			func() int64 { return user(t, st, ws, string(token())+"@x.co") },
			func() int64 { u, err := st.Users().Bot(ctx, ws); return newID(u.ID, err) },
			func() int64 { return user(t, st, ws, string(token())+"@x.co") },
			func() int64 {
				h, err := st.Channels().CreateHook(ctx, ws, ch, "hook", token(), nil, admin)
				return newID(h.UserID, err)
			},
		},
		"sessions": {
			func() int64 {
				h := token()
				must(t, st.Sessions().Create(ctx, admin, h, "web", ""))
				se, _, err := st.Sessions().Lookup(ctx, h)
				return newID(se.ID, err)
			},
		},
		"invites": {
			func() int64 {
				h := token()
				must(t, st.Invites().Create(ctx, ws, h, "member", nil, admin, time.Now().Add(time.Hour)))
				in, err := st.Invites().Use(ctx, h, time.Now())
				return newID(in.ID, err)
			},
		},
		"channels": {
			func() int64 { return newID(st.Channels().Create(ctx, ws, "private", string(token()), admin)) },
			func() int64 {
				id, _, err := st.Channels().OpenDM(ctx, ws, string(token()), admin, []int64{admin})
				return newID(id, err)
			},
		},
		"messages": {
			func() int64 {
				m, err := st.Messages().InsertTop(ctx, ws, ch, admin, clientID(), "x")
				return newID(m.ID, err)
			},
			func() int64 {
				m, err := st.Messages().InsertReply(ctx, ws, ch, root.ID, admin, clientID(), "x")
				return newID(m.ID, err)
			},
			func() int64 {
				m, err := st.Messages().InsertCall(ctx, ws, ch, admin, `{"event":"started"}`, false)
				return newID(m.ID, err)
			},
		},
		"files": {
			func() int64 {
				f, err := st.Files().Reserve(ctx, ws, admin, "attachment", "a", "text/plain", 1, 0, "disk", diskKey)
				return newID(f.ID, err)
			},
		},
		"user_keys": {
			func() int64 { return newID(st.Keys().Add(ctx, admin, "box", "sign", "l")) },
		},
		"reminders": {
			func() int64 {
				r, err := st.Reminders().Create(ctx, admin, root.ID, time.Now().Add(time.Hour))
				return newID(r.ID, err)
			},
		},
		"webhooks": {
			func() int64 {
				h, err := st.Channels().CreateHook(ctx, ws, ch, "hook", token(), nil, admin)
				return newID(h.ID, err)
			},
		},
	}
	// the bot is made once; any other insert runs twice
	for name, inserts := range tables {
		if name != "users" {
			inserts = append(inserts, inserts...)
		}
		var prev int64
		for _, insert := range inserts {
			id := insert()
			if id <= 1<<40 || id <= prev {
				t.Errorf("%s: id %d after %d", name, id, prev)
			}
			prev = id
		}
	}
	// ids grow across tables too, in the order the rows were written
	a, _ := st.Workspaces().Create(ctx, "c")
	b := user(t, st, ws, "ids3@x.co")
	if b <= a {
		t.Errorf("user %d after workspace %d", b, a)
	}
}

// revs count per workspace, from 1, one per message of a change.
func testRevs(t *testing.T, st store.Store) {
	wsA, adminA, chA := seed(t, st)
	wsB, adminB, chB := seed(t, st)
	ma, err := st.Messages().InsertTop(ctx, wsA, chA, adminA, clientID(), "a")
	must(t, err)
	mb, err := st.Messages().InsertTop(ctx, wsB, chB, adminB, clientID(), "b")
	must(t, err)
	record := func(ws, ch int64, ids ...int64) int64 {
		t.Helper()
		rev, err := st.Messages().RecordChange(ctx, ws, ch, ids...)
		must(t, err)
		return rev
	}
	got := []int64{record(wsA, chA, ma.ID), record(wsB, chB, mb.ID), record(wsA, chA, ma.ID),
		record(wsA, chA, ma.ID, ma.ID), record(wsB, chB, mb.ID), record(wsA, chA)}
	if want := []int64{1, 1, 2, 4, 2, 0}; !slices.Equal(got, want) {
		t.Fatalf("revs %v, want %v", got, want)
	}
	for _, c := range []struct{ ws, oldest, newest int64 }{{wsA, 1, 4}, {wsB, 1, 2}} {
		if old, newest, err := st.Messages().ChangeRange(ctx, c.ws); err != nil || *old != c.oldest || *newest != c.newest {
			t.Fatalf("range of %d: %v %v %v", c.ws, *old, *newest, err)
		}
	}
	// a page of one workspace never holds the other's changes
	list, err := st.Messages().Changes(ctx, wsB, 0, adminB, 10)
	must(t, err)
	if len(list) != 1 || list[0].Rev != 2 || list[0].Message.ID != mb.ID {
		t.Fatalf("changes of b: %+v", list)
	}
}

func testWebhooks(t *testing.T, st store.Store) {
	ws, admin, ch := seed(t, st)
	other, otherAdmin, otherCh := seed(t, st)
	budgie, err := st.Users().Bot(ctx, ws)
	must(t, err)

	secret := "s"
	a, err := st.Channels().CreateHook(ctx, ws, ch, "GitHub", []byte("ha"), &secret, admin)
	must(t, err)
	b, err := st.Channels().CreateHook(ctx, ws, ch, "Sentry", []byte("hb"), nil, admin)
	must(t, err)
	if a.WorkspaceID != ws || a.ChannelID != ch || a.Name != "GitHub" || a.Secret == nil || *a.Secret != "s" ||
		a.CreatedBy != admin || a.CreatedAt.IsZero() || b.Secret != nil {
		t.Fatalf("created: %+v %+v", a, b)
	}
	// budgie stays the one bot Bot returns
	if got, err := st.Users().Bot(ctx, ws); err != nil || got.ID != budgie.ID || got.DisplayName != "Budgie" {
		t.Fatalf("bot with webhooks: %+v %v", got, err)
	}
	ua, err1 := st.Users().Get(ctx, a.UserID)
	ub, err2 := st.Users().Get(ctx, b.UserID)
	if err1 != nil || err2 != nil || !ua.Bot || !ub.Bot || ua.ID == ub.ID || ua.ID == budgie.ID || ub.ID == budgie.ID {
		t.Fatalf("webhook users: %+v %+v %v %v", ua, ub, err1, err2)
	}
	if n, _ := st.Users().CountActive(ctx, ws, []int64{admin, a.UserID, b.UserID}); n != 1 {
		t.Fatalf("active with webhook users: %d", n)
	}
	if _, err := st.Users().Login(ctx, ua.Email); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("login as a webhook %q: %v", ua.Email, err)
	}

	if got, err := st.Channels().Hook(ctx, []byte("ha")); err != nil || got.ID != a.ID || got.UserID != a.UserID || got.Name != "GitHub" {
		t.Fatalf("hook: %+v %v", got, err)
	}
	must(t, st.Channels().SetHookToken(ctx, ws, a.ID, []byte("ha2")))
	if _, err := st.Channels().Hook(ctx, []byte("ha")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("old token: %v", err)
	}
	if got, err := st.Channels().Hook(ctx, []byte("ha2")); err != nil || got.ID != a.ID {
		t.Fatalf("new token: %+v %v", got, err)
	}

	// another workspace cannot touch them
	if err := st.Channels().SetHookToken(ctx, other, a.ID, []byte("x")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("token from another workspace: %v", err)
	}
	if err := st.Channels().DeleteHook(ctx, other, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete from another workspace: %v", err)
	}
	if got, err := st.Channels().Hook(ctx, []byte("ha2")); err != nil || got.ID != a.ID {
		t.Fatalf("after another workspace tried: %+v %v", got, err)
	}
	c, err := st.Channels().CreateHook(ctx, other, otherCh, "Other", []byte("hc"), nil, otherAdmin)
	must(t, err)
	// a webhook made before budgie does not become budgie either
	if got, err := st.Users().Bot(ctx, other); err != nil || got.ID == c.UserID || got.DisplayName != "Budgie" || got.Email != "" {
		t.Fatalf("bot after a webhook: %+v %v", got, err)
	}
	if list, _ := st.Channels().Hooks(ctx, ws); len(list) != 2 || list[0].ID != a.ID || list[1].ID != b.ID || list[1].Name != "Sentry" {
		t.Fatalf("hooks: %+v", list)
	}
	if list, _ := st.Channels().Hooks(ctx, other); len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("other hooks: %+v", list)
	}

	// an update renames the bot user; nil takes the secret off
	ch2, err := st.Channels().Create(ctx, ws, "public", "ci", admin)
	must(t, err)
	must(t, st.Channels().UpdateHook(ctx, ws, b.ID, ch2, "Sentry prod", &secret))
	must(t, st.Channels().UpdateHook(ctx, ws, a.ID, ch, "GitHub", nil))
	if got, err := st.Channels().Hook(ctx, []byte("hb")); err != nil || got.ChannelID != ch2 || got.Name != "Sentry prod" ||
		got.Secret == nil || *got.Secret != "s" {
		t.Fatalf("updated: %+v %v", got, err)
	}
	if got, _ := st.Channels().Hook(ctx, []byte("ha2")); got.Secret != nil {
		t.Fatalf("secret not taken off: %+v", got)
	}
	if err := st.Channels().UpdateHook(ctx, other, a.ID, ch, "x", nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update from another workspace: %v", err)
	}
	if u, _ := st.Users().Get(ctx, a.UserID); u.DisplayName != "GitHub" {
		t.Fatalf("another workspace renamed the bot: %+v", u)
	}

	// the user stays, so old messages keep the name
	must(t, st.Channels().DeleteHook(ctx, ws, a.ID))
	if _, err := st.Channels().Hook(ctx, []byte("ha2")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted hook: %v", err)
	}
	if list, _ := st.Channels().Hooks(ctx, ws); len(list) != 1 || list[0].ID != b.ID {
		t.Fatalf("hooks after delete: %+v", list)
	}
	if u, err := st.Users().Get(ctx, a.UserID); err != nil || u.DisplayName != "GitHub" || !u.Bot {
		t.Fatalf("user of a deleted hook: %+v %v", u, err)
	}
	if err := st.Channels().DeleteHook(ctx, ws, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	if acc, err := st.Channels().Access(ctx, ws, ch, admin); err != nil || acc.Archived {
		t.Fatalf("live channel: %+v %v", acc, err)
	}
}
