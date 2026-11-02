package file

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/model"
)

func TestKey(t *testing.T) {
	for id, want := range map[int64]string{1: "01/00/1", 255: "ff/00/255", 256: "00/01/256", 70000: "70/11/70000"} {
		if got := Key(id); got != want {
			t.Errorf("Key(%d) = %s, want %s", id, got, want)
		}
	}
}

func TestDisk(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	if n, err := d.size(); err != nil || n != 0 {
		t.Fatalf("empty dir: %d %v", n, err)
	}
	n, err := d.writeTmp(7, strings.NewReader("hello"))
	if err != nil || n != 5 {
		t.Fatalf("write: %d %v", n, err)
	}
	// tmp files are not counted
	if n, _ := d.size(); n != 0 {
		t.Fatalf("size with only tmp: %d", n)
	}
	if err := d.Put(t.Context(), Key(7), d.tmp(7), 5); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(d.Dir, "07", "00", "7"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("stored file: %q %v", b, err)
	}
	if n, _ := d.size(); n != 5 {
		t.Fatalf("size: %d", n)
	}
	d.writeTmp(8, strings.NewReader("x"))
	on := func(id int64) model.StoredFile { return model.StoredFile{ID: id, Storage: "disk", Key: Key(id)} }
	Stores{Disk: d}.Remove(t.Context(), on(7), on(8), on(9)) // 9 never existed
	for _, p := range []string{d.path(Key(7)), d.tmp(8)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still there", p)
		}
	}
	if err := d.Delete(t.Context(), ""); err != nil {
		t.Fatalf("empty key: %v", err)
	}
	if _, err := os.Stat(d.Dir); err != nil {
		t.Fatalf("an empty key took the folder: %v", err)
	}
	if n, err := (Disk{Dir: filepath.Join(d.Dir, "missing")}).size(); err != nil || n != 0 {
		t.Fatalf("missing dir: %d %v", n, err)
	}
}

func TestRoom(t *testing.T) {
	if keepFree(1<<40) != 1<<30 || keepFree(32<<30) != 1<<30 || keepFree(10<<30) != 512<<20 {
		t.Fatalf("keepFree: %d %d %d", keepFree(1<<40), keepFree(32<<30), keepFree(10<<30))
	}
	d := Disk{Dir: filepath.Join(t.TempDir(), "files")} // not made yet: its parent is asked
	free, total, ok := d.space()
	if !ok || free <= 0 || total < free {
		t.Fatalf("space: %d %d %v", free, total, ok)
	}
	if !d.room(0) || d.room(free) {
		t.Fatalf("room: %v %v", d.room(0), d.room(free))
	}
}
