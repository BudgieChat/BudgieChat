package server

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/file/s3test"
	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
)

// jobs runs the background jobs once by hand.
func jobs(t *testing.T, srv *httptest.Server) {
	t.Helper()
	w, _ := workers.Load(srv.URL)
	j := w.(*notify.Worker).Reminders.(interface {
		EraseDue(context.Context) error
		ExportDue(context.Context) error
	})
	if err := j.EraseDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := j.ExportDue(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func proof(password string) map[string]any { return map[string]any{"auth_key": authKey(password)} }

func joinAdmin(t *testing.T, srv *httptest.Server, admin, email string) (token, id string) {
	t.Helper()
	code, out := accept(t, srv, invite(t, srv, admin, "admin"), email, "bob password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	return out["token"].(string), out["user"].(map[string]any)["id"].(string)
}

func dmWith(t *testing.T, srv *httptest.Server, token, other string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/dms", token, map[string]any{"user_ids": []string{other}})
	if code != 200 {
		t.Fatalf("dm: %d %v", code, out)
	}
	return out["id"].(string)
}

func sendFile(t *testing.T, srv *httptest.Server, token, channel, body, name, data string) (message, file string) {
	t.Helper()
	code, up := upload(t, srv, token, name, "text/plain", []byte(data))
	if code != 201 {
		t.Fatalf("upload: %d %v", code, up)
	}
	code, m := call(t, srv, "POST", "/api/channels/"+channel+"/messages", token,
		map[string]any{"client_id": clientID(), "body": body, "file_ids": []any{up["id"]}})
	if code != 201 {
		t.Fatalf("send: %d %v", code, m)
	}
	return m["id"].(string), up["id"].(string)
}

// leftIn looks for words in every table, the search index too, and in every file under dir.
func leftIn(t *testing.T, db *sqlite.Store, dir string, words ...string) {
	t.Helper()
	copied := filepath.Join(t.TempDir(), "copy.db")
	if _, err := db.DB().Exec("VACUUM INTO ?", copied); err != nil {
		t.Fatal(err)
	}
	look := func(p string) {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range words {
			if bytes.Contains(bytes.ToLower(b), []byte(strings.ToLower(w))) {
				t.Errorf("%q is still in %s", w, filepath.Base(p))
			}
		}
	}
	look(copied)
	filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			look(p)
		}
		return nil
	})
}

