package file

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

func used(t *testing.T, db *sqlite.Store, ws int64) int64 {
	t.Helper()
	var n int64
	if err := db.DB().QueryRow("SELECT storage_used FROM workspaces WHERE id = ?", ws).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestUploadSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	d := Disk{Dir: t.TempDir()}

	// reserve the request length, store the real size, give the rest back
	f, err := db.Files().Reserve(ctx, ws, user, "attachment", "a.txt", "text/plain", 500, 0, "disk", func(id int64) string { return Key(ws, id) })
	if err != nil {
		t.Fatal(err)
	}
	id := f.ID
	d.writeTmp(id, strings.NewReader("hello"))
	if err := confirm(ctx, db, d, d.tmp(id), f, 500, 5); err != nil {
		t.Fatal(err)
	}
	var state, key string
	var size int64
	db.DB().QueryRow("SELECT state, storage_key, size FROM files WHERE id = ?", id).Scan(&state, &key, &size)
	if state != "ready" || key != Key(ws, id) || size != 5 || used(t, db, ws) != 5 {
		t.Fatalf("after confirm: %s %s %d, used %d", state, key, size, used(t, db, ws))
	}
	// cleanup took the row while the bytes were stored: they go too
	g, _ := db.Files().Reserve(ctx, ws, user, "attachment", "b.txt", "text/plain", 5, 0, "disk", func(id int64) string { return Key(ws, id) })
	d.writeTmp(g.ID, strings.NewReader("hello"))
	db.Files().Cancel(ctx, ws, g.ID, 5)
	if err := confirm(ctx, db, d, d.tmp(g.ID), g, 5, 5); !errors.Is(err, errGone) {
		t.Fatalf("confirm after cleanup: %v", err)
	}
	if _, err := os.Stat(d.path(g.Key)); !os.IsNotExist(err) {
		t.Fatalf("bytes of a freed upload left: %v", err)
	}
}

func TestCleanupAndReconcile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	d := Disk{Dir: t.TempDir()}
	upload := func(kind string, size int64, age time.Duration, ready bool) int64 {
		f, err := db.Files().Reserve(ctx, ws, user, kind, "f", "text/plain", size, 0, "disk", func(id int64) string { return Key(ws, id) })
		if err != nil {
			t.Fatal(err)
		}
		id := f.ID
		d.writeTmp(id, strings.NewReader(strings.Repeat("x", int(size))))
		if ready {
			if err := confirm(ctx, db, d, d.tmp(id), f, size, size); err != nil {
				t.Fatal(err)
			}
		}
		db.DB().Exec("UPDATE files SET created_at = ? WHERE id = ?", time.Now().Add(-age), id)
		return id
	}
	stuck := upload("attachment", 10, 5*time.Hour, false)  // a crash left it uploading
	fresh := upload("attachment", 20, 3*time.Hour, false)  // a 2 GB upload can still be running
	unused := upload("attachment", 30, 25*time.Hour, true) // never sent
	recent := upload("attachment", 40, time.Hour, true)    // may be sent soon
	avatar := upload("avatar", 50, 30*24*time.Hour, true)  // avatars have no message
	if used(t, db, ws) != 150 {
		t.Fatalf("used before: %d", used(t, db, ws))
	}

	if err := Cleanup(ctx, db, Stores{Disk: d}); err != nil {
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
	for _, p := range []string{d.tmp(stuck), d.path(Key(ws, unused))} {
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
	os.Remove(d.path(Key(ws, recent)))
	if _, diskBytes, _ := Reconcile(ctx, db, d); diskBytes != 50 {
		t.Fatalf("disk after a lost file: %d", diskBytes)
	}

	// a file no row knows waits in lost/ a while; a known one stays however old
	old := time.Now().Add(-48 * time.Hour)
	put := func(p string, mod time.Time) string {
		os.MkdirAll(filepath.Dir(p), 0o750)
		os.WriteFile(p, []byte("x"), 0o600)
		os.Chtimes(p, mod, mod)
		return p
	}
	os.Chtimes(d.path(Key(ws, avatar)), old, old)
	put(d.path(Key(ws, 999)), old)                         // a crash, or an older db restored
	put(d.lost(ws, 997), time.Now().Add(-31*24*time.Hour)) // nobody claimed it for 30 days
	put(d.tmp(995), time.Now().Add(-5*time.Hour))          // a dead upload
	kept := []string{put(d.path(Key(ws, 998)), time.Now()), put(d.tmp(996), time.Now()), d.path(Key(ws, avatar)), d.tmp(fresh)}
	if _, _, err := Reconcile(ctx, db, d); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{d.path(Key(ws, 999)): false, d.lost(ws, 999): true, d.lost(ws, 997): false, d.tmp(995): false} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s there: %v, want %v", p, err == nil, want)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s removed: %v", p, err)
		}
	}
	// a newer db comes back that knows 999: the file goes back to its place
	if _, err := db.DB().Exec(`INSERT INTO files (id, workspace_id, uploader_id, kind, name, mime, size, state, storage_key)
		VALUES (999, ?, ?, 'attachment', 'f', 'text/plain', 1, 'ready', '')`, ws, user); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Reconcile(ctx, db, d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d.path(Key(ws, 999))); err != nil {
		t.Fatalf("lost file not back: %v", err)
	}
	if _, err := os.Stat(d.lost(ws, 999)); !os.IsNotExist(err) {
		t.Fatalf("lost copy left: %v", err)
	}
}

