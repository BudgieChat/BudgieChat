package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

// An archived channel can be read but not written. Nothing archives yet, so the
// column is set by hand; the other access rules are in storetest.
func TestArchivedAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	ch, err := db.Channels().Create(ctx, ws, "public", "old", admin)
	if err == nil {
		err = db.Channels().AddMember(ctx, ch, admin, "mentions")
	}
	if err != nil {
		t.Fatal(err)
	}
	if a, err := db.Channels().Access(ctx, ws, ch, admin); err != nil || a.Archived {
		t.Fatalf("live: %+v %v", a, err)
	}
	db.DB().Exec("UPDATE channels SET archived_at = ? WHERE id = ?", time.Now(), ch)
	if a, err := db.Channels().Access(ctx, ws, ch, admin); err != nil || !a.Archived {
		t.Fatalf("archived access: %+v %v", a, err)
	}
	read, err1 := db.Channels().CanRead(ctx, ws, ch, admin)
	write, err2 := db.Channels().CanWrite(ctx, ws, ch, admin)
	if err1 != nil || err2 != nil || !read || write {
		t.Fatalf("archived: read %v write %v (%v %v)", read, write, err1, err2)
	}
}
