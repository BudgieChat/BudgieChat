package file

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	if err := d.move(7); err != nil {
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
	d.Remove(7, 8, 9) // 9 never existed
	for _, p := range []string{d.path(Key(7)), d.tmp(8)} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s still there", p)
		}
	}
	if n, err := (Disk{Dir: filepath.Join(d.Dir, "missing")}).size(); err != nil || n != 0 {
		t.Fatalf("missing dir: %d %v", n, err)
	}
}
