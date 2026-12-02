package file

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/file/s3test"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

func TestMove(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	fake := s3test.New(t)
	st, _ := settings.Load(ctx, db)
	raw := func(v string) json.RawMessage { b, _ := json.Marshal(v); return b }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.Set(ctx, ws, user, map[string]json.RawMessage{"s3.endpoint": raw(fake.URL), "s3.bucket": raw("files"),
		"s3.access_key": raw("a"), "s3.secret_key": raw("b")}))
	stores := Stores{Disk: Disk{Dir: t.TempDir()}, Settings: st}

	// two files on disk, then new uploads go to s3
	a, _ := Save(ctx, db, stores, ws, user, "attachment", "a", "text/plain", []byte("first"), 0)
	b, _ := Save(ctx, db, stores, ws, user, "attachment", "b", "text/plain", []byte("second"), 0)
	must(st.Set(ctx, ws, user, map[string]json.RawMessage{"files.storage": raw("s3")}))
	c, err := Save(ctx, db, stores, ws, user, "attachment", "c", "text/plain", []byte("third"), 0)
	must(err)
	where := func(id int64) string {
		m, err := db.Files().Meta(ctx, ws, id)
		must(err)
		return m.Storage
	}
	if where(a) != "disk" || where(b) != "disk" || where(c) != "s3" || len(fake.Keys()) != 1 {
		t.Fatalf("before: %s %s %s, s3 %v", where(a), where(b), where(c), fake.Keys())
	}

	var out strings.Builder
	n, err := Move(ctx, db, stores, ws, "s3", &out)
	if err != nil || n != 2 || where(a) != "s3" || where(b) != "s3" || len(fake.Keys()) != 3 {
		t.Fatalf("to s3: %d %v, s3 %v", n, err, fake.Keys())
	}
	if _, err := os.Stat(stores.Disk.path(Key(ws, a))); !os.IsNotExist(err) {
		t.Fatalf("disk copy left: %v", err)
	}
	// running again finds nothing to do
	if n, err := Move(ctx, db, stores, ws, "s3", io.Discard); err != nil || n != 0 {
		t.Fatalf("again: %d %v", n, err)
	}

	// and back
	if n, err := Move(ctx, db, stores, ws, "disk", io.Discard); err != nil || n != 3 || len(fake.Keys()) != 0 {
		t.Fatalf("to disk: %d %v, s3 %v", n, err, fake.Keys())
	}
	for id, want := range map[int64]string{a: "first", b: "second", c: "third"} {
		m, _ := db.Files().Meta(ctx, ws, id)
		got, _ := os.ReadFile(stores.Disk.path(m.Key))
		if m.Storage != "disk" || string(got) != want {
			t.Errorf("file %d: %s %q", id, m.Storage, got)
		}
	}
	if _, err := Move(ctx, db, stores, ws, "ftp", io.Discard); err == nil {
		t.Error("moved to ftp")
	}

	// a file missing from its storage stays where its row says; a short one stops the move
	ma, _ := db.Files().Meta(ctx, ws, a)
	os.Remove(stores.Disk.path(ma.Key))
	if n, err := Move(ctx, db, stores, ws, "s3", io.Discard); err != nil || n != 2 || where(a) != "disk" {
		t.Fatalf("with a missing file: %d %v %s", n, err, where(a))
	}
	db.DB().Exec("UPDATE files SET size = 99 WHERE id = ?", b)
	if _, err := Move(ctx, db, stores, ws, "disk", io.Discard); err == nil || !strings.Contains(err.Error(), "the db says 99") {
		t.Fatalf("short file: %v", err)
	}
}
