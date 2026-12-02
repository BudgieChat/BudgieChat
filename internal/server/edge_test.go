package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/mail"
	"github.com/budgiechat/budgiechat/internal/mail/mailtest"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/internal/user"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

// Edge cases of deactivation, push tokens, write limits, smtp and file serving.

func writeBurst(t *testing.T, srv *httptest.Server, admin string) {
	t.Helper()
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"write.burst": 1000, "write.per_min": 6000, "auth.login_attempts_per_15m": 1000}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
}

func countRows(t *testing.T, db *sqlite.Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.DB().QueryRowContext(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func loginUser(t *testing.T, srv *httptest.Server, email, pass, platform string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": email, "auth_key": authKey(pass), "device": map[string]string{"platform": platform, "name": "dev"},
	})
	if code != 200 {
		t.Fatalf("login: %d %v", code, out)
	}
	return out["token"].(string)
}

// reset links of a deactivated admin are gone for good.
func TestResetLinksOfDeactivatedAdmin(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", ada, nil)
	adaID := me["id"].(string)
	_, evOut := call(t, srv, "POST", "/api/invites/"+invite(t, srv, ada, "admin")+"/accept", "", map[string]any{
		"email": "eve@example.com", "display_name": "Eve", "nick": "eve", "auth_key": authKey("eve password"), "salt": testSalt, "key": testKey, "device": app,
	})
	eve, eveID := evOut["token"].(string), evOut["user"].(map[string]any)["id"].(string)
	_, bobID := join(t, srv, ada, "bob@example.com")
	_, carolID := join(t, srv, ada, "carol@example.com")
	_, ginaID := join(t, srv, ada, "gina@example.com")
	_, frankOut := call(t, srv, "POST", "/api/invites/"+invite(t, srv, ada, "admin")+"/accept", "", map[string]any{
		"email": "frank@example.com", "display_name": "Frank", "nick": "frank", "auth_key": authKey("frank password"), "salt": testSalt, "key": testKey, "device": app,
	})
	frankID := frankOut["user"].(map[string]any)["id"].(string)

	evesForBob := resetLink(t, srv, eve, bobID)     // eve's
	evesForFrank := resetLink(t, srv, eve, frankID) // target is an admin
	adasForCarol := resetLink(t, srv, ada, carolID)
	_ = adaID
	// made by the shell (reset_by NULL)
	var ginaWS int64
	db.DB().QueryRow("SELECT workspace_id FROM users WHERE id = ?", ginaID).Scan(&ginaWS)
	var gid int64
	fmt.Sscan(ginaID, &gid)
	shellToken, _, err := user.NewResetLink(t.Context(), db, ginaWS, gid, 0)
	if err != nil {
		t.Fatal(err)
	}
	// a user of another workspace with a link whose reset_by is eve's id
	ws2, err := db.Workspaces().Create(t.Context(), "other")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.Users().Create(t.Context(), ws2, "o@example.com", "O", "", "x", "member")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec("UPDATE users SET reset_hash = x'01', reset_until = ?, reset_by = ? WHERE id = ?", time.Now().Add(time.Hour).UnixMilli(), eveID, other.ID); err != nil {
		t.Fatal(err)
	}

	if n := countRows(t, db, "SELECT count(*) FROM users WHERE reset_by = ?", eveID); n != 3 {
		t.Fatalf("setup: links by eve = %d", n)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", ada, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	// only the other workspace's row still names eve
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE reset_by = ? AND workspace_id = ?", eveID, ws2); n != 1 {
		t.Fatalf("other workspace link was touched: %d", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE reset_by = ? AND workspace_id <> ?", eveID, ws2); n != 0 {
		t.Fatalf("links of eve left: %d", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE id IN (?, ?) AND reset_hash IS NOT NULL", bobID, frankID); n != 0 {
		t.Fatalf("reset hash left: %d", n)
	}
	// a second deactivate still works
	if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", ada, nil); code != 204 {
		t.Fatalf("second deactivate: %d", code)
	}
	// eve comes back as admin via an invite for her email; old links stay dead
	forEve := inviteWith(t, srv, ada, map[string]any{"email": "eve@example.com", "role": "admin"})
	if code, out := accept(t, srv, forEve, "eve@example.com", "eve password 2"); code != 201 {
		t.Fatalf("come back: %d %v", code, out)
	}
	_, meEve := call(t, srv, "POST", "/api/login", "", map[string]any{"email": "eve@example.com", "auth_key": authKey("eve password 2"), "device": app})
	if _, u := call(t, srv, "GET", "/api/me", meEve["token"].(string), nil); u["role"] != "admin" {
		t.Fatalf("eve is not admin again: %v", u)
	}
	body := map[string]any{"auth_key": authKey("new password"), "salt": testSalt, "key": testKey, "device": app}
	for name, tok := range map[string]string{"bob": evesForBob, "frank(admin)": evesForFrank} {
		if code, out := call(t, srv, "POST", "/api/reset/"+tok, "", body); code != 404 {
			t.Fatalf("%s: old link of reactivated admin: %d %v", name, code, out)
		}
	}
	// links from another admin and from the shell still work
	if code, out := call(t, srv, "POST", "/api/reset/"+adasForCarol, "", body); code != 200 {
		t.Fatalf("other admin's link: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/reset/"+shellToken, "", body); code != 200 {
		t.Fatalf("shell link: %d %v", code, out)
	}
	_ = carolID
}

// a link made while the admin is being deactivated never survives.
func TestResetLinkRacesDeactivate(t *testing.T) {
	t.Parallel()
	for round := range 5 {
		srv, db := newServer(t)
		ada := setup(t, srv)
		writeBurst(t, srv, ada)
		_, evOut := call(t, srv, "POST", "/api/invites/"+invite(t, srv, ada, "admin")+"/accept", "", map[string]any{
			"email": "eve@example.com", "display_name": "Eve", "nick": "eve", "auth_key": authKey("eve password"), "salt": testSalt, "key": testKey, "device": app,
		})
		eve, eveID := evOut["token"].(string), evOut["user"].(map[string]any)["id"].(string)
		var ids []string
		for i := range 6 {
			_, id := join(t, srv, ada, fmt.Sprintf("m%d@example.com", i))
			ids = append(ids, id)
		}
		var wg sync.WaitGroup
		for _, id := range ids {
			wg.Go(func() {
				for range 5 {
					call(t, srv, "POST", "/api/users/"+id+"/reset-link", eve, nil)
				}
			})
		}
		time.Sleep(time.Duration(round) * time.Millisecond)
		if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", ada, nil); code != 204 {
			t.Fatalf("deactivate: %d", code)
		}
		wg.Wait()
		if n := countRows(t, db, "SELECT count(*) FROM users WHERE reset_by = ?", eveID); n != 0 {
			t.Fatalf("round %d: %d links of a deactivated admin survived", round, n)
		}
		if code, _ := call(t, srv, "POST", "/api/users/"+ids[0]+"/reset-link", eve, nil); code != 401 {
			t.Fatalf("deactivated admin makes a link: %d", code)
		}
	}
}

// invite delete, key request close and link clear are one unit.
func TestDeactivateIsAtomic(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	_, bobID := join(t, srv, ada, "bob@example.com")
	_, evOut := call(t, srv, "POST", "/api/invites/"+invite(t, srv, ada, "admin")+"/accept", "", map[string]any{
		"email": "eve@example.com", "display_name": "Eve", "nick": "eve", "auth_key": authKey("eve password"), "salt": testSalt, "key": testKey, "device": app,
	})
	eve, eveID := evOut["token"].(string), evOut["user"].(map[string]any)["id"].(string)
	resetLink(t, srv, eve, bobID)
	invite(t, srv, eve, "")
	// the last statement of the block fails: key_requests refuses the update
	if _, err := db.DB().Exec(`CREATE TRIGGER test_boom BEFORE UPDATE ON key_requests BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB().Exec(`INSERT INTO key_requests (channel_id, user_id, kid) SELECT (SELECT id FROM channels LIMIT 1), user_id, id FROM user_keys WHERE user_id = ? LIMIT 1`, eveID); err != nil {
		t.Fatalf("cannot make a key request row here: %v", err)
	}
	code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", ada, nil)
	if code == 204 {
		t.Fatal("deactivate succeeded although a step failed")
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE reset_by = ?", eveID); n != 1 {
		t.Fatalf("reset link cleared although the block failed: %d", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM invites WHERE created_by = ? AND used_at IS NULL", eveID); n != 1 {
		t.Fatalf("invite deleted although the block failed: %d", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE id = ? AND deactivated_at IS NOT NULL", eveID); n != 0 {
		t.Fatal("user deactivated although the block failed")
	}
}

// charset of the push token.
func TestPushTokenCharset(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	writeBurst(t, srv, ada)
	ios := loginUser(t, srv, "ada@example.com", "correct horse", "ios")
	android := loginUser(t, srv, "ada@example.com", "correct horse", "android")
	put := func(tok string, v any) int {
		code, _ := call(t, srv, "PUT", "/api/me/push-token", tok, map[string]any{"token": v})
		return code
	}
	bad := []string{"xyz", "g1", "ab cd", "ab\ncd", "ab-cd", "ab_cd", "ab:cd", "İİ", "ıa", "😀", "ab\x00", "ab'--", "../x", "a;b", strings.Repeat("a", 4097), "a b"}
	for _, v := range bad {
		before := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL")
		code, out := call(t, srv, "PUT", "/api/me/push-token", ios, map[string]any{"token": v})
		if code != 400 || out["error"] != "invalid_input" {
			t.Errorf("ios %.20q: %d %v", v, code, out)
		}
		if after := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL"); after != before {
			t.Errorf("stored a bad token %.20q", v)
		}
	}
	for _, v := range []string{"a b", "ab cd", "ab+cd", "ab/cd", "ab=", "ab.cd", "İ", "😀", "ab\x00", strings.Repeat("a", 4097)} {
		if code := put(android, v); code != 400 {
			t.Errorf("android %.20q: %d", v, code)
		}
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL"); n != 0 {
		t.Fatalf("bad tokens stored: %d", n)
	}
	// a valid ios token
	if code := put(ios, "AbCdEf0123456789"); code != 204 {
		t.Fatalf("ios hex: %d", code)
	}
	if code := put(ios, strings.Repeat("f", 4096)); code != 204 {
		t.Fatalf("4096: %d", code)
	}
	fcm := "cX9-_:APA91bH0-ab_Zz"
	if code := put(android, fcm); code != 204 {
		t.Fatalf("fcm: %d", code)
	}
	if code := put(android, "  "+fcm+"\n"); code != 204 { // trimmed, as before
		t.Fatalf("trimmed fcm: %d", code)
	}
	var got string
	db.DB().QueryRow("SELECT push_token FROM sessions WHERE platform = 'android'").Scan(&got)
	if got != fcm {
		t.Fatalf("stored %q", got)
	}
	// null clears, any platform
	if code := put(ios, nil); code != 204 {
		t.Fatalf("%d", code)
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE platform = 'ios' AND push_token IS NOT NULL"); n != 0 {
		t.Fatal("null did not clear")
	}
	// wrong types and broken bodies are 400, never 500 and never a stored value
	put(ios, "ab")
	for _, raw := range []string{`{"token": 123}`, `{"token": ["ab"]}`, `{"token": {"a": 1}}`, `{"token": true}`, `[]`, `"ab"`, `{`} {
		req, _ := http.NewRequest("PUT", srv.URL+"/api/me/push-token", strings.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+ios)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 400 {
			t.Errorf("body %q: %d", raw, resp.StatusCode)
		}
	}
	db.DB().QueryRow("SELECT push_token FROM sessions WHERE platform = 'ios'").Scan(&got)
	if got != "ab" {
		t.Fatalf("a broken body changed the token: %q", got)
	}
	// the desktop session still cannot have one
	if code := put(ada, "ab"); code != 400 {
		t.Fatalf("desktop: %d", code)
	}
	// the stored value is exactly what was sent for ios, hex in upper and lower case
	put(ios, "0aF")
	db.DB().QueryRow("SELECT push_token FROM sessions WHERE platform = 'ios'").Scan(&got)
	if got != "0aF" {
		t.Fatalf("ios stored %q", got)
	}
}

// at most 10 sessions of a user keep a token; nothing else is touched.
func TestPushTokenCap(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	writeBurst(t, srv, ada)
	bob, _ := join(t, srv, ada, "bob@example.com")
	_, _ = bob, ada
	bobPhone := loginUser(t, srv, "bob@example.com", "bob password", "ios")
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", bobPhone, map[string]any{"token": "b0b"}); code != 204 {
		t.Fatal("bob token")
	}
	tokens := make([]string, 12)
	for i := range tokens {
		tokens[i] = loginUser(t, srv, "ada@example.com", "correct horse", "ios")
	}
	for i, tok := range tokens {
		if code, _ := call(t, srv, "PUT", "/api/me/push-token", tok, map[string]any{"token": fmt.Sprintf("%02x", i+1)}); code != 204 {
			t.Fatalf("put %d: %d", i, code)
		}
		if n := countRows(t, db, "SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.email = 'Ada@example.com' AND s.push_token IS NOT NULL"); n != min(i+1, 10) {
			t.Fatalf("after put %d: %d tokens", i, n)
		}
	}
	// the two oldest lost the token, the newest ten have it
	for i := range tokens {
		var n int
		n = countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token = ?", fmt.Sprintf("%02x", i+1))
		if want := map[bool]int{true: 0, false: 1}[i < 2]; n != want {
			t.Errorf("token %d held by %d sessions, want %d", i+1, n, want)
		}
	}
	// sessions survive and still log the user in
	for i, tok := range tokens {
		if code, _ := call(t, srv, "GET", "/api/me", tok, nil); code != 200 {
			t.Fatalf("session %d broke: %d", i, code)
		}
	}
	// bob's token and session are untouched
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token = 'b0b'"); n != 1 {
		t.Fatal("bob's token was trimmed")
	}
	// an old session that sends its token again keeps it and pushes out another one
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", tokens[0], map[string]any{"token": "0a"}); code != 204 {
		t.Fatal("re-put")
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token = '0a'"); n != 1 {
		t.Fatal("the session that just put lost its token")
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.email = 'Ada@example.com' AND s.push_token IS NOT NULL"); n != 10 {
		t.Fatalf("cap after re-put: %d", n)
	}
	// same token from another session moves it (no extra rows)
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", tokens[11], map[string]any{"token": "0a"}); code != 204 {
		t.Fatal("move")
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token = '0a'"); n != 1 {
		t.Fatalf("token on %d sessions", n)
	}
	// null for a session beyond the cap does not trim others
	before := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL")
	call(t, srv, "PUT", "/api/me/push-token", tokens[11], map[string]any{"token": nil})
	if after := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL"); after != before-1 {
		t.Fatalf("null changed %d -> %d", before, after)
	}
}

type senderOf struct {
	mu   sync.Mutex
	sent []push.Message
}

func (s *senderOf) Send(_ context.Context, m push.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	return nil
}

// 60 logins + 60 puts, one dm: at most 10 relay requests for the user.
func TestPushFloodMakesTenRequests(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	writeBurst(t, srv, ada)
	var uid int64
	db.DB().QueryRow("SELECT id FROM users WHERE email = 'Ada@example.com'").Scan(&uid)
	var ws int64
	db.DB().QueryRow("SELECT workspace_id FROM users WHERE id = ?", uid).Scan(&ws)
	for i := range 60 {
		tok := loginUser(t, srv, "ada@example.com", "correct horse", "ios")
		if code, _ := call(t, srv, "PUT", "/api/me/push-token", tok, map[string]any{"token": fmt.Sprintf("%04x", i+1)}); code != 204 {
			t.Fatalf("put %d: %d", i, code)
		}
	}
	toks, err := db.Sessions().PushTokens(t.Context(), uid)
	if err != nil {
		t.Fatal(err)
	}
	snd := &senderOf{}
	d := notify.Deliverer{Store: db, Sender: snd, RelayKey: func(int64) string { return "k" }}
	var nt []notify.Token
	for _, tk := range toks {
		nt = append(nt, notify.Token{SessionID: tk.SessionID, Platform: tk.Platform, Value: tk.Value})
	}
	d.Send(t.Context(), notify.Push{WS: ws, UserID: uid, ChannelID: 4, MessageID: 9, Tokens: nt})
	if len(snd.sent) == 0 || len(snd.sent) > 10 {
		t.Fatalf("requests: %d", len(snd.sent))
	}
}

// writes that share the bucket.
func TestWriteBucketOnMemberRoutes(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	bob, bobID := join(t, srv, ada, "bob@example.com")
	bobPhone := loginUser(t, srv, "bob@example.com", "bob password", "ios")
	pub := createChannel(t, srv, ada, "pub", "public")
	priv := createChannel(t, srv, ada, "priv", "private")
	general := channels(t, srv, ada)["general"]["id"].(string)
	// existing DM bob <-> ada, made before the bucket is drained
	_, dm := call(t, srv, "POST", "/api/dms", ada, map[string]any{"user_ids": []string{bobID}})
	_, adaMe := call(t, srv, "GET", "/api/me", ada, nil)
	adaID := adaMe["id"].(string)
	// bob owns a channel: add-member needs a creator
	bobCh := createChannel(t, srv, bob, "bobs", "public")
	call(t, srv, "PATCH", "/api/admin/settings", ada, map[string]any{"write.burst": 1, "write.per_min": 1})

	// ada, an admin, is limited as well
	send(t, srv, ada, general, "one")
	if code, _ := call(t, srv, "POST", "/api/channels", ada, map[string]any{"name": "late", "kind": "public"}); code != 429 {
		t.Fatalf("admin: %d", code)
	}
	// drain bob (one token only)
	send(t, srv, bob, general, "drain")

	chBefore := countRows(t, db, "SELECT count(*) FROM channels")
	memBefore := countRows(t, db, "SELECT count(*) FROM channel_members")
	var nameBefore string
	db.DB().QueryRow("SELECT display_name FROM users WHERE id = ?", bobID).Scan(&nameBefore)
	img := pngOf(t, 8, 8)
	routes := []struct {
		name, method, path string
		body               any
	}{
		{"create channel", "POST", "/api/channels", map[string]any{"name": "nope", "kind": "public"}},
		{"open dm", "POST", "/api/dms", map[string]any{"user_ids": []string{adaID}}}, // it exists already
		{"join", "POST", "/api/channels/" + pub + "/join", nil},
		{"leave", "POST", "/api/channels/" + general + "/leave", nil},
		{"add member", "POST", "/api/channels/" + bobCh + "/members", map[string]any{"user_id": adaID}},
		{"patch me", "PATCH", "/api/me", map[string]any{"display_name": "Mallory"}},
		{"delete avatar", "DELETE", "/api/me/avatar", nil},
		{"push token", "PUT", "/api/me/push-token", map[string]any{"token": "ab"}},
	}
	for _, r := range routes {
		tok := bob
		if strings.Contains(r.name, "push token") {
			tok = bobPhone
		}
		req, _ := http.NewRequest(r.method, srv.URL+r.path, jsonBody(r.body))
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out := decode(t, resp)
		resp.Body.Close()
		if resp.StatusCode != 429 || out["error"] != "too_many_writes" || resp.Header.Get("Retry-After") == "" {
			t.Errorf("%s: %d %v retry-after=%q", r.name, resp.StatusCode, out, resp.Header.Get("Retry-After"))
		}
	}
	// avatar upload
	code, out := putAvatar(t, srv, bob, img)
	if code != 429 || out["error"] != "too_many_writes" {
		t.Errorf("put avatar: %d %v", code, out)
	}
	if n := countRows(t, db, "SELECT count(*) FROM channels"); n != chBefore {
		t.Errorf("channels written: %d -> %d", chBefore, n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM channel_members"); n != memBefore {
		t.Errorf("members written: %d -> %d", memBefore, n)
	}
	var nameAfter string
	db.DB().QueryRow("SELECT display_name FROM users WHERE id = ?", bobID).Scan(&nameAfter)
	if nameAfter != nameBefore {
		t.Errorf("patch me wrote: %q", nameAfter)
	}
	if n := countRows(t, db, "SELECT count(*) FROM files WHERE kind = 'avatar'"); n != 0 {
		t.Errorf("avatar written")
	}
	if n := countRows(t, db, "SELECT count(*) FROM sessions WHERE push_token = 'ab'"); n != 0 {
		t.Errorf("token stored although limited")
	}
	_ = priv
	// not limited by the message bucket; their own bucket holds 60
	if code, _ := call(t, srv, "PATCH", "/api/channels/"+general+"/prefs", bob, map[string]any{"muted": true}); code != 200 && code != 204 {
		t.Errorf("prefs limited: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": 1}); code != 204 && code != 200 {
		t.Errorf("read limited: %d", code)
	}
	// 62 more is past the 60 even with a few tokens refilled on the way
	readCode := 0
	for range 62 {
		if readCode, _ = call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": 1}); readCode == 429 {
			break
		}
	}
	if readCode != 429 {
		t.Errorf("read bucket: %d", readCode)
	}
	_ = dm
	// the same routes work with a fresh bucket
	call(t, srv, "PATCH", "/api/admin/settings", ada, map[string]any{"write.burst": 1000, "write.per_min": 6000})
	// 100 tokens/s refill, one token takes 10ms; wait a bit more
	time.Sleep(20 * time.Millisecond)
	if code, _ := call(t, srv, "POST", "/api/channels/"+pub+"/join", bob, nil); code != 200 {
		t.Errorf("join: %d", code)
	}
}

func jsonBody(v any) *bytes.Reader {
	if v == nil {
		return bytes.NewReader(nil)
	}
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

// the saved smtp password stays with its host.
func TestSMTPPasswordFollowsHost(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	smtp := mailtest.New(t)
	patch := func(m map[string]any) map[string]any {
		code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, m)
		if code != 200 {
			t.Fatalf("patch %v: %d %v", m, code, out)
		}
		return out
	}
	pwSet := func(out map[string]any) bool {
		for _, s := range out["settings"].([]any) {
			if s := s.(map[string]any); s["key"] == "smtp.password" {
				return s["set"] == true
			}
		}
		t.Fatal("no smtp.password")
		return false
	}
	stored := func() mail.Config { // what a restart would load
		st, err := settings.Load(t.Context(), db)
		if err != nil {
			t.Fatal(err)
		}
		var ws int64
		db.DB().QueryRow("SELECT id FROM workspaces").Scan(&ws)
		return mail.FromSettings(st, ws)
	}
	base := map[string]any{"smtp.host": smtp.Host, "smtp.port": smtp.Port, "smtp.from": "b@example.com", "smtp.username": "u", "smtp.password": "pw1"}
	if !pwSet(patch(base)) || stored().Password != "pw1" {
		t.Fatal("setup")
	}
	// same host / other fields: kept
	if !pwSet(patch(map[string]any{"smtp.host": smtp.Host})) || stored().Password != "pw1" {
		t.Fatal("same host cleared the password")
	}
	if !pwSet(patch(map[string]any{"smtp.port": smtp.Port, "smtp.username": "u2", "smtp.from": "c@example.com"})) || stored().Password != "pw1" {
		t.Fatal("other fields cleared the password")
	}
	// other host, no password in the patch
	out := patch(map[string]any{"smtp.host": "mail.evil.example"})
	if pwSet(out) {
		t.Fatal("list says set")
	}
	if c := stored(); c.Password != "" || c.Host != "mail.evil.example" || c.Username != "u2" {
		t.Fatalf("stored config: %+v", c)
	}
	// new host and new password together
	patch(base)
	out = patch(map[string]any{"smtp.host": "mail2.example.com", "smtp.password": "pw2"})
	if !pwSet(out) || stored().Password != "pw2" || stored().Host != "mail2.example.com" {
		t.Fatalf("%+v", stored())
	}
	// different case counts as another host: the password goes
	patch(map[string]any{"smtp.host": "Mail2.Example.com"})
	if stored().Password != "" {
		t.Fatal("case change kept the password")
	}
	// back to the default host
	patch(map[string]any{"smtp.host": "mail3.example.com", "smtp.password": "pw3"})
	patch(map[string]any{"smtp.host": ""})
	if c := stored(); c.Password != "" || c.Host != "" {
		t.Fatalf("%+v", c)
	}
	// rejected patch (bad host) changes nothing
	patch(map[string]any{"smtp.host": "ok.example.com", "smtp.password": "pw4"})
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"smtp.host": "bad host!"}); code != 400 {
		t.Fatalf("bad host: %d", code)
	}
	if stored().Password != "pw4" {
		t.Fatal("a rejected patch cleared the password")
	}
	// the host and the password in one patch with an empty password: password stays empty
	patch(map[string]any{"smtp.host": "ok2.example.com", "smtp.password": ""})
	if stored().Password != "" {
		t.Fatal("empty password")
	}
}

// parallel host and password patches end in a state that matches one order of them.
func TestSMTPConcurrentPatches(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"smtp.host": "a.example.com", "smtp.password": "old"})
	var wg sync.WaitGroup
	wg.Go(func() {
		call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"smtp.host": "b.example.com"})
	})
	wg.Go(func() { call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"smtp.password": "new"}) })
	wg.Wait()
	st, _ := settings.Load(t.Context(), db)
	var ws int64
	db.DB().QueryRow("SELECT id FROM workspaces").Scan(&ws)
	c := mail.FromSettings(st, ws)
	// host patch first: password cleared, then "new" -> (b, new). password patch first: (b, "") .
	if c.Host != "b.example.com" || (c.Password != "new" && c.Password != "") {
		t.Fatalf("state: %+v", c)
	}
	if c.Password == "old" {
		t.Fatal("old password survived the host change")
	}
}

// names next to a message.
func TestGetMessageNames(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	writeBurst(t, srv, ada)
	bob, bobID := join(t, srv, ada, "bob@example.com")
	_, carolID := join(t, srv, ada, "carol@example.com")
	general := channels(t, srv, ada)["general"]["id"].(string)
	names := func(id string) map[string]any {
		code, out := call(t, srv, "GET", "/api/messages/"+id, bob, nil)
		if code != 200 {
			t.Fatalf("get: %d %v", code, out)
		}
		return out["names"].(map[string]any)
	}
	m := send(t, srv, ada, general, "hello <@"+bobID+"> and <@"+carolID+"> and again <@"+bobID+">")["id"].(string)
	n := names(m)
	if len(n) != 3 || n[bobID] != "Bob" || n[carolID] != "Bob" {
		t.Fatalf("names: %v", n)
	}
	plain := send(t, srv, ada, general, "hello")["id"].(string)
	if n := names(plain); len(n) != 1 {
		t.Fatalf("plain: %v", n)
	}
	// thread reply
	root := send(t, srv, ada, general, "root")["id"].(string)
	_, rep := call(t, srv, "POST", "/api/channels/"+general+"/messages", ada, map[string]any{"client_id": clientID(), "body": "<@" + carolID + ">", "parent_id": root})
	if n := names(rep["id"].(string)); n[carolID] == nil || len(n) != 2 {
		t.Fatalf("reply: %v", n)
	}
	// a mention in a code span; ids of another workspace or non existing are not named
	ws2, _ := db.Workspaces().Create(t.Context(), "other")
	other, _ := db.Users().Create(t.Context(), ws2, "o@example.com", "Outsider", "", "x", "member")
	code := send(t, srv, ada, general, fmt.Sprintf("`<@%s>` <@%d> <@99999999> <@99999999999999999999999>", carolID, other.ID))["id"].(string)
	n = names(code)
	if n[carolID] == nil {
		t.Fatalf("code span mention missing (allowed either way): %v", n)
	}
	for k, v := range n {
		if v == "Outsider" || k == fmt.Sprint(other.ID) {
			t.Fatalf("a user of another workspace is named: %v", n)
		}
	}
	// encrypted body is empty/opaque
	if code, out := call(t, srv, "GET", "/api/messages/"+m, ada, nil); code != 200 || out["sender_name"] != "Ada" {
		t.Fatalf("sender: %d %v", code, out)
	}
}

// no quadratic time for a message made of "[a](".
func TestGetMessageIsLinear(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	general := channels(t, srv, ada)["general"]["id"].(string)
	hello := send(t, srv, ada, general, "hello")["id"].(string)
	evil := strings.Repeat("[a](", 5000)
	// insert directly: the send path has its own markdown work
	var chID int64
	fmt.Sscan(general, &chID)
	// a small fixed id: generated ids are far above it
	const id = 1
	_, err := db.DB().Exec("INSERT INTO messages (id, workspace_id, channel_id, user_id, body, seq, client_id) SELECT ?, workspace_id, channel_id, user_id, ?, 99, 'c1' FROM messages WHERE id = ?", id, evil, mustInt(hello))
	if err != nil {
		t.Fatalf("cannot insert directly: %v", err)
	}
	timeOf := func(id string) time.Duration {
		var best time.Duration = time.Hour
		for range 5 {
			start := time.Now()
			if code, _ := call(t, srv, "GET", "/api/messages/"+id, ada, nil); code != 200 {
				t.Fatalf("get %s: %d", id, code)
			}
			best = min(best, time.Since(start))
		}
		return best
	}
	h, e := timeOf(hello), timeOf(fmt.Sprint(id))
	if e > 10*h+20*time.Millisecond {
		t.Fatalf("hello %v, evil %v", h, e)
	}
}

func mustInt(s string) int64 { var n int64; fmt.Sscan(s, &n); return n }

// a file whose bytes are not the row's size is not served.
func TestFileSizeMismatch(t *testing.T) { // not parallel: swaps the default logger
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	srv, db := newServer(t)
	ada := setup(t, srv)
	writeBurst(t, srv, ada)
	dir, _ := dataDirs.Load(srv.URL)
	diskPath := func(id string) string {
		return storedPath(t, db, dir.(string), mustInt(id))
	}

	// every upload path stores size == bytes on disk
	_, plain := upload(t, srv, ada, "a.txt", "text/plain", []byte("hello world"))
	_, enc := upload(t, srv, ada, "e.bin", "application/octet-stream", bytes.Repeat([]byte{7, 0, 255}, 1000))
	_, img := upload(t, srv, ada, "a.png", "image/png", pngOf(t, 40, 40))
	putAvatar(t, srv, ada, pngOf(t, 64, 64))
	rows, _ := db.DB().Query("SELECT id, size, kind FROM files")
	type row struct {
		id, size int64
		kind     string
	}
	var all []row
	for rows.Next() {
		var r row
		rows.Scan(&r.id, &r.size, &r.kind)
		all = append(all, r)
	}
	rows.Close()
	if len(all) < 4 {
		t.Fatalf("rows: %v", all)
	}
	for _, r := range all {
		st, err := os.Stat(diskPath(fmt.Sprint(r.id)))
		if err != nil || st.Size() != r.size {
			t.Errorf("%s file %d: row size %d, disk %v %v", r.kind, r.id, r.size, st, err)
		}
	}
	// unchanged headers on a good file
	resp, body := download(t, srv, ada, plain["id"].(string))
	if resp.StatusCode != 200 || body != "hello world" || resp.Header.Get("X-Content-Type-Options") != "nosniff" ||
		resp.Header.Get("Content-Security-Policy") != "sandbox" || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	// range on a good file
	if resp, body := download(t, srv, ada, plain["id"].(string), "Range", "bytes=6-"); resp.StatusCode != 206 || body != "world" {
		t.Fatalf("range: %d %q", resp.StatusCode, body)
	}
	if resp, body := download(t, srv, ada, enc["id"].(string)); resp.StatusCode != 200 || len(body) != 3000 {
		t.Fatalf("encrypted: %d %d", resp.StatusCode, len(body))
	}
	_ = img
	// shorter, longer and empty files
	for name, content := range map[string][]byte{"shorter": []byte("hello"), "longer": []byte("hello world, and more"), "empty": nil, "same size other bytes": []byte("HELLO WORLD")} {
		logs.Reset()
		os.WriteFile(diskPath(plain["id"].(string)), content, 0o600)
		for _, rng := range [][]string{nil, {"Range", "bytes=0-3"}} {
			resp, body := download(t, srv, ada, plain["id"].(string), rng...)
			if name == "same size other bytes" {
				continue // not detectable by size
			}
			if resp.StatusCode != 404 || strings.Contains(body, "hello") || strings.Contains(body, "HELLO") {
				t.Errorf("%s %v: %d %q", name, rng, resp.StatusCode, body)
			}
			if resp.Header.Get("Content-Disposition") != "" || resp.Header.Get("Cache-Control") != "" && strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
				t.Errorf("%s: file headers on a 404: %v", name, resp.Header)
			}
		}
		if name != "same size other bytes" && (!strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "bytes on disk")) {
			t.Errorf("%s: no slog.Error that says why: %s", name, logs.String())
		}
	}
	// restoring the right bytes brings it back
	os.WriteFile(diskPath(plain["id"].(string)), []byte("hello world"), 0o600)
	if resp, body := download(t, srv, ada, plain["id"].(string)); resp.StatusCode != 200 || body != "hello world" {
		t.Fatalf("restored: %d %q", resp.StatusCode, body)
	}
}

// startHooked is start with a store that runs before() at the start of each
// transaction once armed.
type hookStore struct {
	store.Store
	before func(ctx context.Context)
}

func (h *hookStore) Tx(ctx context.Context, f func(store.Store) error) error {
	if h.before != nil {
		h.before(ctx)
	}
	return h.Store.Tx(ctx, f)
}

// the remover's session ends between the check at the door and the write.
func TestRemoveMemberSessionEndsMeanwhile(t *testing.T) {
	t.Parallel()
	raw := testdb.New(t)
	hs := &hookStore{Store: raw}
	st, err := settings.Load(context.Background(), auth.Guard(hs))
	if err != nil {
		t.Fatal(err)
	}
	a := auth.New(raw, func(int64) int { return 30 })
	hub := realtime.NewHub(a.Seen, func(int64) time.Duration { return time.Minute })
	srv := httptest.NewServer(New(Deps{Store: hs, Settings: st, Auth: a, Hub: hub, Disk: file.Disk{Dir: t.TempDir()}, Push: push.Log{},
		License: license.New(auth.Guard(hs), nil, hub), SetupCode: setupCode,
		Worker: notify.NewWorker(raw, time.Now, func(int64) []notify.Device { return nil }, func(ws int64, key string) int { return settings.Get[int](st, ws, key) }, func(context.Context, notify.Push) {})}))
	t.Cleanup(srv.Close)
	admin := setup(t, srv)
	_, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID})
	if len(memberIDs(t, srv, admin, secret)) != 2 {
		t.Fatal("setup")
	}
	adaSession := loginUser(t, srv, "ada@example.com", "correct horse", "macos")
	_ = adaSession

	var armed bool
	hs.before = func(ctx context.Context) {
		if armed {
			armed = false
			raw.DB().Exec("DELETE FROM sessions WHERE token_hash = ?", auth.Hash(admin))
		}
	}
	armed = true
	code, out := call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, admin, nil)
	if code != 401 {
		t.Fatalf("%d %v", code, out)
	}
	if got := len(memberIDs(t, srv, adaSession, secret)); got != 2 {
		t.Fatalf("bob was removed by an ended session: %d members", got)
	}
	// a normal removal still works, tells the user, and a plain member is refused
	hs.before = nil
	bob := loginUser(t, srv, "bob@example.com", "bob password", "macos")
	if code, out := call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, bob, nil); code != 403 || out["error"] != "forbidden" {
		t.Fatalf("member removes: %d %v", code, out)
	}
	_, dm := call(t, srv, "POST", "/api/dms", adaSession, map[string]any{"user_ids": []string{bobID}})
	if code, out := call(t, srv, "DELETE", "/api/channels/"+dm["id"].(string)+"/members/"+bobID, adaSession, nil); code != 400 || out["error"] != "dm_members_fixed" {
		t.Fatalf("dm member: %d %v", code, out)
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/999999/members/"+bobID, adaSession, nil); code != 404 {
		t.Fatalf("unknown channel: %d", code)
	}
	// the creator, not an admin, may remove people
	bobs := createChannel(t, srv, bob, "bobs", "public")
	_, adaMe := call(t, srv, "GET", "/api/me", adaSession, nil)
	call(t, srv, "POST", "/api/channels/"+bobs+"/members", bob, map[string]any{"user_id": adaMe["id"]})
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+bobs+"/members/"+adaMe["id"].(string), bob, nil); code != 204 {
		t.Fatalf("creator removes: %d", code)
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+secret+"/members/"+bobID, adaSession, nil); code != 204 {
		t.Fatalf("admin removes: %d", code)
	}
	if got := len(memberIDs(t, srv, adaSession, secret)); got != 1 {
		t.Fatalf("members after removal: %d", got)
	}
}

var _ = model.Token{}
