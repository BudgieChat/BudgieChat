package settings

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/budgiechat/budgiechat/internal/testdb"
)

func TestLoad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, _ := testdb.Seed(t, db)
	_, err := db.DB().Exec(`INSERT INTO settings (workspace_id, key, value) VALUES
		(?1, 'message.max_chars', '5000'),
		(?1, 'push.content', '"sender"'),
		(?1, 'upload.max_file_mb', '999999'),
		(?1, 'old.key', '1')`, ws)
	if err != nil {
		t.Fatal(err)
	}

	s, err := Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if got := Get[int](s, ws, "message.max_chars"); got != 5000 {
		t.Errorf("message.max_chars = %d, want table value 5000", got)
	}
	if got := Get[string](s, ws, "push.content"); got != "sender" {
		t.Errorf("push.content = %q", got)
	}
	if got := Get[int](s, ws, "upload.max_file_mb"); got != 50 {
		t.Errorf("out of range row should fall back to default, got %d", got)
	}
	if got := Get[int](s, ws, "dm.max_members"); got != 9 {
		t.Errorf("dm.max_members = %d, want default 9", got)
	}
	if got := Get[int](s, ws+1, "message.max_chars"); got != 20000 {
		t.Errorf("other workspace = %d, want default", got)
	}
}

func TestSet(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	s, err := Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	err = s.Set(ctx, ws, user, map[string]json.RawMessage{
		"push.content":      json.RawMessage(`"none"`),
		"notify.debounce_s": json.RawMessage(`5`),
	})
	if err != nil {
		t.Fatal(err)
	}
	// both the memory and the table have the new values
	reloaded, err := Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []*Store{s, reloaded} {
		if Get[string](st, ws, "push.content") != "none" || Get[int](st, ws, "notify.debounce_s") != 5 {
			t.Fatal("values not set")
		}
	}

	// back to the default removes the row
	if err := s.Set(ctx, ws, user, map[string]json.RawMessage{"push.content": json.RawMessage(`"full"`)}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.DB().QueryRow("SELECT count(*) FROM settings WHERE key = 'push.content'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("row count %d, err %v", n, err)
	}
	if got := Get[string](s, ws, "push.content"); got != "full" {
		t.Errorf("push.content = %q", got)
	}
}

func TestSetRejects(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	s, err := Load(ctx, db)
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"dm.max_members", "no.such.key"} {
		err := s.Set(ctx, ws, user, map[string]json.RawMessage{
			"notify.debounce_s": json.RawMessage(`5`),
			bad:                 json.RawMessage(`50`),
		})
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Key != bad {
			t.Fatalf("%s: got %v", bad, err)
		}
	}
	// nothing is written when one value is bad
	var n int
	if err := db.DB().QueryRow("SELECT count(*) FROM settings").Scan(&n); err != nil || n != 0 {
		t.Fatalf("row count %d, err %v", n, err)
	}
	if got := Get[int](s, ws, "notify.debounce_s"); got != 10 {
		t.Errorf("notify.debounce_s = %d, want default", got)
	}
}
