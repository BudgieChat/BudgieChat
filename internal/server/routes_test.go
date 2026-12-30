package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	callsrv "github.com/budgiechat/budgiechat/internal/call"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/pro"
	"github.com/budgiechat/budgiechat/push"
)

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	New(Deps{Auth: auth.New(nil, nil), Hub: realtime.NewHub(nil, nil)}).ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
}

func newServer(t *testing.T) (*httptest.Server, *sqlite.Store) {
	t.Helper()
	return newServerWith(t, push.Log{})
}

// newServerWith is newServer with a push sender the test can watch.
func newServerWith(t *testing.T, pushes push.Sender) (*httptest.Server, *sqlite.Store) {
	t.Helper()
	return start(t, pushes, nil)
}

// newServerPro is newServer with a Pro module, as in an official build.
func newServerPro(t *testing.T, p pro.Pro) (*httptest.Server, *sqlite.Store) {
	t.Helper()
	return start(t, push.Log{}, p)
}

func start(t *testing.T, pushes push.Sender, p pro.Pro) (*httptest.Server, *sqlite.Store) {
	t.Helper()
	return startCalls(t, pushes, p, nil)
}

// startCalls is start with a call server, built with the hub and database of the
// test; nil leaves calls off as main does when its port cannot be opened.
func startCalls(t *testing.T, pushes push.Sender, p pro.Pro, calls func(*realtime.Hub, *sqlite.Store) *callsrv.Manager) (*httptest.Server, *sqlite.Store) {
	t.Helper()
	db := testdb.New(t)
	st, err := settings.Load(context.Background(), auth.Guard(db)) // as main does
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(db, func(ws int64) int { return settings.Get[int](st, ws, "auth.session_idle_days") })
	hub := realtime.NewHub(a.Seen, func(ws int64) time.Duration {
		return time.Duration(settings.Get[int](st, ws, "notify.away_after_s")) * time.Second
	})
	dir := t.TempDir()
	// not run: tests call its reminders by hand
	w := notify.NewWorker(db, time.Now, func(int64) []notify.Device { return nil },
		func(ws int64, key string) int { return settings.Get[int](st, ws, key) }, func(context.Context, notify.Push) {})
	var m *callsrv.Manager
	if calls != nil {
		m = calls(hub, db)
	}
	srv := httptest.NewServer(New(Deps{Store: db, Settings: st, Auth: a, Hub: hub, Disk: file.Disk{Dir: dir}, Push: pushes,
		License: license.New(auth.Guard(db), p, hub), SetupCode: setupCode, Worker: w, Calls: m}))
	t.Cleanup(srv.Close)
	dataDirs.Store(srv.URL, dir)
	workers.Store(srv.URL, w)
	return srv, db
}

// workers maps a test server's url to its notify worker.
var workers sync.Map

const setupCode = "ABCDEFGH2345"

// dataDirs maps a test server's url to its DATA_DIR.
var dataDirs sync.Map

// call sends a JSON request and decodes a JSON object back.
func call(t *testing.T, srv *httptest.Server, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	return callFrom(t, srv, "", method, path, token, body)
}

// callFrom is call with the client ip in X-Forwarded-For, as a proxy sends it.
func callFrom(t *testing.T, srv *httptest.Server, ip, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, srv.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if ip != "" {
		req.Header.Set("X-Forwarded-For", ip)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, decode(t, resp)
}

// decode reads a JSON object body. A body that says it is JSON and is not
// fails the test: a check on the status alone would pass a broken response.
func decode(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s %s: body is not a json object: %v: %.200s", resp.Request.Method, resp.Request.URL.Path, err, b)
	}
	return out
}

var app = map[string]string{"platform": "macos", "name": "test mac"}

func setup(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/setup", "", map[string]any{
		"workspace_name": "Acme", "email": "Ada@example.com", "display_name": "Ada", "nick": "ada",
		"auth_key": authKey("correct horse"), "salt": testSalt, "key": testKey, "device": app, "setup_code": setupCode,
	})
	if code != 201 {
		t.Fatalf("setup: %d %v", code, out)
	}
	return out["token"].(string)
}

