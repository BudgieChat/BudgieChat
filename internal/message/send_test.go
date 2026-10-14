package message

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"database/sql"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

// ints reads one int column of every row.
func ints(t *testing.T, db *sqlite.Store, query string, args ...any) []int64 {
	t.Helper()
	rows, err := db.DB().Query(query, args...)
	if err != nil {
		t.Fatal(err)
	}
	return scanInts(t, rows)
}

func scanInts(t *testing.T, rows *sql.Rows) []int64 {
	t.Helper()
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// fixture makes a workspace with an admin who is in n public channels.
func fixture(t *testing.T, n int) (*Handler, *sqlite.Store, auth.Session, []int64) {
	t.Helper()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	var ids []int64
	for i := range n {
		id, err := db.Channels().Create(ctx, ws, "public", fmt.Sprint("c", i), admin)
		if err == nil {
			err = db.Channels().AddMember(ctx, id, admin, "mentions")
		}
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	hub := realtime.NewHub(func(int64) {}, func(int64) time.Duration { return 15 * time.Minute })
	st, err := settings.Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	return &Handler{st: db, hub: hub, settings: st}, db, auth.Session{UserID: admin, WorkspaceID: ws, Role: "admin"}, ids
}

func TestConcurrentSends(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 2)

	// a reader that must never see a hole in revs: a later rev visible before an
	// earlier one would let a sync cursor skip the earlier change for good
	stop := make(chan struct{})
	holes := make(chan string, 1)
	go func() {
		for {
			select {
			case <-stop:
				close(holes)
				return
			default:
			}
			rows, err := db.DB().Query("SELECT rev FROM changes ORDER BY rev")
			if err != nil {
				continue // the connection is shared with the writers, a busy moment is fine
			}
			revs := scanInts(t, rows)
			for i, rev := range revs {
				if rev != revs[0]+int64(i) {
					holes <- fmt.Sprint(revs)
					close(holes)
					return
				}
			}
		}
	}()

	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 40 {
		wg.Go(func() {
			if _, _, _, err := h.send(ctx, s, channels[i%2], 0, uuid(), "hi", nil); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(stop)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if hole, ok := <-holes; ok {
		t.Fatalf("revs with a hole: %s", hole)
	}

	for _, ch := range channels {
		seqs := ints(t, db, "SELECT seq FROM messages WHERE channel_id = ? ORDER BY seq", ch)
		want := make([]int64, 20)
		for i := range want {
			want[i] = int64(i + 1)
		}
		var last int64
		db.DB().QueryRow("SELECT last_seq FROM channels WHERE id = ?", ch).Scan(&last)
		if !slices.Equal(seqs, want) || last != 20 {
			t.Fatalf("channel %d: seqs %v, last_seq %d", ch, seqs, last)
		}
	}
	var n int
	db.DB().QueryRow("SELECT count(*) FROM changes").Scan(&n)
	if n != 40 {
		t.Fatalf("changes rows: %d", n)
	}
}

func TestSendIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 1)
	id := uuid()

	// retries at the same time: one message, no lost seq
	var wg sync.WaitGroup
	results := make(chan Message, 5)
	created := make(chan bool, 5)
	for range 5 {
		wg.Go(func() {
			m, rev, _, err := h.send(ctx, s, channels[0], 0, id, "once", nil)
			if err != nil {
				t.Error(err)
				return
			}
			results <- m
			created <- rev != 0
		})
	}
	wg.Wait()
	close(results)
	close(created)
	var ids []int64
	for m := range results {
		ids = append(ids, m.ID)
	}
	news := 0
	for c := range created {
		if c {
			news++
		}
	}
	if len(slices.Compact(ids)) != 1 || news != 1 {
		t.Fatalf("ids %v, created %d times", ids, news)
	}

	m, rev, _, err := h.send(ctx, s, channels[0], 0, uuid(), "next", nil)
	if err != nil || rev == 0 || *m.Seq != 2 {
		t.Fatalf("next message: %+v %v %v", m, rev, err)
	}
	var n int
	db.DB().QueryRow("SELECT count(*) FROM changes").Scan(&n)
	if n != 2 {
		t.Fatalf("changes rows: %d", n)
	}
}

func TestSendNeedsMembership(t *testing.T) {
	t.Parallel()
	h, _, s, channels := fixture(t, 1)
	s.UserID = 999999
	if _, _, _, err := h.send(context.Background(), s, channels[0], 0, uuid(), "hi", nil); err != errCannotWrite {
		t.Fatalf("got %v", err)
	}
}

func TestSendWritesMentions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, channels := fixture(t, 1)
	var member, outsider, coder int64
	for _, u := range []struct {
		id    *int64
		email string
		join  bool
	}{{&member, "m@x.co", true}, {&outsider, "o@x.co", false}, {&coder, "c@x.co", true}} {
		user, err := db.Users().Create(ctx, s.WorkspaceID, u.email, "U", "x", "member")
		*u.id = user.ID
		if err == nil && u.join {
			err = db.Channels().AddMember(ctx, channels[0], *u.id, "mentions")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	mentioned := func(m Message) []int64 {
		return ints(t, db, "SELECT user_id FROM mentions WHERE message_id = ? AND seq = ? AND root_id IS NULL ORDER BY user_id", m.ID, *m.Seq)
	}

	// members only, never the writer, never inside code
	body := fmt.Sprintf("<@%d> <@%d> <@%d> <@%d>\n```\n<@%d>\n```", member, member, outsider, s.UserID, coder)
	m, _, _, err := h.send(ctx, s, channels[0], 0, uuid(), body, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := mentioned(m); !slices.Equal(got, []int64{member}) {
		t.Fatalf("mentions: %v", got)
	}
	m, _, _, _ = h.send(ctx, s, channels[0], 0, uuid(), "<!channel> lunch", nil)
	if got := mentioned(m); !slices.Equal(got, []int64{member, coder}) {
		t.Fatalf("channel mention: %v", got)
	}
	m, _, _, _ = h.send(ctx, s, channels[0], 0, uuid(), "no one", nil)
	if got := mentioned(m); len(got) != 0 {
		t.Fatalf("no mention: %v", got)
	}
}
