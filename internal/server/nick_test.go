package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/budgiechat/budgiechat/store"
)

func acceptNick(t *testing.T, srv *httptest.Server, inv, email, nick string) (int, map[string]any) {
	t.Helper()
	return call(t, srv, "POST", "/api/invites/"+inv+"/accept", "", map[string]any{
		"email": email, "display_name": "Bob", "nick": nick, "auth_key": authKey("bob password"), "salt": testSalt, "key": testKey, "device": app,
	})
}

func userCount(t *testing.T, srv *httptest.Server, token string) int {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/users", token, nil)
	return len(out["users"].([]any))
}

func getMe(t *testing.T, srv *httptest.Server, token string) map[string]any {
	t.Helper()
	code, out := call(t, srv, "GET", "/api/me", token, nil)
	if code != 200 {
		t.Fatalf("me: %d", code)
	}
	return out
}

// setup wants a nick, normalizes it, and a refused setup leaves nothing behind.
func TestNickSetup(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	body := func(nick any) map[string]any {
		m := map[string]any{"workspace_name": "Acme", "email": "ada@example.com", "display_name": "Ada",
			"auth_key": authKey("correct horse"), "salt": testSalt, "key": testKey, "device": app, "setup_code": setupCode}
		if nick != nil {
			m["nick"] = nick
		}
		return m
	}
	for _, n := range []any{nil, "", " ", "a", "channel", "Here", "er..gin", 42, strings.Repeat("a", 16)} {
		if code, out := call(t, srv, "POST", "/api/setup", "", body(n)); code != 400 {
			t.Fatalf("nick %v: %d %v", n, code, out)
		}
	}
	if countRows(t, db, "SELECT count(*) FROM users") != 0 || countRows(t, db, "SELECT count(*) FROM workspaces") != 0 {
		t.Fatal("a refused setup left rows")
	}
	code, out := call(t, srv, "POST", "/api/setup", "", body(" Ergin.Eker "))
	if code != 201 {
		t.Fatalf("setup: %d %v", code, out)
	}
	u := out["user"].(map[string]any)
	if u["nick"] != "ergin.eker" {
		t.Fatalf("nick: %v", u)
	}
	if v, ok := u["title"]; !ok || v != nil {
		t.Fatalf("title must be present and null: %v", u)
	}
	if me := getMe(t, srv, out["token"].(string)); me["nick"] != "ergin.eker" {
		t.Fatalf("me: %v", me)
	}
}

// bad nicks are 400 with a message and burn nothing; the same invite works after.
func TestNickAcceptRules(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	inv := invite(t, srv, admin, "")
	bad := map[string]string{
		"": "2 to 15", "a": "2 to 15", strings.Repeat("a", 16): "2 to 15", " a ": "2 to 15", "er gin": "only letters",
		".ergin": "start", "_ergin": "start", "ergin.": "end with", "er..gin": "..", "çağrı": "only letters", "ergın": "only letters",
		"ergin-eker": "only letters", "@ergin": "only letters", "ergin😀": "only letters", "er‍gin": "only letters",
		"channel": "reserved", "CHANNEL": "reserved", "Here": "reserved", "here": "reserved",
	}
	for n, want := range bad {
		code, out := acceptNick(t, srv, inv, "bob@example.com", n)
		if code != 400 || out["error"] != "invalid_input" || !strings.Contains(out["message"].(string), want) {
			t.Errorf("nick %q: %d %v (want %q)", n, code, out, want)
		}
	}
	// no nick field at all
	code, out := call(t, srv, "POST", "/api/invites/"+inv+"/accept", "", map[string]any{
		"email": "bob@example.com", "display_name": "Bob", "auth_key": authKey("bob password"), "salt": testSalt, "key": testKey, "device": app})
	if code != 400 || out["error"] != "invalid_input" {
		t.Errorf("missing nick: %d %v", code, out)
	}
	if n := userCount(t, srv, admin); n != 1 {
		t.Fatalf("users after refused accepts: %d", n)
	}
	// 2 and 15 characters, uppercase and spaces around are fine, on the same invite
	code, out = acceptNick(t, srv, inv, "bob@example.com", " Ab ")
	if code != 201 || out["user"].(map[string]any)["nick"] != "ab" {
		t.Fatalf("2 chars + trim + case: %d %v", code, out)
	}
	for i, n := range []string{"a23456789012345", "42", "ergin_", "er_.gin", "e.e.e"} {
		email := string(rune('c'+i)) + "@example.com"
		if code, out := acceptNick(t, srv, invite(t, srv, admin, ""), email, n); code != 201 || out["user"].(map[string]any)["nick"] != n {
			t.Errorf("valid %q: %d %v", n, code, out)
		}
	}
}

