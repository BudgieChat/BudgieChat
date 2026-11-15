package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

// A reminder is due at its time, not only after it.
func TestReminderDueAtItsTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	ch, err := db.Channels().Create(ctx, ws, "public", "general", ada)
	if err != nil {
		t.Fatal(err)
	}
	m, err := db.Messages().InsertTop(ctx, ws, ch, ada, "00000000-0000-4000-8000-000000000001", "hi")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	r, err := db.Reminders().Create(ctx, ada, m.ID, at)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := db.Reminders().Due(ctx, at.Add(-time.Millisecond), 10); err != nil || len(list) != 0 {
		t.Fatalf("due before its time: %+v %v", list, err)
	}
	if list, err := db.Reminders().Due(ctx, at, 10); err != nil || len(list) != 1 || list[0].ID != r.ID {
		t.Fatalf("due at its time: %+v %v", list, err)
	}
}