func TestAuthFlow(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	first := setup(t, srv)

	login := map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app}
	code, out := call(t, srv, "POST", "/api/login", "", login)
	if code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	token := out["token"].(string)
	user := out["user"].(map[string]any)
	if _, ok := user["id"].(string); !ok || user["role"] != "admin" || user["email"] != "Ada@example.com" {
		t.Fatalf("user: %v", user)
	}

	if code, out := call(t, srv, "GET", "/api/me", token, nil); code != 200 || out["display_name"] != "Ada" {
		t.Fatalf("me: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/logout", token, nil); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	if code, out := call(t, srv, "GET", "/api/me", token, nil); code != 401 || out["error"] != "unauthorized" {
		t.Fatalf("me after logout: %d %v", code, out)
	}
	// the other device stays logged in
	if code, _ := call(t, srv, "GET", "/api/me", first, nil); code != 200 {
		t.Fatalf("me with setup token: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/me", "", nil); code != 401 {
		t.Fatalf("me without token: %d", code)
	}
}

func TestSetupOnlyOnce(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	if _, out := call(t, srv, "GET", "/api/setup", "", nil); out["needed"] != true {
		t.Fatalf("before setup: %v", out)
	}
	defer func() {
		if _, out := call(t, srv, "GET", "/api/setup", "", nil); out["needed"] != false {
			t.Fatalf("after setup: %v", out)
		}
	}()

	// two setups at the same time: one wins
	codes := make(chan int, 2)
	for _, email := range []string{"a@example.com", "b@example.com"} {
		b, _ := json.Marshal(map[string]any{
			"workspace_name": "W", "email": email, "display_name": "A", "nick": "ada", "auth_key": authKey("12345678"), "salt": testSalt, "key": testKey, "device": app,
			"setup_code": setupCode,
		})
		go func() {
			resp, err := srv.Client().Post(srv.URL+"/api/setup", "application/json", bytes.NewReader(b))
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	a, b := <-codes, <-codes
	if a+b != 201+409 {
		t.Fatalf("got %d and %d", a, b)
	}
	if code, out := call(t, srv, "POST", "/api/setup", "", map[string]any{
		"workspace_name": "W", "email": "c@example.com", "display_name": "A", "nick": "ada", "auth_key": authKey("12345678"), "salt": testSalt, "key": testKey, "device": app,
	}); code != 409 || out["error"] != "already_set_up" {
		t.Fatalf("third setup: %d %v", code, out)
	}
}

func TestSetupCode(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	body := map[string]any{"workspace_name": "W", "email": "a@example.com", "display_name": "A", "nick": "ada", "auth_key": authKey("12345678"), "salt": testSalt, "key": testKey, "device": app}
	for _, code := range []any{nil, "", "ABCDEFGH2346", setupCode + "X"} {
		body["setup_code"] = code
		if got, out := call(t, srv, "POST", "/api/setup", "", body); got != 403 || out["error"] != "bad_setup_code" {
			t.Fatalf("code %v: %d %v", code, got, out)
		}
	}
	// people copy it from a log: case and spaces do not matter
	body["setup_code"] = " abcdefgh2345\n"
	if got, out := call(t, srv, "POST", "/api/setup", "", body); got != 201 {
		t.Fatalf("right code: %d %v", got, out)
	}
	// set up: the code no longer matters, the answer is the same for everyone
	body["setup_code"] = ""
	if got, out := call(t, srv, "POST", "/api/setup", "", body); got != 409 || out["error"] != "already_set_up" {
		t.Fatalf("after setup: %d %v", got, out)
	}
}

// A server started without a setup code takes no code at all, not an empty one.
func TestSetupWithoutCode(t *testing.T) {
	t.Parallel()
	db := testdb.New(t)
	st, err := settings.Load(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(New(Deps{Store: db, Settings: st, Auth: auth.New(db, func(int64) int { return 30 }), Hub: realtime.NewHub(nil, nil),
		Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{}}))
	t.Cleanup(srv.Close)
	body := map[string]any{"workspace_name": "W", "email": "a@example.com", "display_name": "A", "nick": "ada", "auth_key": authKey("12345678"), "salt": testSalt, "key": testKey, "device": app}
	for _, code := range []any{nil, "", " "} {
		body["setup_code"] = code
		if got, out := call(t, srv, "POST", "/api/setup", "", body); got != 403 || out["error"] != "bad_setup_code" {
			t.Fatalf("code %v: %d %v", code, got, out)
		}
	}
}

func TestSetupRejectsBadInput(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	code, out := call(t, srv, "POST", "/api/setup", "", map[string]any{
		"workspace_name": "W", "email": "not an email", "display_name": "A", "nick": "ada", "auth_key": authKey("12345678"), "salt": testSalt, "key": testKey, "device": app,
	})
	if code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("got %d %v", code, out)
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/setup", bytes.NewReader([]byte("{")))
	resp, err := srv.Client().Do(req)
	if err != nil || resp.StatusCode != 400 {
		t.Fatalf("bad json: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestLoginFailures(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	setup(t, srv)
	bad := map[string]any{"email": "ada@example.com", "auth_key": authKey("wrong password"), "device": app}

	if code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "nobody@example.com", "auth_key": authKey("x"), "device": app,
	}); code != 401 || out["error"] != "invalid_login" {
		t.Fatalf("unknown email: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": map[string]string{"platform": "tv"},
	}); code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("bad device: %d %v", code, out)
	}

	// default limit is 10 failed logins in 15 minutes, counted per client ip
	for i := range 10 {
		if code, _ := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", bad); code != 401 {
			t.Fatalf("try %d: %d", i, code)
		}
	}
	good := map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app}
	if code, out := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", good); code != 429 || out["error"] != "too_many_attempts" {
		t.Fatalf("after 10 fails: %d %v", code, out)
	}
	// another ip (or a spoofed header) is not blocked, but the email is over its
	// limit, so the attempt is slowed down: the limit cannot be skipped
	start := time.Now()
	if code, _ := callFrom(t, srv, "203.0.113.6", "POST", "/api/login", "", bad); code != 401 || time.Since(start) < time.Second {
		t.Fatalf("from another ip: %d after %v", code, time.Since(start))
	}
	// no X-Forwarded-For from the loopback test server is a proxy that hides the
	// client: a block would lock the account for everyone, so the right password
	// still works, slowed down
	start = time.Now()
	if code, out := call(t, srv, "POST", "/api/login", "", good); code != 200 || time.Since(start) < time.Second {
		t.Fatalf("with the ip hidden: %d %v after %v", code, out, time.Since(start))
	}
}

// An unknown email is limited like a real one, and a good login does not clear
// what other ips piled up on the email.
func TestLoginLimitSameForAll(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"auth.login_attempts_per_15m": 3}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	for _, email := range []string{"ada@example.com", "nobody@example.com"} {
		bad := map[string]any{"email": email, "auth_key": authKey("wrong password"), "device": app}
		for i := range 3 {
			if code, _ := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", bad); code != 401 {
				t.Fatalf("%s try %d: %d", email, i, code)
			}
		}
		if code, _ := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", bad); code != 429 {
			t.Fatalf("%s after 3 fails: %d", email, code)
		}
	}

	good := map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app}
	if code, _ := callFrom(t, srv, "203.0.113.6", "POST", "/api/login", "", good); code != 200 {
		t.Fatalf("good login: %d", code)
	}
	start := time.Now()
	if code, _ := callFrom(t, srv, "203.0.113.7", "POST", "/api/login", "", good); code != 200 || time.Since(start) < time.Second {
		t.Fatalf("next login: %d after %v, want slowed", code, time.Since(start))
	}
}