// Everything of the deleted person goes; everything of the others stays.
func TestDeleteAccount(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	dir, _ := dataDirs.Load(srv.URL)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	bob, bobID := join(t, srv, admin, "zanzibar@example.com")
	if code, out := call(t, srv, "PATCH", "/api/me", bob, map[string]any{"display_name": "Quixotic Name", "title": "Xylophonist"}); code != 200 {
		t.Fatalf("patch: %d %v", code, out)
	}
	general := channels(t, srv, admin)["general"]["id"].(string)

	root := send(t, srv, admin, general, "keepsake root <@"+bobID+">")["id"].(string)
	mine, _ := sendFile(t, srv, admin, general, "keepsake file", "keep.txt", "keepsakebytes")
	bobMsg, _ := sendFile(t, srv, bob, general, "wombat secret", "wombatfile.txt", "wombatbytes")
	if code, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", bob,
		map[string]any{"client_id": clientID(), "body": "wombat reply", "parent_id": root}); code != 201 {
		t.Fatalf("reply: %d %v", code, out)
	}
	if code, _ := call(t, srv, "PUT", "/api/messages/"+mine+"/reactions/👍", bob, nil); code != 204 {
		t.Fatal(code)
	}
	if code, _ := call(t, srv, "PUT", "/api/messages/"+mine+"/reactions/👍", admin, nil); code != 204 {
		t.Fatal(code)
	}
	if code, _ := upload(t, srv, bob, "wombatunused.txt", "text/plain", []byte("wombatunusedbytes")); code != 201 {
		t.Fatal(code)
	}
	dm := dmWith(t, srv, bob, adminID)
	send(t, srv, bob, dm, "")
	keptDM := send(t, srv, admin, dm, "")["id"].(string)
	remind(t, srv, bob, mine)
	dueNow(t, db)
	fire(t, srv)
	if code, _ := call(t, srv, "POST", "/api/invites", bob, nil); code != 403 {
		t.Fatal(code)
	}
	// an invite for their email could bring a deactivated account back
	back := inviteWith(t, srv, admin, map[string]any{"email": "zanzibar@example.com"})
	reset := resetLink(t, srv, admin, bobID)
	ws := dial(t, srv, bob)

	code, out := call(t, srv, "POST", "/api/me/verify", bob, proof("bob password"))
	if code != 200 || out["messages"] != 3.0 || out["files"] != 2.0 || out["only_admin"] != false {
		t.Fatalf("verify: %d %v", code, out)
	}
	code, out = call(t, srv, "DELETE", "/api/me", bob, proof("bob password"))
	if code != 202 || out["erasure"].(map[string]any)["total"] != 3.0 {
		t.Fatalf("delete: %d %v", code, out)
	}
	if c := closeCode(t, ws); c != 4001 {
		t.Fatalf("socket: %d", c)
	}
	// closed at once, before the job ran
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 401 {
		t.Fatalf("old session: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/login", "", map[string]any{"email": "zanzibar@example.com", "auth_key": authKey("bob password"), "device": app}); code != 401 {
		t.Fatalf("login: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/reset/"+reset, "", map[string]any{
		"auth_key": authKey("new password"), "salt": testSalt, "key": freshKey(), "device": app}); code != 404 {
		t.Fatalf("reset link: %d", code)
	}
	if code, _ := accept(t, srv, back, "zanzibar@example.com", "x"); code != 404 {
		t.Fatalf("invite: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/reset-link", admin, nil); code != 404 {
		t.Fatalf("new reset link: %d", code)
	}

	jobs(t, srv)
	_, list := call(t, srv, "GET", "/api/admin/erasures", admin, nil)
	e := list["erasures"].([]any)[0].(map[string]any)
	if e["finished_at"] == nil || e["done"] != 3.0 || e["by_self"] != true || e["user_id"] != bobID {
		t.Fatalf("erasure: %v", e)
	}
	leftIn(t, db, dir.(string), "zanzibar", "Quixotic", "Xylophonist", "wombat")
	for table, q := range map[string]string{
		"live messages": "SELECT count(*) FROM messages WHERE user_id = ?1 AND deleted_at IS NULL",
		"files":         "SELECT count(*) FROM files WHERE uploader_id = ?1",
		"queued files":  "SELECT count(*) FROM erasure_files WHERE ?1 = ?1",
		"reactions":     "SELECT count(*) FROM reactions WHERE user_id = ?1",
		"mentions":      "SELECT count(*) FROM mentions WHERE user_id = ?1",
		"sessions":      "SELECT count(*) FROM sessions WHERE user_id = ?1",
		"keys":          "SELECT count(*) FROM user_keys WHERE user_id = ?1",
		"reminders":     "SELECT count(*) FROM reminders WHERE user_id = ?1",
		"follows":       "SELECT count(*) FROM thread_follows WHERE user_id = ?1",
		"memberships":   "SELECT count(*) FROM channel_members m JOIN channels c ON c.id = m.channel_id WHERE m.user_id = ?1 AND c.kind <> 'dm'",
	} {
		if n := countRows(t, db, q, bobID); n != 0 {
			t.Errorf("%s left: %d", table, n)
		}
	}

	// the others keep everything
	_, page := call(t, srv, "GET", "/api/channels/"+general+"/messages", admin, nil)
	got := map[string]map[string]any{}
	for _, m := range page["messages"].([]any) {
		got[m.(map[string]any)["id"].(string)] = m.(map[string]any)
	}
	if got[root]["body"] != "keepsake root <@"+bobID+">" || got[root]["reply_count"] != 0.0 || got[bobMsg]["deleted"] != true {
		t.Fatalf("messages: %v", got)
	}
	r := got[mine]["reactions"].([]any)
	if len(r) != 1 || len(r[0].(map[string]any)["user_ids"].([]any)) != 1 {
		t.Fatalf("reactions: %v", r)
	}
	f := got[mine]["files"].([]any)[0].(map[string]any)["id"].(string)
	if resp, body := download(t, srv, admin, f); resp.StatusCode != 200 || body != "keepsakebytes" {
		t.Fatalf("file: %d %q", resp.StatusCode, body)
	}
	live := 0
	for _, m := range dmMessages(t, srv, admin, dm) {
		if m["deleted"] != true {
			live++
			if m["id"] != keptDM {
				t.Errorf("not the admin's message: %v", m)
			}
		}
	}
	if live != 1 {
		t.Fatalf("dm: %d live messages", live)
	}
	if n := countRows(t, db, "SELECT storage_used FROM workspaces"); n != len("keepsakebytes") {
		t.Errorf("quota: %d", n)
	}
	// the name is gone from the list, the email is free again
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	for _, u := range users["users"].([]any) {
		if u := u.(map[string]any); u["id"] == bobID && (u["deleted"] != true || u["email"] != "" || u["display_name"] != "Deleted user" || u["nick"] != nil || u["key"] != nil) {
			t.Fatalf("user: %v", u)
		}
	}
	if _, id := join(t, srv, admin, "zanzibar@example.com"); id == bobID {
		t.Fatal("the deleted account came back")
	}
}

// Each rule holds for a request that skips the clients.
func TestDeleteAccountRefuses(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, hook := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"name": "ci", "channel_id": general})
	botID := ""
	_, users := call(t, srv, "GET", "/api/users", admin, nil)
	for _, u := range users["users"].([]any) {
		if u := u.(map[string]any); u["bot"] == true {
			botID = u["id"].(string)
		}
	}
	if botID == "" {
		t.Fatalf("no webhook user: %v", hook)
	}
	other, _ := advOther(t, db)
	with := func(kv ...any) map[string]any {
		m := proof("correct horse")
		for i := 0; i < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	}
	if _, v := call(t, srv, "POST", "/api/me/verify", admin, proof("correct horse")); v["webhooks"] != 1.0 || v["only_admin"] != true {
		t.Fatalf("verify: %v", v)
	}
	for name, c := range map[string]struct {
		method, path, token string
		body                any
		code                int
		err                 string
	}{
		"no session":            {"DELETE", "/api/me", "", with(), 401, "unauthorized"},
		"no body":               {"DELETE", "/api/me", bob, nil, 400, "invalid_input"},
		"no password":           {"DELETE", "/api/me", bob, map[string]any{}, 400, "invalid_input"},
		"short key":             {"DELETE", "/api/me", bob, map[string]any{"auth_key": b64(5)}, 400, "invalid_input"},
		"wrong password":        {"DELETE", "/api/me", bob, with(), 403, "wrong_password"},
		"someone else's id":     {"DELETE", "/api/me", bob, map[string]any{"auth_key": authKey("bob password"), "user_id": adminID}, 400, "invalid_input"},
		"only admin":            {"DELETE", "/api/me", admin, with(), 409, "last_admin"},
		"member deletes admin":  {"DELETE", "/api/users/" + adminID, bob, map[string]any{"auth_key": authKey("bob password"), "email": "Ada@example.com"}, 403, "forbidden"},
		"no session, admin":     {"DELETE", "/api/users/" + bobID, "", with("email", "bob@example.com"), 401, "unauthorized"},
		"target's password":     {"DELETE", "/api/users/" + bobID, admin, map[string]any{"auth_key": authKey("bob password"), "email": "bob@example.com"}, 403, "wrong_password"},
		"no email":              {"DELETE", "/api/users/" + bobID, admin, with(), 400, "email_mismatch"},
		"other email":           {"DELETE", "/api/users/" + bobID, admin, with("email", "ada@example.com"), 400, "email_mismatch"},
		"self":                  {"DELETE", "/api/users/" + adminID, admin, with("email", "ada@example.com"), 400, "cannot_delete_self"},
		"webhook":               {"DELETE", "/api/users/" + botID, admin, with("email", ""), 400, "invalid_input"},
		"unknown":               {"DELETE", "/api/users/123", admin, with("email", ""), 404, "not_found"},
		"bad id":                {"DELETE", "/api/users/x", admin, with(), 404, "not_found"},
		"member verifies other": {"POST", "/api/me/verify", bob, map[string]any{"auth_key": authKey("bob password"), "user_id": adminID}, 403, "forbidden"},
		"verify webhook":        {"POST", "/api/me/verify", admin, with("user_id", botID), 400, "invalid_input"},
		"member lists":          {"GET", "/api/admin/erasures", bob, nil, 403, "forbidden"},
		"member retries":        {"POST", "/api/admin/erasures/1/retry", bob, nil, 403, "forbidden"},
		"retry unknown":         {"POST", "/api/admin/erasures/1/retry", admin, nil, 404, "not_found"},
	} {
		if code, out := call(t, srv, c.method, c.path, c.token, c.body); code != c.code || out["error"] != c.err {
			t.Errorf("%s: %d %v", name, code, out)
		}
	}
	// the other workspace's admin has no password there, so look at the store's own check too
	if code, out := call(t, srv, "DELETE", "/api/users/"+bobID, other, map[string]any{"auth_key": authKey("x"), "email": "bob@example.com"}); code != 403 {
		t.Errorf("other workspace: %d %v", code, out)
	}
	var ows int64
	db.DB().QueryRow("SELECT workspace_id FROM users WHERE email = 'o@example.com'").Scan(&ows)
	var bobN int64
	db.DB().QueryRow("SELECT id FROM users WHERE email = 'bob@example.com'").Scan(&bobN)
	if _, _, err := db.Privacy().CloseAccount(t.Context(), ows, bobN, false, 0, time.Now()); err == nil {
		t.Error("closed an account of another workspace")
	}
	// a browser on another site
	req, _ := http.NewRequest("DELETE", srv.URL+"/api/me", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+bob)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("cross site: %d", resp.StatusCode)
	}
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE deleted_at IS NOT NULL OR deactivated_at IS NOT NULL"); n != 0 {
		t.Fatalf("%d accounts closed", n)
	}
	if n := countRows(t, db, "SELECT count(*) FROM erasures"); n != 0 {
		t.Fatalf("%d erasures", n)
	}
}