// a taken nick is nick_taken in any case, email wins when both clash, invite stays usable.
func TestNickTaken(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	if code, out := acceptNick(t, srv, invite(t, srv, admin, ""), "bob@example.com", "ergin.eker"); code != 201 {
		t.Fatalf("bob: %d %v", code, out)
	}
	inv := invite(t, srv, admin, "")
	for _, n := range []string{"ergin.eker", "ERGIN.EKER", "Ergin.Eker", " ergin.eker ", "ada", "ADA"} {
		if code, out := acceptNick(t, srv, inv, "carol@example.com", n); code != 409 || out["error"] != "nick_taken" {
			t.Errorf("nick %q: %d %v", n, code, out)
		}
	}
	// both clash: email_taken, and the other way round
	if code, out := acceptNick(t, srv, inv, "BOB@example.com", "ergin.eker"); code != 409 || out["error"] != "email_taken" {
		t.Errorf("both: %d %v", code, out)
	}
	if code, out := acceptNick(t, srv, inv, "bob@example.com", "fresh"); code != 409 || out["error"] != "email_taken" {
		t.Errorf("email only: %d %v", code, out)
	}
	if n := userCount(t, srv, admin); n != 2 {
		t.Fatalf("a failed accept left a user: %d", n)
	}
	if code, out := acceptNick(t, srv, inv, "carol@example.com", "carol"); code != 201 {
		t.Fatalf("invite was burnt by the refusals: %d %v", code, out)
	}
	// and now it is used
	if code, _ := acceptNick(t, srv, inv, "dave@example.com", "dave"); code == 201 {
		t.Fatal("invite worked twice")
	}
}

// a deactivated nick stays reserved; a comeback may keep its own nick, not take another's.
func TestNickDeactivatedComeback(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, out := acceptNick(t, srv, invite(t, srv, admin, ""), "bob@example.com", "bobby")
	bobID := out["user"].(map[string]any)["id"].(string)
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, out := acceptNick(t, srv, invite(t, srv, admin, ""), "carol@example.com", "Bobby"); code != 409 || out["error"] != "nick_taken" {
		t.Fatalf("deactivated nick: %d %v", code, out)
	}
	forBob := inviteWith(t, srv, admin, map[string]any{"email": "bob@example.com"})
	if code, out := acceptNick(t, srv, forBob, "bob@example.com", "ada"); code != 409 || out["error"] != "nick_taken" {
		t.Fatalf("comeback with another's nick: %d %v", code, out)
	}
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	for _, u := range users["users"].([]any) {
		if m := u.(map[string]any); m["id"] == bobID && (m["deactivated"] != true || m["nick"] != "bobby") {
			t.Fatalf("a refused comeback changed bob: %v", m)
		}
	}
	// no nick at all on a comeback is 400, still unused
	if code, _ := acceptNick(t, srv, forBob, "bob@example.com", ""); code != 400 {
		t.Fatalf("empty nick: %d", code)
	}
	code, out := acceptNick(t, srv, forBob, "bob@example.com", "BOBBY")
	if code != 201 || out["user"].(map[string]any)["id"] != bobID || out["user"].(map[string]any)["nick"] != "bobby" {
		t.Fatalf("own old nick: %d %v", code, out)
	}
	// a comeback with a new nick frees the old one
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
		t.Fatal("deactivate again")
	}
	forBob2 := inviteWith(t, srv, admin, map[string]any{"email": "bob@example.com"})
	if code, out := acceptNick(t, srv, forBob2, "bob@example.com", "robert"); code != 201 || out["user"].(map[string]any)["nick"] != "robert" {
		t.Fatalf("comeback new nick: %d %v", code, out)
	}
	if code, out := acceptNick(t, srv, invite(t, srv, admin, ""), "carol@example.com", "bobby"); code != 201 {
		t.Fatalf("freed nick: %d %v", code, out)
	}
}