// Right logins take their counts back: one ip logging in more often than the
// limit is never blocked or slowed, and a wrong try after them is still a 401.
func TestGoodLoginsDoNotCount(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"auth.login_attempts_per_15m": 3}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	good := map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app}
	for i := range 5 {
		start := time.Now()
		if code, out := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", good); code != 200 || time.Since(start) > time.Second {
			t.Fatalf("login %d: %d %v after %v", i, code, out, time.Since(start))
		}
	}
	bad := map[string]any{"email": "ada@example.com", "auth_key": authKey("wrong password"), "device": app}
	if code, out := callFrom(t, srv, "203.0.113.5", "POST", "/api/login", "", bad); code != 401 {
		t.Fatalf("wrong one after: %d %v", code, out)
	}

	// the password check of a session counts the same way
	for i := range 5 {
		if code, out := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("correct horse")}); code != 200 {
			t.Fatalf("keys %d: %d %v", i, code, out)
		}
	}
	if code, out := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("wrong password")}); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("wrong password after: %d %v", code, out)
	}
}

// One ip trying many emails gets blocked too, at 5 times the per email limit.
func TestLoginLimitPerIP(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	setup(t, srv)
	if code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": strings.Repeat("a", 250) + "@x.io", "auth_key": authKey("x"), "device": app,
	}); code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("long email: %d %v", code, out)
	}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			bad := map[string]any{"email": fmt.Sprintf("nobody%d@example.com", i), "auth_key": authKey("x"), "device": app}
			if code, _ := callFrom(t, srv, "2001:db8::1", "POST", "/api/login", "", bad); code != 401 {
				t.Errorf("try %d: %d", i, code)
			}
		})
	}
	wg.Wait()
	// same /64, yet another email
	good := map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app}
	if code, out := callFrom(t, srv, "2001:db8::2", "POST", "/api/login", "", good); code != 429 {
		t.Fatalf("after 50 fails from the network: %d %v", code, out)
	}
	if code, _ := callFrom(t, srv, "2001:db9::1", "POST", "/api/login", "", good); code != 200 {
		t.Fatalf("other network: %d", code)
	}
}

