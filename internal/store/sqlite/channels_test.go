package sqlite_test

import (
	"context"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

func TestAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, admin := testdb.Seed(t, db)
	other, err := db.Users().Create(ctx, ws, "b@example.com", "B", "x", "member")
	if err != nil {
		t.Fatal(err)
	}
	var public, private, archived int64
	for _, c := range []struct {
		id   *int64
		kind string
		name string
	}{{&public, "public", "pub"}, {&private, "private", "priv"}, {&archived, "public", "old"}} {
		*c.id, err = db.Channels().Create(ctx, ws, c.kind, c.name, admin)
		if err == nil {
			err = db.Channels().AddMember(ctx, *c.id, admin, "mentions")
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	db.DB().Exec("UPDATE channels SET archived_at = ? WHERE id = ?", time.Now(), archived)

	tests := []struct {
		name            string
		channel, user   int64
		ws              int64
		canRead, canWrt bool
	}{
		{"member of public", public, admin, ws, true, true},
		{"not a member of public", public, other.ID, ws, true, false},
		{"member of private", private, admin, ws, true, true},
		{"not a member of private", private, other.ID, ws, false, false},
		{"archived", archived, admin, ws, true, false},
		{"other workspace", public, admin, ws + 1, false, false},
	}
	for _, tt := range tests {
		read, err := db.Channels().CanRead(ctx, tt.ws, tt.channel, tt.user)
		if err != nil {
			t.Fatal(err)
		}
		write, err := db.Channels().CanWrite(ctx, tt.ws, tt.channel, tt.user)
		if err != nil {
			t.Fatal(err)
		}
		if read != tt.canRead || write != tt.canWrt {
			t.Errorf("%s: read %v write %v", tt.name, read, write)
		}
	}
}