// two accepts race for one nick: one 201, one 409, and the loser's invite still works.
func TestNickRace(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	for round := 0; round < 5; round++ {
		a, b := invite(t, srv, admin, ""), invite(t, srv, admin, "")
		nick := "race" + string(rune('a'+round))
		type res struct {
			code int
			err  string
		}
		var wg sync.WaitGroup
		out := make([]res, 2)
		for i, inv := range []string{a, b} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				m, _ := json.Marshal(map[string]any{"email": string(rune('x'+i)) + nick + "@example.com", "display_name": "R", "nick": nick,
					"auth_key": authKey("racer password"), "salt": testSalt, "key": testKey, "device": app})
				resp, err := http.Post(srv.URL+"/api/invites/"+inv+"/accept", "application/json", bytes.NewReader(m))
				if err != nil {
					t.Error(err)
					return
				}
				defer resp.Body.Close()
				var j map[string]any
				body, _ := io.ReadAll(resp.Body)
				json.Unmarshal(body, &j)
				e, _ := j["error"].(string)
				out[i] = res{resp.StatusCode, e}
			}()
		}
		wg.Wait()
		ok, taken := 0, 0
		loser := a
		for i, r := range out {
			switch {
			case r.code == 201:
				ok++
			case r.code == 409 && r.err == "nick_taken":
				taken++
				loser = []string{a, b}[i]
			}
		}
		if ok != 1 || taken != 1 {
			t.Fatalf("round %d: %v", round, out)
		}
		if code, o := acceptNick(t, srv, loser, "loser"+nick+"@example.com", "other"+nick); code != 201 {
			t.Fatalf("loser's invite burnt: %d %v", code, o)
		}
	}
}

