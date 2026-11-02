package file

import (
	"strings"
	"testing"
	"time"
)

func TestBodyTimeout(t *testing.T) {
	sizes := map[int64]time.Duration{0: time.Minute, 10<<20 - 1: time.Minute, 10 << 20: 2 * time.Minute, 95 << 20: 10 * time.Minute}
	for n, want := range sizes {
		if got := bodyTimeout(n); got != want {
			t.Errorf("bodyTimeout(%d) = %v, want %v", n, got, want)
		}
	}
}

func TestCleanNames(t *testing.T) {
	names := map[string]string{
		"photo.png":              "photo.png",
		"../../etc/passwd":       "passwd",
		`C:\Users\ada\cv.pdf`:    "cv.pdf",
		"":                       "file",
		"/":                      "file",
		"\xff":                   "file",
		strings.Repeat("ş", 200): strings.Repeat("ş", 127), // 255 bytes, cut on a rune
		"photo\u202egnp.exe":     "photognp.exe",           // shows what it is
		"cv\u200b.pdf\x00":       "cv.pdf",
	}
	for in, want := range names {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
	mimes := map[string]string{
		"image/png":                 "image/png",
		"text/plain; charset=utf-8": "text/plain",
		"":                          "application/octet-stream",
		"not a type":                "application/octet-stream",
	}
	for in, want := range mimes {
		if got := cleanMime(in); got != want {
			t.Errorf("cleanMime(%q) = %q, want %q", in, got, want)
		}
	}
}
