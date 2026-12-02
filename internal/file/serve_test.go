package file

import (
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Disk.Serve hands out a file only when its size is the row's.
func TestDiskServeChecksSize(t *testing.T) {
	d := Disk{Dir: t.TempDir()}
	key := Key(1, 42)
	os.MkdirAll(filepath.Dir(d.path(key)), 0o700)
	os.WriteFile(d.path(key), []byte("hello world"), 0o600)
	serve := func(size int64, hdr ...string) (*httptest.ResponseRecorder, error) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/", nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		return rec, d.Serve(rec, req, key, size, time.Unix(1e9, 0))
	}
	if rec, err := serve(11); err != nil || rec.Code != 200 || rec.Body.String() != "hello world" {
		t.Fatalf("right size: %v %d %q", err, rec.Code, rec.Body)
	}
	if rec, err := serve(11, "Range", "bytes=6-"); err != nil || rec.Code != 206 || rec.Body.String() != "world" {
		t.Fatalf("range: %v %d %q", err, rec.Code, rec.Body)
	}
	for _, size := range []int64{0, 10, 12, -1, 1 << 40} {
		for _, hdr := range [][]string{nil, {"Range", "bytes=0-3"}, {"If-Modified-Since", "Sat, 01 Jan 2033 00:00:00 GMT"}} {
			rec, err := serve(size, hdr...)
			if !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("size %d %v: err %v", size, hdr, err)
			}
			if rec.Body.Len() != 0 || rec.Code != 200 || len(rec.Header()) != 0 {
				t.Errorf("size %d %v: something was written: %d %q %v", size, hdr, rec.Code, rec.Body, rec.Header())
			}
		}
	}
	if err := func() error { _, err := serve(11); return err }(); err != nil {
		t.Fatal(err)
	}
	// the error says both sizes
	if _, err := serve(5); err == nil || !strings.Contains(err.Error(), "11") || !strings.Contains(err.Error(), "5") {
		t.Fatalf("message: %v", err)
	}
	// empty file with a row of size 0 is served
	os.WriteFile(d.path(key), nil, 0o600)
	if rec, err := serve(0); err != nil || rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("empty: %v %d", err, rec.Code)
	}
	// missing
	os.Remove(d.path(key))
	if _, err := serve(0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}