// PATCH /api/me.
func TestNickPatch(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	writeBurst(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	adminWS := dial(t, srv, admin)

	patch := func(tok string, body any) (int, map[string]any) { return call(t, srv, "PATCH", "/api/me", tok, body) }
	bobNow := func() map[string]any { return getMe(t, srv, bob) }
	startNick := bobNow()["nick"]

	// title set, listed for others, event to others
	code, out := patch(bob, map[string]any{"title": "CEO 👨‍💻"})
	if code != 200 || out["title"] != "CEO 👨‍💻" || out["nick"] != startNick {
		t.Fatalf("title: %d %v", code, out)
	}
	if e := next(t, adminWS); e["type"] != "user.updated" || e["user"].(map[string]any)["title"] != "CEO 👨‍💻" || e["user"].(map[string]any)["id"] != bobID {
		t.Fatalf("event: %v", e)
	}
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	found := false
	for _, u := range users["users"].([]any) {
		if m := u.(map[string]any); m["id"] == bobID {
			found = m["title"] == "CEO 👨‍💻"
		}
	}
	if !found {
		t.Fatalf("users list lacks the title: %v", users)
	}
	// title absent: unchanged, whatever else is patched
	if _, out := patch(bob, map[string]any{"display_name": "Robert"}); out["title"] != "CEO 👨‍💻" || out["display_name"] != "Robert" {
		t.Fatalf("name patch touched title: %v", out)
	}
	next(t, adminWS)
	if _, out := patch(bob, map[string]any{"dnd": map[string]any{"until": "2099-01-01T00:00:00Z"}}); out["title"] != "CEO 👨‍💻" || out["nick"] != startNick {
		t.Fatalf("dnd patch touched title or nick: %v", out)
	}
	next(t, adminWS)

	// length in runes, ZWJ and flags ok
	okTitles := []string{strings.Repeat("a", 60), strings.Repeat("👩‍👩‍👧", 12), "🇹🇷 İstanbul", strings.Repeat("ç", 60), "مدير"}
	for _, s := range okTitles {
		if code, out := patch(bob, map[string]any{"title": s}); code != 200 || out["title"] != s {
			t.Errorf("title %q: %d %v", s, code, out)
		}
		next(t, adminWS)
	}
	before := bobNow()["title"]
	badTitles := []any{strings.Repeat("a", 61), strings.Repeat("👩‍👩‍👧", 13), strings.Repeat("ç", 61), "a\nb", "a\tb", "a​b", "a‮b", "a\x00b",
		123, true, []any{}, map[string]any{"a": 1}, 1.5}
	for _, s := range badTitles {
		if code, out := patch(bob, map[string]any{"title": s}); code != 400 || out["error"] != "invalid_input" {
			t.Errorf("bad title %v: %d %v", s, code, out)
		}
	}
	if bobNow()["title"] != before {
		t.Fatalf("a refused title changed it")
	}
	// clearing
	for _, s := range []any{nil, "", "   ", "‍", " \t "} {
		patch(bob, map[string]any{"title": "x"})
		next(t, adminWS)
		code, out := patch(bob, map[string]any{"title": s})
		if v, has := out["title"]; code != 200 || !has || v != nil {
			t.Errorf("clear with %q: %d %v", s, code, out)
		}
		next(t, adminWS)
	}

	// nick change
	code, out = patch(bob, map[string]any{"nick": "Yeni.Nick"})
	if code != 200 || out["nick"] != "yeni.nick" {
		t.Fatalf("nick: %d %v", code, out)
	}
	if e := next(t, adminWS); e["user"].(map[string]any)["nick"] != "yeni.nick" {
		t.Fatalf("event: %v", e)
	}
	// own nick again, in any case: not a clash
	for _, n := range []string{"yeni.nick", "YENI.NICK"} {
		if code, out := patch(bob, map[string]any{"nick": n}); code != 200 || out["nick"] != "yeni.nick" {
			t.Errorf("own nick %q: %d %v", n, code, out)
		}
		next(t, adminWS)
	}
	// taken: 409, nothing else in the same request applied, no event
	if code, out := patch(bob, map[string]any{"nick": "ADA", "display_name": "Mallory", "title": "boss"}); code != 409 || out["error"] != "nick_taken" {
		t.Fatalf("taken: %d %v", code, out)
	}
	if me := bobNow(); me["display_name"] != "Robert" || me["nick"] != "yeni.nick" || me["title"] == "boss" {
		t.Fatalf("a 409 patch was half applied: %v", me)
	}
	// invalid values
	for _, n := range []any{nil, "", "  ", "a", "channel", "ergin.", "çağrı", 42, true, strings.Repeat("a", 16)} {
		if code, out := patch(bob, map[string]any{"nick": n}); code != 400 || out["error"] != "invalid_input" {
			t.Errorf("bad nick %v: %d %v", n, code, out)
		}
	}
	if bobNow()["nick"] != "yeni.nick" {
		t.Fatal("a refused nick changed it")
	}
	// the only event after the refusals is the next good change (no event for 409 or 400)
	patch(bob, map[string]any{"nick": "bob.two"})
	if e := next(t, adminWS); e["user"].(map[string]any)["nick"] != "bob.two" {
		t.Fatalf("refused patches sent an event: %v", e)
	}
	// nick and dnd together
	if code, out := patch(bob, map[string]any{"nick": "bob.three", "dnd": map[string]any{"until": "2099-01-01T00:00:00Z"}}); code != 200 || out["nick"] != "bob.three" {
		t.Fatalf("nick+dnd: %d %v", code, out)
	}
	next(t, adminWS)
	// a user from before nicks can set one
	if _, err := db.DB().ExecContext(t.Context(), "UPDATE users SET nick = NULL WHERE id = ?", bobID); err != nil {
		t.Fatal(err)
	}
	if v := bobNow()["nick"]; v != nil {
		t.Fatalf("legacy nick: %v", v)
	}
	if code, out := patch(bob, map[string]any{"title": "x"}); code != 200 || out["nick"] != nil {
		t.Fatalf("title on a nickless user: %d %v", code, out)
	}
	next(t, adminWS)
	if code, out := patch(bob, map[string]any{"nick": "late"}); code != 200 || out["nick"] != "late" {
		t.Fatalf("legacy nick set: %d %v", code, out)
	}

	// nobody edits someone else's title; no session, no data
	for _, req := range [][2]string{{"PATCH", "/api/users/" + bobID}, {"PUT", "/api/users/" + bobID}, {"POST", "/api/users/" + bobID}} {
		if code, _ := call(t, srv, req[0], req[1], admin, map[string]any{"title": "hacked", "nick": "hacked"}); code < 400 {
			t.Errorf("%s %s: %d", req[0], req[1], code)
		}
	}
	if me := bobNow(); me["title"] == "hacked" || me["nick"] == "hacked" {
		t.Fatalf("admin edited bob: %v", me)
	}
	if code, _ := call(t, srv, "GET", "/api/users", "", nil); code != 401 {
		t.Fatalf("users without session: %d", code)
	}
	if code, _ := call(t, srv, "PATCH", "/api/me", "", map[string]any{"nick": "x1"}); code != 401 {
		t.Fatalf("patch without session: %d", code)
	}
	// no way to ask whether a nick is free
	for _, p := range []string{"/api/nicks/ada", "/api/nick/ada", "/api/users/nick/ada", "/api/nick-available?nick=ada", "/api/users?nick=ada"} {
		code, out := call(t, srv, "GET", p, "", nil)
		if code == 200 || (out != nil && out["users"] != nil) {
			t.Errorf("%s answers without a session: %d %v", p, code, out)
		}
	}
}

// the index is on lower(nick), nulls never clash, workspaces are separate.
func TestNickIndex(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	ctx := t.Context()
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	ws1 := int64(countRows(t, db, "SELECT workspace_id FROM users WHERE nick = 'ada'"))
	if me["nick"] != "ada" {
		t.Fatal("setup nick")
	}
	exec := func(q string, args ...any) error { _, err := db.DB().ExecContext(ctx, q, args...); return err }
	// a small id of its own per row: generated ids are far above them
	n := 0
	ins := func(email string, nick any) error {
		n++
		return exec(`INSERT INTO users (id, workspace_id, email, display_name, password_hash, role, nick)
			VALUES (?, ?, ?, 'x', 'h', 'member', ?)`, n, ws1, email, nick)
	}
	if err := ins("e1@x.co", "Ada"); err == nil {
		t.Fatal("index is case sensitive: Ada next to ada")
	}
	for i, e := range []string{"n1@x.co", "n2@x.co", "n3@x.co"} {
		if err := ins(e, nil); err != nil {
			t.Fatalf("null nick %d clashed: %v", i, err)
		}
	}
	// ASCII fold only
	if err := ins("i1@x.co", "ADA"); err == nil {
		t.Fatal("ADA next to ada")
	}
	if err := ins("i2@x.co", "ağa"); err != nil {
		t.Fatal(err)
	}
	// the store reports ErrConflict, other workspaces are free
	if _, err := db.Users().Create(ctx, ws1, "c1@x.co", "C", "ADA", "h", "member"); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("create dup: %v", err)
	}
	ws2, err := db.Workspaces().Create(ctx, "other")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := db.Users().Create(ctx, ws2, "c2@x.co", "C", "ada", "h", "member")
	if err != nil || u2.Nick == nil || *u2.Nick != "ada" {
		t.Fatalf("same nick in another workspace: %v %v", u2, err)
	}
	if id, err := db.Users().ByNick(ctx, ws1, "ADA"); err != nil || id == u2.ID {
		t.Fatalf("ByNick ws1: %d %v", id, err)
	}
	if id, err := db.Users().ByNick(ctx, ws2, "Ada"); err != nil || id != u2.ID {
		t.Fatalf("ByNick ws2: %d %v", id, err)
	}
	if _, err := db.Users().ByNick(ctx, ws2, "nobody"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("ByNick missing: %v", err)
	}
	// "" in Create means no nick, twice is fine
	for _, e := range []string{"z1@x.co", "z2@x.co"} {
		u, err := db.Users().Create(ctx, ws2, e, "Z", "", "h", "member")
		if err != nil || u.Nick != nil {
			t.Fatalf("empty nick: %v %v", u, err)
		}
	}
}

// every user in every answer has both keys, null when empty.
func TestNickShape(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	call(t, srv, "PATCH", "/api/me", bob, map[string]any{"title": "dev"})
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	for _, u := range users["users"].([]any) {
		m := u.(map[string]any)
		for _, k := range []string{"nick", "title"} {
			if _, ok := m[k]; !ok {
				t.Errorf("user lacks %s: %v", k, m)
			}
		}
	}
	code, out := call(t, srv, "POST", "/api/login", "", map[string]any{"email": "bob@example.com", "auth_key": authKey("bob password"), "device": app})
	if code != 200 || out["user"].(map[string]any)["title"] != "dev" || out["user"].(map[string]any)["nick"] != testNick("bob@example.com") {
		t.Fatalf("login user: %d %v", code, out)
	}
}
