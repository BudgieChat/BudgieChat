package message

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSearchWords(t *testing.T) {
	tests := map[string][]string{
		"deploy":                  {"deploy"},
		"Deploy  FRIDAY":          {"Deploy", "FRIDAY"},
		"çay & 'kahve' | !x":      {"çay", "kahve", "x"},
		"v2.1-beta":               {"v2", "1", "beta"},
		"   ":                     nil,
		"!!! :* &| \"":            nil,
		strings.Repeat("a ", 20):  {"a"}, // a word twice only slows the match
		"st ST st de":             {"st", "de"},
		"a b c d e f g h i j k l": {"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"},
	}
	for in, want := range tests {
		if got := searchWords(in); !slices.Equal(got, want) {
			t.Errorf("searchWords(%q) = %q, want %q", in, got, want)
		}
	}
}

// With every search slot taken, a search answers 503 after searchWithin instead of waiting for a reader.
func TestSearchBusy(t *testing.T) {
	h, _, _, _ := fixture(t, 0)
	rec := httptest.NewRecorder()
	h.Search(rec, httptest.NewRequest("GET", "/api/search?q=hello", nil))
	if rec.Code != 200 {
		t.Fatalf("free: %d %s", rec.Code, rec.Body)
	}
	// short only for the wait: the free search above runs the query in it too,
	// and a busy machine takes longer than 20ms
	old := searchWithin
	searchWithin = 20 * time.Millisecond
	defer func() { searchWithin = old }()
	h.searching <- struct{}{}
	h.searching <- struct{}{}
	rec = httptest.NewRecorder()
	h.Search(rec, httptest.NewRequest("GET", "/api/search?q=hello", nil))
	if rec.Code != 503 {
		t.Fatalf("busy: %d %s", rec.Code, rec.Body)
	}
}