// A stolen session cannot guess the password through the deletion.
func TestDeleteAccountGuessing(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	last := 0
	for range 11 {
		last, _ = call(t, srv, "DELETE", "/api/me", bob, proof("guess"))
	}
	if last != 429 {
		t.Fatalf("after 11 guesses: %d", last)
	}
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 429 {
		t.Fatalf("right password after the limit: %d", code)
	}
}

// An admin deletes someone; a repeated request finds the same job.
func TestAdminDeletesUser(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	_, bobID := join(t, srv, admin, "bob@example.com")
	body := map[string]any{"auth_key": authKey("correct horse"), "email": " BOB@example.com "}
	code, first := call(t, srv, "DELETE", "/api/users/"+bobID, admin, body)
	if code != 202 || first["erasure"].(map[string]any)["by_self"] != false {
		t.Fatalf("delete: %d %v", code, first)
	}
	code, again := call(t, srv, "DELETE", "/api/users/"+bobID, admin, body)
	if code != 202 || again["erasure"].(map[string]any)["id"] != first["erasure"].(map[string]any)["id"] {
		t.Fatalf("again: %d %v", code, again)
	}
	if n := countRows(t, db, "SELECT count(*) FROM erasures"); n != 1 {
		t.Fatalf("%d erasures", n)
	}
	if code, _ := call(t, srv, "GET", "/api/me", admin, nil); code != 200 {
		t.Fatalf("the admin's own session: %d", code)
	}
	checkWire(t, "erasure", first, map[string]bool{})
}

