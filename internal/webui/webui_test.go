package webui

import (
	"io/fs"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	// a folder gets the page, not a file listing
	for _, p := range []string{"/", "/channels/4", "/index.html", "/assets/"} {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if p == "/index.html" {
			// the file server sends /index.html to /
			if rec.Code != 301 {
				t.Errorf("%s: %d", p, rec.Code)
			}
			continue
		}
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<title>Budgie</title>") {
			t.Errorf("%s: %d %s", p, rec.Code, rec.Body.String())
		}
	}
}

// Hashed assets are cached for good; the page and a missing asset are not.
func TestAssetCache(t *testing.T) {
	cached := func(p string) bool {
		rec := httptest.NewRecorder()
		Handler().ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		return strings.Contains(rec.Header().Get("Cache-Control"), "immutable")
	}
	for _, p := range []string{"/", "/channels/4", "/assets/", "/assets/gone-123.js"} {
		if cached(p) {
			t.Errorf("%s is cached", p)
		}
	}
	// the placeholder build has no assets; after make web there are some
	names, _ := fs.Glob(dist, "dist/assets/*")
	for _, n := range names {
		if p := strings.TrimPrefix(n, "dist"); !cached(p) {
			t.Errorf("%s is not cached", p)
		}
	}
}
