package file

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
)

func used(t *testing.T, db *sqlite.Store, ws int64) int64 {
	t.Helper()
	var n int64
	if err := db.DB().QueryRow("SELECT storage_used FROM workspaces WHERE id = ?", ws).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQuotaEdge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	db.DB().Exec("UPDATE workspaces SET storage_used = 900 WHERE id = ?", ws)

	// two uploads of 60 bytes, room for one
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := db.Files().Reserve(ctx, ws, user, "attachment", "a", "text/plain", 60, 1000)
			errs <- err
		}()
	}
	e1, e2 := <-errs, <-errs
	if (e1 == nil) == (e2 == nil) || !errors.Is(e1, ErrQuota) && !errors.Is(e2, ErrQuota) {
		t.Fatalf("got %v and %v", e1, e2)
	}
	if got := used(t, db, ws); got != 960 {
		t.Fatalf("storage_used %d", got)
	}
	// quota 0 means no limit
	if _, err := db.Files().Reserve(ctx, ws, user, "attachment", "big", "text/plain", 1<<40, 0); err != nil {
		t.Fatal(err)
	}
}

func TestUploadSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	d := Disk{Dir: t.TempDir()}

	// reserve the request length, store the real size, give the rest back
	id, err := db.Files().Reserve(ctx, ws, user, "attachment", "a.txt", "text/plain", 500, 0)
	if err != nil {
		t.Fatal(err)
	}
	d.writeTmp(id, strings.NewReader("hello"))
	if err := confirm(ctx, db, d, ws, id, 500, 5); err != nil {
		t.Fatal(err)
	}
	var state, key string
	var size int64
	db.DB().QueryRow("SELECT state, storage_key, size FROM files WHERE id = ?", id).Scan(&state, &key, &size)
	if state != "ready" || key != Key(id) || size != 5 || used(t, db, ws) != 5 {
		t.Fatalf("after confirm: %s %s %d, used %d", state, key, size, used(t, db, ws))
	}
	if err := confirm(ctx, db, d, ws, id, 500, 5); !errors.Is(err, errGone) {
		t.Fatalf("second confirm: %v", err)
	}

	// a failed upload gives its whole reservation back
	id2, _ := db.Files().Reserve(ctx, ws, user, "attachment", "b.txt", "text/plain", 300, 0)
	if err := db.Files().Cancel(ctx, ws, id2, 300); err != nil || used(t, db, ws) != 5 {
		t.Fatalf("cancel: %v, used %d", err, used(t, db, ws))
	}
	if err := db.Files().Cancel(ctx, ws, id2, 300); err != nil || used(t, db, ws) != 5 {
		t.Fatalf("second cancel: %v, used %d", err, used(t, db, ws))
	}
}

func TestCleanupAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	d := Disk{Dir: t.TempDir()}
	upload := func(kind string, size int64, age time.Duration, ready bool) int64 {
		id, err := db.Files().Reserve(ctx, ws, user, kind, "f", "text/plain", size, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.writeTmp(id, strings.NewReader(strings.Repeat("x", int(size))))
		if ready {
			if err := confirm(ctx, db, d, ws, id, size, size); err != nil {
				t.Fatal(err)
			}
		}
		db.DB().Exec("UPDATE files SET created_at = ? WHERE id = ?", time.Now().Add(-age), id)
		return id
	}
	stuck := upload("attachment", 10, 2*time.Hour, false)    // a crash left it uploading
	fresh := upload("attachment", 20, 10*time.Minute, false) // still uploading
	unused := upload("attachment", 30, 25*time.Hour, true)   // never sent
	recent := upload("attachment", 40, time.Hour, true)      // may be sent soon
	avatar := upload("avatar", 50, 30*24*time.Hour, true)    // avatars have no message
	if used(t, db, ws) != 150 {
		t.Fatalf("used before: %d", used(t, db, ws))
	}

	if err := Cleanup(ctx, db, d); err != nil {
		t.Fatal(err)
	}
	var left []int64
	rows, _ := db.DB().Query("SELECT id FROM files ORDER BY id")
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		left = append(left, id)
	}
	if len(left) != 3 || left[0] != fresh || left[1] != recent || left[2] != avatar {
		t.Fatalf("left %v, want %d %d %d", left, fresh, recent, avatar)
	}
	if used(t, db, ws) != 110 {
		t.Fatalf("used after: %d", used(t, db, ws))
	}
	for _, p := range []string{d.tmp(stuck), d.path(Key(unused))} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still on disk", p)
		}
	}

	// reconcile fixes a wrong counter; the db and the disk agree on ready files
	db.DB().Exec("UPDATE workspaces SET storage_used = 999 WHERE id = ?", ws)
	dbBytes, diskBytes, err := Reconcile(ctx, db, d)
	if err != nil || used(t, db, ws) != 110 || dbBytes != 90 || diskBytes != 90 {
		t.Fatalf("reconcile: used %d, db %d, disk %d, %v", used(t, db, ws), dbBytes, diskBytes, err)
	}
	os.Remove(d.path(Key(recent)))
	if _, diskBytes, _ := Reconcile(ctx, db, d); diskBytes != 50 {
		t.Fatalf("disk after a lost file: %d", diskBytes)
	}
}