// Two admins who delete themselves at the same time: one stays.
func TestLastTwoAdmins(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	eve, _ := joinAdmin(t, srv, admin, "eve@example.com")
	var wg sync.WaitGroup
	for token, pass := range map[string]string{admin: "correct horse", eve: "bob password"} {
		wg.Go(func() { call(t, srv, "DELETE", "/api/me", token, proof(pass)) })
	}
	wg.Wait()
	if n := countRows(t, db, "SELECT count(*) FROM users WHERE role = 'admin' AND deactivated_at IS NULL"); n != 1 {
		t.Fatalf("%d admins left", n)
	}
}

// What was running when the account closed leaves nothing behind.
func TestDeleteAccountHeldRequests(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	msg := hold(t, srv, "POST", "/api/channels/"+general+"/messages", bob, map[string]any{"client_id": clientID(), "body": "late"})
	again := hold(t, srv, "DELETE", "/api/me", bob, proof("bob password"))
	export := hold(t, srv, "POST", "/api/me/export", bob, proof("bob password"))
	up := holdUpload(t, srv, db, bob, false)
	half := holdUpload(t, srv, db, bob, true)
	if code, out := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatalf("delete: %d %v", code, out)
	}
	jobs(t, srv)
	for name, f := range map[string]func() int{"message": msg, "delete": again, "export": export, "upload": up, "half an upload": half} {
		if code := f(); code/100 == 2 {
			t.Errorf("held %s: %d", name, code)
		}
	}
	if n := countRows(t, db, "SELECT (SELECT count(*) FROM messages WHERE user_id = ?1) + (SELECT count(*) FROM files WHERE uploader_id = ?1) + (SELECT count(*) FROM exports)", bobID); n != 0 {
		t.Fatalf("%d rows written after the deletion", n)
	}
}

