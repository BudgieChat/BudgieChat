package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler(t *testing.T) {
	for _, p := range []string{"/", "/channels/4", "/index.html"} {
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
