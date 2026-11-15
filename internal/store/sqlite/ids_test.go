package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/id"
	"github.com/budgiechat/budgiechat/store"
)

var testUUID atomic.Int64

func newClientID() string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", testUUID.Add(1)) }

// Many writers at once: ids still grow in commit order, so a page by id and
// the sync log by rev show messages in the same order.
func TestIDsFollowCommitOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// insert_log keeps the order rows reach messages, from the writer itself
	if _, err := s.w.ExecContext(ctx, `CREATE TABLE insert_log (n INTEGER PRIMARY KEY AUTOINCREMENT, message_id INTEGER NOT NULL);
		CREATE TRIGGER insert_log_ai AFTER INSERT ON messages BEGIN INSERT INTO insert_log (message_id) VALUES (new.id); END`); err != nil {
		t.Fatal(err)
	}
	ws, err := s.Workspaces().Create(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.Users().Create(ctx, ws, "a@x.co", "A", "", "x", "admin")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := s.Channels().Create(ctx, ws, "public", "general", u.ID)
	if err != nil {
		t.Fatal(err)
	}
	var roots []int64
	for range 4 {
		m, err := s.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "root")
		if err == nil {
			_, err = s.Messages().RecordChange(ctx, ws, ch, m.ID)
		}
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, m.ID)
	}

	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 20 {
				root := roots[(g+i)%len(roots)]
				var err error
				switch i % 4 {
				case 0: // as send does: insert and change in one transaction
					err = s.Tx(ctx, func(tx store.Store) error {
						m, err := tx.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "top")
						if err == nil {
							_, err = tx.Messages().RecordChange(ctx, ws, ch, m.ID)
						}
						return err
					})
				case 1:
					err = s.Tx(ctx, func(tx store.Store) error {
						m, err := tx.Messages().InsertReply(ctx, ws, ch, root, u.ID, newClientID(), "reply")
						if err == nil {
							_, err = tx.Messages().RecordChange(ctx, ws, ch, m.ID, root)
						}
						return err
					})
				case 2: // the store's own transaction
					_, err = s.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "top")
				case 3:
					_, err = s.Messages().InsertReply(ctx, ws, ch, root, u.ID, newClientID(), "reply")
				}
				if err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()

	inOrder := func(what string, ids []int64) {
		t.Helper()
		for i := 1; i < len(ids); i++ {
			if ids[i] <= ids[i-1] {
				t.Fatalf("%s: id %d after %d (at %d of %d)", what, ids[i], ids[i-1], i, len(ids))
			}
		}
	}
	// each message's first change is its insert; by rev the ids grow
	byRev, err := query(ctx, s.r, scanInt, `SELECT message_id FROM changes WHERE workspace_id = ?
		GROUP BY message_id ORDER BY min(rev)`, ws)
	if err != nil || len(byRev) != 4+16*10 {
		t.Fatalf("changes: %d %v", len(byRev), err)
	}
	inOrder("by rev", byRev)
	byInsert, err := query(ctx, s.r, scanInt, "SELECT message_id FROM insert_log ORDER BY n")
	if err != nil || len(byInsert) != 4+16*20 {
		t.Fatalf("insert log: %d %v", len(byInsert), err)
	}
	inOrder("by insert", byInsert)
	// a thread page by id is its replies in insert order
	for _, root := range roots {
		replies, err := s.Messages().Replies(ctx, root, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]int64, len(replies))
		for i, r := range replies {
			got[i] = r.ID
		}
		want, err := query(ctx, s.r, scanInt, `SELECT l.message_id FROM insert_log l JOIN messages m ON m.id = l.message_id
			WHERE m.parent_id = ? ORDER BY l.n`, root)
		if err != nil || len(want) == 0 || !slices.Equal(got, want) {
			t.Fatalf("thread %d: by id %v, by insert %v %v", root, got, want, err)
		}
	}
}

