package httpx

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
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
	if Decode(rec, httptest.NewRequest("POST", "/", strings.NewReader(big)), &v) || rec.Code != 413 {
		t.Fatal("a body over 1 MB passed")
	}
}

func TestClientIP(t *testing.T) {
	cases := []struct {
		remote, xff, real, ip string
		known                 bool
	}{
		{"203.0.113.5:1234", "", "", "203.0.113.5", true},
		{"203.0.113.5:1234", "10.0.0.9", "", "203.0.113.5", true}, // direct: the header is the client's own
		{"127.0.0.1:1234", "", "", "127.0.0.1", false},
		{"[::1]:1234", "", "", "::1", false},
		{"127.0.0.1:1234", "10.0.0.9, 198.51.100.7", "", "198.51.100.7", true},
		{"127.0.0.1:1234", "", "198.51.100.7", "198.51.100.7", true},
		{"127.0.0.1:1234", "junk", "", "127.0.0.1", false},
		// a direct client on the LAN is no proxy: its header does not count
		{"192.168.1.40:1234", "198.51.100.50", "", "192.168.1.40", true},
		{"172.17.0.1:1234", "", "198.51.100.7", "172.17.0.1", true},
		// the client's line plus the proxy's own line: the proxy's wins
		{"127.0.0.1:1234", "203.0.113.66\n198.51.100.7", "", "198.51.100.7", true},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = c.remote
		for _, line := range strings.Split(c.xff, "\n") {
			if line != "" {
				r.Header.Add("X-Forwarded-For", line)
			}
		}
		if c.real != "" {
			r.Header.Set("X-Real-IP", c.real)
		}
		if ip, known := ClientIP(r); ip != c.ip || known != c.known {
			t.Errorf("%s xff=%q real=%q: got %s %v, want %s %v", c.remote, c.xff, c.real, ip, known, c.ip, c.known)
		}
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

// A body that stops coming ends at the deadline and not whenever the client wants.
func TestDecodeDeadline(t *testing.T) {
	bodyWithin = 200 * time.Millisecond
	t.Cleanup(func() { bodyWithin = 30 * time.Second })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		Decode(w, r, &v)
	}))
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "POST / HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\":")
	start := time.Now()
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil || resp.StatusCode != 400 || time.Since(start) > 2*time.Second {
		t.Fatalf("got %v %v after %v", resp, err, time.Since(start))
	}
}

func TestTrustedProxies(t *testing.T) {
	ps, err := ParseProxies(" 172.16.0.0/12, 10.0.0.5 ,")
	if err != nil || len(ps) != 2 || !ps[1].Contains(netip.MustParseAddr("10.0.0.5")) || ps[1].Contains(netip.MustParseAddr("10.0.0.6")) {
		t.Fatalf("parse: %v %v", ps, err)
	}
	if _, err := ParseProxies("not an ip"); err == nil {
		t.Fatal("junk parsed")
	}
	old := TrustedProxies
	TrustedProxies = ps
	defer func() { TrustedProxies = old }()
	r := httptest.NewRequest("POST", "/", nil)
	r.RemoteAddr = "172.18.0.1:1234" // a proxy behind the docker bridge
	r.Header.Set("X-Forwarded-For", "198.51.100.7")
	if ip, known := ClientIP(r); ip != "198.51.100.7" || !known {
		t.Fatalf("behind docker: %s %v", ip, known)
	}
}

func TestHTTPS(t *testing.T) {
	for remote, want := range map[string]bool{"127.0.0.1:1": true, "203.0.113.5:1": false, "192.168.1.40:1": false} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-Proto", "https")
		if got := HTTPS(r); got != want {
			t.Errorf("%s: %v", remote, got)
		}
	}
}

func TestHidden(t *testing.T) {
	for s, hidden := range map[string]bool{
		"Ada": false, "Ada 👩‍💻": false, "🏴󠁧󠁢󠁳󠁣󠁴󠁿": false, "ş": false,
		"a\u202eb": true, "a\u200bb": true, "a\u2066b": true, "\ufeff": true, "a\x00": true, "a\tb": true,
	} {
		if got := strings.ContainsFunc(s, Hidden); got != hidden {
			t.Errorf("%q: hidden %v", s, got)
		}
	}
	if !Blank(" \u200d ") || Blank("a") {
		t.Error("blank")
	}
}