// S3 is down: the job says so, waits, and goes on when it is back.
func TestDeleteAccountStorageDown(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	fake := s3test.New(t)
	useS3(t, srv, admin, fake)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	sendFile(t, srv, bob, general, "x", "a.txt", "wombatbytes")
	if len(fake.Keys()) != 1 {
		t.Fatalf("keys: %v", fake.Keys())
	}
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"s3.secret_key": ""}); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
	jobs(t, srv)
	get := func() map[string]any {
		_, out := call(t, srv, "GET", "/api/admin/erasures", admin, nil)
		return out["erasures"].([]any)[0].(map[string]any)
	}
	e := get()
	if e["error"] != "storage" || e["finished_at"] != nil || len(fake.Keys()) != 1 {
		t.Fatalf("storage down: %v", e)
	}
	useS3(t, srv, admin, fake)
	jobs(t, srv) // not due yet
	if get()["finished_at"] != nil {
		t.Fatal("did not wait")
	}
	if code, _ := call(t, srv, "POST", "/api/admin/erasures/"+e["id"].(string)+"/retry", admin, nil); code != 204 {
		t.Fatal(code)
	}
	jobs(t, srv)
	if e = get(); e["finished_at"] == nil || e["error"] != nil || len(fake.Keys()) != 0 {
		t.Fatalf("after retry: %v, keys %v", e, fake.Keys())
	}
	if n := countRows(t, db, "SELECT count(*) FROM erasure_files"); n != 0 {
		t.Fatal(n)
	}
}