// The ids of a reopened store start above the largest id of every id table,
// whichever table holds it.
func TestIDsSeedFromEveryTable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "budgie.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// a row in each id table
	ws, err := s.Workspaces().Create(ctx, "a")
	must(t, err)
	u, err := s.Users().Create(ctx, ws, "a@x.co", "A", "", "x", "admin")
	must(t, err)
	must(t, s.Sessions().Create(ctx, u.ID, []byte("tok"), "web", ""))
	must(t, s.Invites().Create(ctx, ws, []byte("inv"), "member", nil, u.ID, time.Now().Add(time.Hour)))
	ch, err := s.Channels().Create(ctx, ws, "public", "general", u.ID)
	must(t, err)
	m, err := s.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "x")
	must(t, err)
	_, err = s.Files().Reserve(ctx, ws, u.ID, "attachment", "a", "text/plain", 1, 0, "disk", func(id int64) string { return fmt.Sprint(id) })
	must(t, err)
	_, err = s.Keys().Add(ctx, u.ID, "box", "sign", "l")
	must(t, err)
	_, err = s.Reminders().Create(ctx, u.ID, m.ID, time.Now().Add(time.Hour))
	must(t, err)
	s.Close()

	// ids a clock ten years ahead would give; each table's is larger than the one before
	far := (time.Now().AddDate(10, 0, 0).UnixMilli() - id.Epoch) << 22
	// spelled out, not idTables: the list is what is under test
	for i, table := range []string{"workspaces", "users", "sessions", "invites", "channels", "messages", "files", "user_keys", "reminders"} {
		top := far + int64(i)<<22
		raw, err := sql.Open("sqlite3", path)
		must(t, err)
		raw.SetMaxOpenConns(1)
		_, err = raw.ExecContext(ctx, "PRAGMA foreign_keys = off")
		must(t, err)
		_, err = raw.ExecContext(ctx, "UPDATE "+table+" SET id = ? WHERE id = (SELECT max(id) FROM "+table+")", top)
		must(t, err)
		raw.Close()

		s, err := Open(ctx, path)
		must(t, err)
		// a row of another table
		var got int64
		if table == "workspaces" {
			// the only workspace, so its id is top now
			nu, err := s.Users().Create(ctx, top, "b@x.co", "B", "", "x", "member")
			must(t, err)
			got = nu.ID
		} else {
			got, err = s.Workspaces().Create(ctx, table)
			must(t, err)
		}
		s.Close()
		if got <= top {
			t.Errorf("%s holds %d, a new row of another table got %d", table, top, got)
		}
	}
}

// newID takes the writer's order only inside a transaction; outside one it panics.
func TestNewIDOutsideTx(t *testing.T) {
	t.Parallel()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("newID outside a transaction did not panic")
		}
	}()
	s.newID()
}

// A failed write takes no rev and leaves no row; the ids it took are just skipped.
func TestFailedWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "budgie.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ws, err := s.Workspaces().Create(ctx, "a")
	must(t, err)
	u, err := s.Users().Create(ctx, ws, "a@x.co", "A", "", "x", "admin")
	must(t, err)
	ch, err := s.Channels().Create(ctx, ws, "public", "general", u.ID)
	must(t, err)
	root, err := s.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "root")
	must(t, err)

	if _, err := s.Messages().RecordChange(ctx, ws+1, ch, root.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("change of a missing workspace: %v", err)
	}
	if _, err := s.Messages().InsertReply(ctx, ws, ch, root.ID, u.ID, root.ClientID, "again"); !errors.Is(err, store.ErrConflict) {
		t.Errorf("reply with a used client id: %v", err)
	}
	if _, err := s.Reminders().Create(ctx, u.ID, root.ID+1, time.Now()); err == nil {
		t.Error("reminder of a missing message")
	}
	if _, err := s.Users().Bot(ctx, ws+1); err == nil {
		t.Error("bot of a missing workspace")
	}
	var changes, messages, reminders, users int
	must(t, s.r.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM changes), (SELECT count(*) FROM messages),
		(SELECT count(*) FROM reminders), (SELECT count(*) FROM users)`).Scan(&changes, &messages, &reminders, &users))
	if changes != 0 || messages != 1 || reminders != 0 || users != 1 {
		t.Fatalf("rows left: changes %d, messages %d, reminders %d, users %d", changes, messages, reminders, users)
	}
	next, err := s.Messages().InsertTop(ctx, ws, ch, u.ID, newClientID(), "next")
	must(t, err)
	if next.ID <= root.ID {
		t.Fatalf("id %d after %d", next.ID, root.ID)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
