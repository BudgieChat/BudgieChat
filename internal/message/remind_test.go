package message

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// gapStore, gap'i bir sonraki Tx'ten hemen önce bir kez çalıştırır:
// fire'ın ilk okuması ile guard'ın arasına denk gelir.
type gapStore struct {
	store.Store
	gap func()
}

func (s *gapStore) Tx(ctx context.Context, f func(tx store.Store) error) error {
	if gap := s.gap; gap != nil {
		s.gap = nil
		gap()
	}
	return s.Store.Tx(ctx, f)
}

// Metin ilk okumadan sonra değiştiyse eski metin gitmez, sonraki tick yenisini yollar.
func TestFireTextChanged(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for name, tc := range map[string]struct {
		gap  func(db *sqlite.Store, r model.DueReminder) error
		want string
	}{
		"deleted": {
			func(db *sqlite.Store, r model.DueReminder) error {
				_, err := db.Messages().Delete(ctx, r.MessageID)
				return err
			},
			"Reminder: the message was deleted.",
		},
		"no access": {
			func(db *sqlite.Store, r model.DueReminder) error {
				m, err := db.Messages().Get(ctx, r.MessageID)
				if err != nil {
					return err
				}
				return db.Channels().RemoveMember(ctx, m.ChannelID, r.UserID)
			},
			"Reminder: you no longer have access to that message.",
		},
		// ref aynı kalır, sadece body değişir
		"renamed": {
			func(db *sqlite.Store, r model.DueReminder) error {
				m, err := db.Messages().Get(ctx, r.MessageID)
				if err != nil {
					return err
				}
				_, err = db.DB().Exec("UPDATE channels SET name = 'renamed' WHERE id = ?", m.ChannelID)
				return err
			},
			"Reminder: a message from you in #renamed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, db, s, _ := fixture(t, 0)
			ch, err := db.Channels().Create(ctx, s.WorkspaceID, "private", "secret", s.UserID)
			if err == nil {
				err = db.Channels().AddMember(ctx, ch, s.UserID, "mentions")
			}
			if err != nil {
				t.Fatal(err)
			}
			m, _, _, err := h.send(ctx, s, ch, 0, uuid(), "lunch", nil, nil, false, false)
			if err != nil {
				t.Fatal(err)
			}
			rem, err := db.Reminders().Create(ctx, s.UserID, m.ID, time.Now().Add(-time.Second))
			if err != nil {
				t.Fatal(err)
			}
			r := model.DueReminder{ID: rem.ID, UserID: s.UserID, MessageID: m.ID, WS: s.WorkspaceID}
			posted := func() []string {
				t.Helper()
				rows, err := db.DB().Query("SELECT m.body FROM messages m JOIN users u ON u.id = m.user_id WHERE u.bot")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				var out []string
				for rows.Next() {
					var body string
					if err := rows.Scan(&body); err != nil {
						t.Fatal(err)
					}
					out = append(out, body)
				}
				return out
			}

			h.st = &gapStore{Store: db, gap: func() {
				if err := tc.gap(db, r); err != nil {
					t.Error(err)
				}
			}}
			if err := h.fire(ctx, r, time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := posted(); len(got) != 0 {
				t.Fatalf("stale text posted: %q", got)
			}
			if left := ints(t, db, "SELECT id FROM reminders WHERE id = ? AND state = 'pending'", r.ID); len(left) != 1 {
				t.Fatal("reminder is not pending for the next tick")
			}

			if err := h.fire(ctx, r, time.Now()); err != nil {
				t.Fatal(err)
			}
			if got := posted(); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("next tick posted %q, want %q", got, tc.want)
			}
			if sent := ints(t, db, "SELECT id FROM reminders WHERE id = ? AND state = 'sent'", r.ID); len(sent) != 1 {
				t.Fatal("not marked sent")
			}
		})
	}
}

// A reminder closed, cancelled or whose user went away after Due read it is
// not posted: fire looks again inside the write.
func TestFireChecksAgain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, db, s, chs := fixture(t, 1)
	m, _, _, err := h.send(ctx, s, chs[0], 0, uuid(), "lunch", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := db.Users().Create(ctx, s.WorkspaceID, "bob@x.co", "Bob", "", "x", "member")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Second)
	posted := func() int {
		return len(ints(t, db, "SELECT m.id FROM messages m JOIN users u ON u.id = m.user_id WHERE u.bot"))
	}
	due := func(user int64) model.DueReminder {
		t.Helper()
		r, err := db.Reminders().Create(ctx, user, m.ID, past)
		if err != nil {
			t.Fatal(err)
		}
		return model.DueReminder{ID: r.ID, UserID: user, MessageID: m.ID, WS: s.WorkspaceID}
	}

	cancelled := due(s.UserID)
	if err := db.Reminders().Delete(ctx, s.UserID, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	closed := due(s.UserID)
	if err := db.Reminders().Done(ctx, s.UserID, closed.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	gone := due(bob.ID)
	if err := db.Users().Deactivate(ctx, s.WorkspaceID, bob.ID); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]model.DueReminder{"cancelled": cancelled, "done": closed, "deactivated": gone} {
		if err := h.fire(ctx, r, time.Now()); err != nil || posted() != 0 {
			t.Fatalf("%s: posted %d, %v", name, posted(), err)
		}
	}
	// the deactivated one stays for the next tick, which drops it
	if left := ints(t, db, "SELECT id FROM reminders WHERE id = ? AND state = 'pending'", gone.ID); len(left) != 1 {
		t.Fatalf("deactivated reminder: %v", left)
	}

	// one still pending is posted and marked in the same write
	ok := due(s.UserID)
	if err := h.fire(ctx, ok, time.Now()); err != nil || posted() != 1 {
		t.Fatalf("pending: posted %d, %v", posted(), err)
	}
	if sent := ints(t, db, "SELECT id FROM reminders WHERE id = ? AND state = 'sent'", ok.ID); len(sent) != 1 {
		t.Fatal("not marked sent")
	}
}

// Any positive id gives its own valid uuid, the same every time.
func TestReminderClientID(t *testing.T) {
	cases := map[int64]string{
		1:         "00000000-0000-4000-8000-000000000001",
		1 << 62:   "00000000-4000-4000-8000-000000000000",
		1<<62 + 1: "00000000-4000-4000-8000-000000000001",
		1<<63 - 1: "00000000-7fff-4000-8000-ffffffffffff",
	}
	seen := map[string]bool{}
	for id, want := range cases {
		got := reminderClientID(id)
		if c, ok := canonicalUUID(got); !ok || c != got || got != want {
			t.Errorf("reminderClientID(%d) = %q (canonical %q %v), want %q", id, got, c, ok, want)
		}
		if got != reminderClientID(id) {
			t.Errorf("reminderClientID(%d) not stable", id)
		}
		seen[got] = true
	}
	if len(seen) != len(cases) {
		t.Fatalf("uuids repeat: %v", seen)
	}
}