func TestLoginDeactivated(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	setup(t, srv)
	if _, err := db.DB().ExecContext(context.Background(), "UPDATE users SET deactivated_at = ?", time.Now()); err != nil {
		t.Fatal(err)
	}
	code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app,
	})
	if code != 403 || out["error"] != "deactivated" {
		t.Fatalf("got %d %v", code, out)
	}
}

func TestWebLoginUsesCookie(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	setup(t, srv)

	b, _ := json.Marshal(map[string]any{
		"email": "ada@example.com", "auth_key": authKey("correct horse"),
		"device": map[string]string{"platform": "web", "name": "firefox"},
	})
	resp, err := srv.Client().Post(srv.URL+"/api/login", "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	cookies := resp.Cookies()
	if resp.StatusCode != 200 || out["token"] != nil || len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("got %d %v %v", resp.StatusCode, out, cookies)
	}

	req, _ := http.NewRequest("GET", srv.URL+"/api/me", nil)
	req.AddCookie(cookies[0])
	resp, err = srv.Client().Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("me with cookie: %v %v", resp, err)
	}
	resp.Body.Close()

	// a write from another site is blocked even with the cookie
	req, _ = http.NewRequest("POST", srv.URL+"/api/logout", nil)
	req.AddCookie(cookies[0])
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = srv.Client().Do(req)
	if err != nil || resp.StatusCode != 403 {
		t.Fatalf("cross site logout: %v %v", resp, err)
	}
	resp.Body.Close()

	// logout tells the browser to drop its cache of private files
	req, _ = http.NewRequest("POST", srv.URL+"/api/logout", nil)
	req.AddCookie(cookies[0])
	resp, err = srv.Client().Do(req)
	if err != nil || resp.StatusCode != 204 || resp.Header.Get("Clear-Site-Data") != `"cache", "storage"` {
		t.Fatalf("logout: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestAPIErrorsAreJSON(t *testing.T) {
	h := New(Deps{Auth: auth.New(nil, nil), Hub: realtime.NewHub(nil, nil)})
	for _, c := range []struct {
		method, path, site string
		code               int
		error, allow       string
	}{
		{"GET", "/api/nope", "", 404, "not_found", ""},
		{"POST", "/api/nope", "", 404, "not_found", ""},
		{"POST", "/api/me", "", 405, "method_not_allowed", "GET, PATCH, DELETE"},
		{"GET", "/api/logout", "", 405, "method_not_allowed", "POST"},
		{"POST", "/api/login", "cross-site", 403, "cross_origin", ""},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(c.method, c.path, nil)
		if c.site != "" {
			req.Header.Set("Sec-Fetch-Site", c.site)
		}
		h.ServeHTTP(rec, req)
		var body struct{ Error string }
		err := json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != c.code || err != nil || body.Error != c.error || rec.Header().Get("Allow") != c.allow ||
			rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %s: %d %q allow %q type %q", c.method, c.path, rec.Code, rec.Body, rec.Header().Get("Allow"), rec.Header().Get("Content-Type"))
		}
	}
}

func TestWebAndUnknownAPI(t *testing.T) {
	h := New(Deps{Auth: auth.New(nil, nil), Hub: realtime.NewHub(nil, nil)})
	for path, code := range map[string]int{"/": 200, "/channels/4": 200, "/api/nope": 404} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != code {
			t.Errorf("%s: %d, want %d", path, rec.Code, code)
		}
		h := rec.Header()
		csp := h.Get("Content-Security-Policy")
		if code == 200 && (!strings.Contains(csp, "script-src 'self' 'wasm-unsafe-eval';") || !strings.Contains(csp, "frame-ancestors 'self'") ||
			h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin") {
			t.Errorf("%s: headers %v", path, h)
		}
		if code == 200 && h.Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: hsts over http", path)
		}
	}
	// over https the browser is told to stay there
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "https://x.co/", nil))
	if rec.Header().Get("Strict-Transport-Security") != "max-age=86400" {
		t.Errorf("hsts: %v", rec.Header())
	}
}
