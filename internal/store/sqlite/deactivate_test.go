package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

// invite delete, link clear and key request close are one unit; the store call alone is atomic.
func TestDeactivateRollsBackAsOne(t *testing.T) {
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	eve, _ := db.Users().Create(ctx, ws, "eve@x.co", "Eve", "", "x", "admin")
	bob, _ := db.Users().Create(ctx, ws, "bob@x.co", "Bob", "", "x", "member")
	if err := db.Invites().Create(ctx, ws, []byte("h"), "member", nil, eve.ID, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Users().SetReset(ctx, ws, bob.ID, []byte("r"), time.Now().Add(time.Hour), eve.ID); err != nil {
		t.Fatal(err)
	}
	kid, _ := db.Keys().Add(ctx, eve.ID, "b", "s", "l")
	dm, _, _ := db.Channels().OpenDM(ctx, ws, "x", ada, []int64{ada, eve.ID})
	if _, err := db.Keys().RequestKeys(ctx, dm, eve.ID, kid, false); err != nil {
		t.Fatal(err)
	}
	count := func(q string, args ...any) int {
		var n int
		db.DB().QueryRow(q, args...).Scan(&n)
		return n
	}
	if _, err := db.DB().Exec(`CREATE TRIGGER test_boom BEFORE UPDATE ON key_requests BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if err := db.Users().Deactivate(ctx, ws, eve.ID); err == nil {
		t.Fatal("no error although the last step failed")
	}
	if count("SELECT count(*) FROM users WHERE id = ? AND deactivated_at IS NOT NULL", eve.ID) != 0 ||
		count("SELECT count(*) FROM invites WHERE created_by = ?", eve.ID) != 1 ||
		count("SELECT count(*) FROM users WHERE reset_by = ?", eve.ID) != 1 {
		t.Fatal("a step was kept although the block failed")
	}
	db.DB().Exec("DROP TRIGGER test_boom")
	if err := db.Users().Deactivate(ctx, ws, eve.ID); err != nil {
		t.Fatal(err)
	}
	if count("SELECT count(*) FROM users WHERE id = ? AND deactivated_at IS NOT NULL", eve.ID) != 1 ||
		count("SELECT count(*) FROM invites WHERE created_by = ?", eve.ID) != 0 ||
		count("SELECT count(*) FROM users WHERE reset_by = ?", eve.ID) != 0 ||
		count("SELECT count(*) FROM key_requests WHERE user_id = ? AND closed_at IS NULL", eve.ID) != 0 {
		t.Fatal("a step is missing")
	}
	// again: nothing breaks
	if err := db.Users().Deactivate(ctx, ws, eve.ID); err != nil {
		t.Fatalf("second deactivate: %v", err)
	}
}