// Cleanup must never take an upload whose body deadline has not passed.
func TestStaleUploadOutlivesBodyDeadline(t *testing.T) {
	biggest := int64(settings.Registry["upload.max_file_mb"].Max)<<20 + multipartSlack
	if bodyTimeout(biggest) >= staleUpload {
		t.Fatalf("body deadline %v, cleanup after %v", bodyTimeout(biggest), staleUpload)
	}
}

// clashing puts another file at the place of every file it reserves, as a
// restored older database whose ids are on disk already would.
type clashing struct {
	store.Store
	d   Disk
	ids *[]int64
}

func (c clashing) Files() store.FileStore { return clashFiles{c.Store.Files(), c} }

type clashFiles struct {
	store.FileStore
	c clashing
}

func (f clashFiles) Reserve(ctx context.Context, ws, userID int64, kind, name, mime string, size, quota int64,
	storage string, newKey func(int64) string) (model.StoredFile, error) {
	sf, err := f.FileStore.Reserve(ctx, ws, userID, kind, name, mime, size, quota, storage, newKey)
	if err == nil {
		os.MkdirAll(filepath.Dir(f.c.d.path(sf.Key)), 0o750)
		os.WriteFile(f.c.d.path(sf.Key), []byte("not ours"), 0o600)
		*f.c.ids = append(*f.c.ids, sf.ID)
	}
	return sf, err
}

// An upload never writes over a file that is on disk already.
func TestUploadKeepsFilesOnDisk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := testdb.New(t)
	ws, user := testdb.Seed(t, db)
	d := Disk{Dir: t.TempDir()}
	os.MkdirAll(filepath.Dir(d.path(Key(ws, 7))), 0o750)
	os.WriteFile(d.path(Key(ws, 7)), []byte("newer db"), 0o600)

	os.WriteFile(d.tmp(7), []byte("in between"), 0o600)
	if err := d.Put(ctx, Key(ws, 7), d.tmp(7), 0); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("move over a stored file: %v", err)
	}
	if b, _ := os.ReadFile(d.path(Key(ws, 7))); string(b) != "newer db" {
		t.Fatalf("stored file overwritten: %q", b)
	}

	// on a clash anyway the upload fails, and the other file stays
	var ids []int64
	if _, err := Save(ctx, clashing{db, d, &ids}, Stores{Disk: d}, ws, user, "attachment", "b.txt", "text/plain", []byte("x"), 0); err == nil {
		t.Fatal("save over a taken id worked")
	}
	if len(ids) != 1 {
		t.Fatalf("reserved %v", ids)
	}
	if b, _ := os.ReadFile(d.path(Key(ws, ids[0]))); string(b) != "not ours" {
		t.Fatalf("failed save removed another file: %q", b)
	}
	if _, err := os.Stat(d.tmp(ids[0])); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("tmp file left: %v", err)
	}
}