// The server stops in the middle; the next start finishes.
func TestDeleteAccountResumes(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	for range 90 {
		send(t, srv, bob, general, "x")
	}
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	w, _ := workers.Load(srv.URL)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		for ctx.Err() == nil {
			var done int
			db.DB().QueryRow("SELECT done FROM erasures").Scan(&done)
			if done > 0 {
				stop()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	w.(*notify.Worker).Reminders.(interface{ EraseDue(context.Context) error }).EraseDue(ctx)
	left := countRows(t, db, "SELECT count(*) FROM messages WHERE user_id = ? AND deleted_at IS NULL", bobID)
	if left == 0 || left == 90 {
		t.Fatalf("not in the middle: %d left", left)
	}
	jobs(t, srv)
	if n := countRows(t, db, "SELECT count(*) FROM erasures WHERE finished_at IS NOT NULL AND done = 90"); n != 1 {
		t.Fatal("not finished")
	}
	if n := countRows(t, db, "SELECT count(*) FROM messages WHERE user_id = ? AND deleted_at IS NULL", bobID); n != 0 {
		t.Fatalf("%d messages left", n)
	}
}

// holdUpload starts an upload and stops before its body, or in the middle of it
// once the server has a row for it. finish sends the rest.
func holdUpload(t *testing.T, srv *httptest.Server, db *sqlite.Store, token string, half bool) (finish func() int) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	pw, _ := mw.CreateFormFile("file", "late.txt")
	pw.Write(bytes.Repeat([]byte("late "), 20_000))
	mw.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintf(c, "POST /api/files HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer %s\r\nContent-Type: %s\r\n"+
		"Content-Length: %d\r\nExpect: 100-continue\r\n\r\n", token, mw.FormDataContentType(), body.Len())
	r := bufio.NewReader(c)
	if line, err := r.ReadString('\n'); err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("no 100 continue: %q %v", line, err)
	}
	r.ReadString('\n')
	if half {
		c.Write(body.Next(50_000))
		for i := 0; countRows(t, db, "SELECT count(*) FROM files WHERE state = 'uploading'") == 0; i++ {
			if i > 500 {
				t.Fatal("no upload row")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return func() int {
		c.Write(body.Bytes())
		resp, err := http.ReadResponse(r, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
}

func useS3(t *testing.T, srv *httptest.Server, admin string, fake *s3test.Server) {
	t.Helper()
	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"files.storage": "s3", "s3.endpoint": fake.URL,
		"s3.bucket": "budgie", "s3.access_key": "key", "s3.secret_key": "secret"}); code != 200 {
		t.Fatalf("settings: %d %v", code, out)
	}
}

func getExport(t *testing.T, srv *httptest.Server, token string, header ...string) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest("GET", srv.URL+"/api/me/export/file", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, b
}

func TestExport(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	dir, _ := dataDirs.Load(srv.URL)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	private := createChannel(t, srv, admin, "hush", "private")
	if code, out := call(t, srv, "POST", "/api/channels/"+private+"/members", admin, map[string]any{"user_id": bobID}); code/100 != 2 {
		t.Fatalf("add: %d %v", code, out)
	}
	send(t, srv, admin, general, "not bobs words")
	send(t, srv, bob, general, "bobs words")
	send(t, srv, bob, private, "left behind")
	sendFile(t, srv, bob, general, "", "../../etc/evil.txt", "filebytes")
	db.DB().Exec("UPDATE files SET name = '../../etc/evil.txt'") // a name from before the upload cleaned them
	dm := dmWith(t, srv, bob, myID(t, srv, admin))
	send(t, srv, bob, dm, "")
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+private+"/members/"+bobID, admin, nil); code != 204 {
		t.Fatal(code)
	}

	for name, c := range map[string]struct {
		body map[string]any
		code int
	}{"no password": {nil, 400}, "wrong password": {proof("nope"), 403}} {
		if code, _ := call(t, srv, "POST", "/api/me/export", bob, c.body); code != c.code {
			t.Errorf("%s: %d", name, code)
		}
	}
	if _, out := call(t, srv, "GET", "/api/me/export", bob, nil); out["state"] != "none" {
		t.Fatalf("status: %v", out)
	}
	if code, out := call(t, srv, "POST", "/api/me/export", bob, proof("bob password")); code != 202 || out["state"] != "preparing" {
		t.Fatalf("start: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/me/export", bob, proof("bob password")); code != 202 {
		t.Fatalf("while one runs: %d", code)
	}
	if n := countRows(t, db, "SELECT count(*) FROM exports"); n != 1 {
		t.Fatal(n)
	}
	if resp, _ := getExport(t, srv, bob); resp.StatusCode != 404 {
		t.Fatalf("not ready: %d", resp.StatusCode)
	}
	jobs(t, srv)
	if _, out := call(t, srv, "GET", "/api/me/export", bob, nil); out["state"] != "ready" || out["expires_at"] == nil {
		t.Fatalf("status: %v", out)
	}
	if code, out := call(t, srv, "POST", "/api/me/export", bob, proof("bob password")); code != 429 || out["error"] != "export_too_soon" {
		t.Fatalf("again: %d %v", code, out)
	}
	_, botDM := budgie(t, srv, bob)
	if list := dmMessages(t, srv, bob, botDM); len(list) != 1 || !strings.Contains(list[0]["body"].(string), "copy of your data is ready") {
		t.Fatalf("bot: %v", list)
	}

	resp, b := getExport(t, srv, bob)
	if resp.StatusCode != 200 || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("Content-Type") != "application/zip" {
		t.Fatalf("file: %d %v", resp.StatusCode, resp.Header)
	}
	if part, tail := getExport(t, srv, bob, "Range", "bytes=10-"); part.StatusCode != 206 || !bytes.Equal(tail, b[10:]) {
		t.Fatalf("range: %d", part.StatusCode)
	}
	if resp, _ := getExport(t, srv, admin); resp.StatusCode != 404 {
		t.Fatalf("someone else's: %d", resp.StatusCode)
	}
	if resp, _ := getExport(t, srv, "nope"); resp.StatusCode != 401 {
		t.Fatalf("no session: %d", resp.StatusCode)
	}
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	all := ""
	for _, f := range z.File {
		if strings.Contains(f.Name, "..") || !filepath.IsLocal(f.Name) {
			t.Errorf("name %q", f.Name)
		}
		r, _ := f.Open()
		data, _ := io.ReadAll(r)
		all += f.Name + "\n" + string(data) + "\n"
		if f.Name == "messages.jsonl" && strings.Count(string(data), "\n") != 3 {
			t.Errorf("messages: %s", data)
		}
		if f.Name == "profile.json" && !json.Valid(data) {
			t.Errorf("profile: %s", data)
		}
	}
	for _, want := range []string{"bobs words", "bob@example.com", "filebytes", "evil.txt", `"#general"`, "direct message", `"e2e"`} {
		if !strings.Contains(all, want) {
			t.Errorf("%q is not in the zip", want)
		}
	}
	for _, not := range []string{"not bobs words", "left behind", "v1$", "password", testKey["locked"]} {
		if strings.Contains(all, not) {
			t.Errorf("%q is in the zip", not)
		}
	}

	// it goes with the account, and by itself after a day
	files := func() int {
		list, _ := os.ReadDir(filepath.Join(dir.(string), "exports"))
		return len(list)
	}
	if files() != 1 {
		t.Fatalf("%d exports on disk", files())
	}
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	jobs(t, srv)
	if files() != 0 {
		t.Fatal("the export outlived the account")
	}
	if code, _ := call(t, srv, "POST", "/api/me/export", admin, proof("correct horse")); code != 202 {
		t.Fatal(code)
	}
	jobs(t, srv)
	db.DB().Exec("UPDATE exports SET expires_at = ?", time.Now().Add(-time.Second))
	if resp, _ := getExport(t, srv, admin); resp.StatusCode != 404 {
		t.Fatalf("expired: %d", resp.StatusCode)
	}
	jobs(t, srv)
	if files() != 0 {
		t.Fatal("the expired export is still there")
	}
}

// A copy that cannot be made is tried again, then says failed; a new one may start at once.
func TestExportFails(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	dir, _ := dataDirs.Load(srv.URL)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	sendFile(t, srv, admin, general, "x", "a.txt", "bytes")
	os.WriteFile(filepath.Join(dir.(string), "exports"), nil, 0o600) // no folder can be made there
	if code, _ := call(t, srv, "POST", "/api/me/export", admin, proof("correct horse")); code != 202 {
		t.Fatal(code)
	}
	w, _ := workers.Load(srv.URL)
	j := w.(*notify.Worker).Reminders.(interface{ ExportDue(context.Context) error })
	state := func() any {
		_, out := call(t, srv, "GET", "/api/me/export", admin, nil)
		return out["state"]
	}
	for range 5 {
		if state() != "preparing" {
			t.Fatalf("state %v", state())
		}
		j.ExportDue(t.Context())
		db.DB().Exec("UPDATE exports SET next_at = 0")
	}
	if state() != "failed" {
		t.Fatalf("state %v", state())
	}
	os.Remove(filepath.Join(dir.(string), "exports"))
	if code, _ := call(t, srv, "POST", "/api/me/export", admin, proof("correct horse")); code != 202 {
		t.Fatalf("after a failure: %d", code)
	}
	jobs(t, srv)
	if state() != "ready" {
		t.Fatalf("state %v", state())
	}
}

// The jobs main runs start on their own when an account is deleted, and stop with the server.
func TestJobsWake(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	w, _ := workers.Load(srv.URL)
	ctx, stop := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	for _, job := range w.(*notify.Worker).Jobs {
		wg.Go(func() { job(ctx) })
	}
	if code, _ := call(t, srv, "DELETE", "/api/me", bob, proof("bob password")); code != 202 {
		t.Fatal(code)
	}
	for i := 0; countRows(t, db, "SELECT count(*) FROM erasures WHERE finished_at IS NOT NULL") == 0; i++ {
		if i > 1000 {
			t.Fatal("the job did not run")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	wg.Wait()
}
