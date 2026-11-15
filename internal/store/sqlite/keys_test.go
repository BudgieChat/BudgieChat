package sqlite_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
)

// a recovery gives back only copies that were sealed to the member in the first place.
func TestRecoveryOnlyOriginalCopies(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	mk := func(email string) int64 {
		u, err := db.Users().Create(ctx, ws, email, "U", "", "x", "member")
		if err != nil {
			t.Fatal(err)
		}
		return u.ID
	}
	bob, carol := mk("bob@x.co"), mk("carol@x.co")
	key := func(u int64) int64 {
		k, err := db.Keys().Add(ctx, u, "b", "s", "l")
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	ak, bk, ck := key(ada), key(bob), key(carol)
	for name, members := range map[string][]int64{"1:1 dm": {ada, bob}, "group dm": {ada, bob, carol}} {
		dm, _, err := db.Channels().OpenDM(ctx, ws, fmt.Sprint(name, members), ada, members)
		if err != nil {
			t.Fatal(err)
		}
		keyOf := map[int64]int64{ada: ak, bob: bk, carol: ck}
		msg := func(sender int64, to ...int64) int64 {
			m, err := db.Messages().InsertTop(ctx, ws, dm, sender, fmt.Sprintf("00000000-0000-4000-8000-%012d", cid.Add(1)), "")
			if err != nil {
				t.Fatal(err)
			}
			var ks []model.MessageKey
			for _, u := range to {
				if u != sender && !contains(members, u) {
					continue
				}
				ks = append(ks, model.MessageKey{UserID: u, Kid: keyOf[u], Enc: "e"})
			}
			if err := db.Messages().SetE2E(ctx, m.ID, "{}", ks); err != nil {
				t.Fatal(err)
			}
			return m.ID
		}
		holder := ada
		withBob := []int64{ada, bob}
		withoutBob := []int64{ada}
		if len(members) == 3 {
			withBob, withoutBob = append(withBob, carol), append(withoutBob, carol)
		}
		m1 := msg(ada, withBob...)       // bob was there
		m3 := msg(bob, withBob...)       // bob's own message
		m2 := msg(ada, withoutBob...)    // bob was off: no copy for him
		m4 := msg(holder, withoutBob...) // same, a second one

		_ = m4
		if _, err := db.DB().Exec("UPDATE messages SET created_at = created_at WHERE id = ?", m1); err != nil {
			t.Fatal(err)
		}
		// bob lost his key
		if err := db.Keys().Relock(ctx, bob, nil); err != nil {
			t.Fatal(err)
		}
		nk, _ := db.Keys().Add(ctx, bob, "b2", "s2", "l2")
		held, err := db.Keys().Held(ctx, dm, holder, bob, nk, 0, 50)
		if err != nil {
			t.Fatal(err)
		}
		got := map[int64]bool{}
		for _, m := range held {
			got[m.ID] = true
		}
		if !got[m1] || !got[m3] || got[m2] || got[m4] || len(got) != 2 {
			t.Fatalf("%s held: %v (m1=%d m3=%d m2=%d m4=%d)", name, got, m1, m3, m2, m4)
		}
		// the holder's client sends back everything it has: junk ids included
		n, err := db.Keys().AddMessageKeys(ctx, dm, bob, nk, holder, map[int64]string{m1: "x1", m2: "x2", m3: "x3", m4: "x4", 999999: "zz"})
		if err != nil || n != 2 {
			t.Fatalf("%s added %d %v", name, n, err)
		}
		var rows int
		db.DB().QueryRow("SELECT count(*) FROM message_keys WHERE user_id = ? AND kid = ? AND message_id IN (?, ?)", bob, nk, m2, m4).Scan(&rows)
		if rows != 0 {
			t.Fatalf("%s copies for messages bob never had: %d", name, rows)
		}
		db.DB().QueryRow("SELECT count(*) FROM message_keys WHERE user_id = ? AND kid = ?", bob, nk).Scan(&rows)
		if rows != 2 {
			t.Fatalf("%s rows at the new kid: %d", name, rows)
		}
		// a second reset: the original copy of the first kid is still there
		db.Keys().Relock(ctx, bob, nil)
		nk2, _ := db.Keys().Add(ctx, bob, "b3", "s3", "l3")
		held, _ = db.Keys().Held(ctx, dm, holder, bob, nk2, 0, 50)
		if len(held) != 2 {
			t.Fatalf("%s second recovery: %d", name, len(held))
		}
		if n, _ := db.Keys().AddMessageKeys(ctx, dm, bob, nk2, holder, map[int64]string{m1: "y1", m3: "y3", m2: "y2"}); n != 2 {
			t.Fatalf("%s added %d", name, n)
		}
		// a member that never was in the dm gets nothing from Held
		if h, _ := db.Keys().Held(ctx, dm, holder, carol+1000, nk2, 0, 50); len(h) != 0 {
			t.Fatalf("%s stranger: %d", name, len(h))
		}
	}
}

var cid atomic.Int64

func contains(s []int64, v int64) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
