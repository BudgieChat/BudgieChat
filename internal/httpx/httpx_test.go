package httpx

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInternalHidesTheError(t *testing.T) {
	rec := httptest.NewRecorder()
	Internal(rec, httptest.NewRequest("GET", "/x", nil), errors.New("password=secret in a query"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") || !strings.Contains(rec.Body.String(), `"error":"internal"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestDecode(t *testing.T) {
	var v struct{ A int }
	rec := httptest.NewRecorder()
	if !Decode(rec, httptest.NewRequest("POST", "/", strings.NewReader("")), &v) || v.A != 0 {
		t.Fatal("an empty body is {}")
	}
	if Decode(rec, httptest.NewRequest("POST", "/", strings.NewReader("{")), &v) || rec.Code != 400 {
		t.Fatal("broken json passed")
	}
	rec = httptest.NewRecorder()
	big := `{"A":1,"pad":"` + strings.Repeat("x", maxBody) + `"}`
	if Decode(rec, httptest.NewRequest("POST", "/", strings.NewReader(big)), &v) || rec.Code != 400 {
		t.Fatal("a body over 1 MB passed")
	}
}

func TestPathIDAndID(t *testing.T) {
	mux := http.NewServeMux()
	var got int64
	mux.HandleFunc("GET /x/{id}", func(w http.ResponseWriter, r *http.Request) {
		got, _ = PathID(w, r, "id")
	})
	for path, want := range map[string]int64{"/x/42": 42, "/x/0": 0, "/x/-3": 0, "/x/abc": 0} {
		got = -1
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got != want || (want == 0) != (rec.Code == 404) {
			t.Errorf("%s: got %d, code %d", path, got, rec.Code)
		}
	}

	var ids []ID
	if err := json.Unmarshal([]byte(`["7","123456789012"]`), &ids); err != nil || ids[0] != 7 || ids[1] != 123456789012 {
		t.Fatalf("%v %v", ids, err)
	}
	for _, bad := range []string{`[7]`, `["x"]`, `["0"]`, `["-1"]`} {
		if err := json.Unmarshal([]byte(bad), &ids); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}
