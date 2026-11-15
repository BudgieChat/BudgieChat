package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func invite(t *testing.T, srv *httptest.Server, adminToken, role string) string {
	t.Helper()
	return inviteWith(t, srv, adminToken, map[string]any{"role": role})
}

func inviteWith(t *testing.T, srv *httptest.Server, adminToken string, body map[string]any) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/invites", adminToken, body)
	if code != 201 {
		t.Fatalf("invite: %d %v", code, out)
	}
	return out["token"].(string)
}

func accept(t *testing.T, srv *httptest.Server, invite, email, password string) (int, map[string]any) {
	t.Helper()
	return call(t, srv, "POST", "/api/invites/"+invite+"/accept", "", map[string]any{
		"email": email, "display_name": "Bob", "nick": testNick(email), "auth_key": authKey(password), "salt": testSalt, "key": testKey, "device": app,
	})
}

// join invites a member and returns their token and id.
func join(t *testing.T, srv *httptest.Server, adminToken, email string) (string, string) {
	t.Helper()
	code, out := accept(t, srv, invite(t, srv, adminToken, ""), email, "bob password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	return out["token"].(string), out["user"].(map[string]any)["id"].(string)
}

func TestInvite(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)

	link := invite(t, srv, admin, "")
	code, out := accept(t, srv, link, "bob@example.com", "bob password")
	if code != 201 || out["user"].(map[string]any)["role"] != "member" {
		t.Fatalf("accept: %d %v", code, out)
	}
	bob := out["token"].(string)

	if code, out := accept(t, srv, link, "carol@example.com", "carol password"); code != 404 || out["error"] != "invite_invalid" {
		t.Fatalf("second use: %d %v", code, out)
	}
	if code, out := accept(t, srv, "not-a-token", "carol@example.com", "carol password"); code != 404 || out["error"] != "invite_invalid" {
		t.Fatalf("unknown token: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/invites", bob, nil); code != 403 || out["error"] != "forbidden" {
		t.Fatalf("member invites: %d %v", code, out)
	}
	for _, body := range []map[string]any{{"role": "owner"}, {"email": "not an email"}} {
		if code, out := call(t, srv, "POST", "/api/invites", admin, body); code != 400 {
			t.Fatalf("%v: %d %v", body, code, out)
		}
	}
	if code, out := accept(t, srv, invite(t, srv, admin, "admin"), "ADA@example.com", "some password"); code != 409 || out["error"] != "email_taken" {
		t.Fatalf("taken email: %d %v", code, out)
	}
	if code, _ := accept(t, srv, invite(t, srv, admin, ""), "not an email", "some password"); code != 400 {
		t.Fatalf("bad input: %d", code)
	}

	expired := invite(t, srv, admin, "admin")
	db.DB().ExecContext(context.Background(), "UPDATE invites SET expires_at = ? WHERE used_at IS NULL", time.Now().Add(-time.Second))
	if code, _ := accept(t, srv, expired, "dave@example.com", "dave password"); code != 404 {
		t.Fatalf("expired: %d", code)
	}

	code, out = call(t, srv, "GET", "/api/users", bob, nil)
	if users := out["users"].([]any); code != 200 || len(users) != 2 {
		t.Fatalf("users: %d %v", code, out)
	}
}

func TestInviteListAndDelete(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	link := inviteWith(t, srv, admin, map[string]any{"role": "admin", "email": "carol@example.com"})

	if code, out := call(t, srv, "GET", "/api/invites", bob, nil); code != 403 || out["error"] != "forbidden" {
		t.Fatalf("member lists: %d %v", code, out)
	}
	code, out := call(t, srv, "GET", "/api/invites", admin, nil)
	list, _ := out["invites"].([]any)
	if code != 200 || len(list) != 1 {
		t.Fatalf("list: %d %v", code, out)
	}
	in := list[0].(map[string]any)
	if in["role"] != "admin" || in["email"] != "carol@example.com" || in["created_by"] == nil || in["expires_at"] == nil {
		t.Fatalf("invite: %v", in)
	}
	id := in["id"].(string)
	if code, _ := call(t, srv, "DELETE", "/api/invites/"+id, bob, nil); code != 403 {
		t.Fatalf("member deletes: %d", code)
	}
	if code, _ := call(t, srv, "DELETE", "/api/invites/"+id, admin, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	if code, out := accept(t, srv, link, "carol@example.com", "carol password"); code != 404 || out["error"] != "invite_invalid" {
		t.Fatalf("deleted link: %d %v", code, out)
	}
	if code, out := call(t, srv, "DELETE", "/api/invites/"+id, admin, nil); code != 404 || out["error"] != "not_found" {
		t.Fatalf("second delete: %d %v", code, out)
	}
}

// An admin who is let go cannot come back through an admin invite they made before.
func TestDeactivatedAdminsInvites(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	code, out := accept(t, srv, invite(t, srv, admin, "admin"), "eve@example.com", "eve password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	eve, eveID := out["token"].(string), out["user"].(map[string]any)["id"].(string)
	link := invite(t, srv, eve, "admin")
	if code, _ := call(t, srv, "POST", "/api/users/"+eveID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, out := accept(t, srv, link, "eve2@example.com", "eve password"); code != 404 || out["error"] != "invite_invalid" {
		t.Fatalf("deactivated admin's invite: %d %v", code, out)
	}
}

// Two admins who deactivate each other at once: the second one's session is
// gone when its write runs, so the workspace keeps an admin.
func TestAdminsDeactivateEachOther(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	ada := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", ada, nil)
	code, out := accept(t, srv, invite(t, srv, ada, "admin"), "eve@example.com", "eve password")
	if code != 201 {
		t.Fatalf("accept: %d %v", code, out)
	}
	eve, eveID := out["token"].(string), out["user"].(map[string]any)["id"].(string)
	codes := make(chan int, 2)
	for _, c := range [][2]string{{ada, eveID}, {eve, me["id"].(string)}} {
		go func() {
			req, _ := http.NewRequest("POST", srv.URL+"/api/users/"+c[1]+"/deactivate", nil)
			req.Header.Set("Authorization", "Bearer "+c[0])
			resp, err := srv.Client().Do(req)
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		}()
	}
	if a, b := <-codes, <-codes; a+b != 204+401 {
		t.Fatalf("codes %d %d: one deactivation must lose", a, b)
	}
}

func TestDeactivateAndComeBack(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")

	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", bob, nil); code != 403 {
		t.Fatalf("member deactivates: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 401 {
		t.Fatalf("deactivated token: %d", code)
	}
	login := map[string]any{"email": "bob@example.com", "auth_key": authKey("bob password"), "device": app}
	if code, _ := call(t, srv, "POST", "/api/login", "", login); code != 403 {
		t.Fatalf("deactivated login: %d", code)
	}
	_, out := call(t, srv, "GET", "/api/users", admin, nil)
	if u := out["users"].([]any)[1].(map[string]any); u["deactivated"] != true {
		t.Fatalf("users: %v", out)
	}

	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	if code, out := call(t, srv, "POST", "/api/users/"+me["id"].(string)+"/deactivate", admin, nil); code != 400 || out["error"] != "cannot_deactivate_self" {
		t.Fatalf("self: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/users/999999/deactivate", admin, nil); code != 404 {
		t.Fatalf("unknown user: %d", code)
	}

	// an open invite cannot take the account over
	if code, out := accept(t, srv, invite(t, srv, admin, ""), "bob@example.com", "evil password"); code != 409 || out["error"] != "email_taken" {
		t.Fatalf("open invite on deactivated email: %d %v", code, out)
	}
	// an invite for bob's email brings the same account back with the new password
	forBob := inviteWith(t, srv, admin, map[string]any{"email": "bob@example.com"})
	if code, out := accept(t, srv, forBob, "carol@example.com", "carol password"); code != 403 || out["error"] != "invite_email_mismatch" {
		t.Fatalf("invite for another email: %d %v", code, out)
	}
	code, out := accept(t, srv, forBob, "Bob@Example.com", "new bob password")
	if code != 201 || out["user"].(map[string]any)["id"] != bobID {
		t.Fatalf("come back: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/login", "", login); code != 401 {
		t.Fatalf("old password: %d", code)
	}
	// deactivation ended the old sessions for good: coming back does not revive a stolen token
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 401 {
		t.Fatalf("old token after coming back: %d", code)
	}
}

// Every admin route turns a member away. A route that slips to Require would
// let a member reset the admin's password or change settings.
func TestAdminRoutes(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID := me["id"].(string)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/invites", map[string]any{"role": "admin"}},
		{"GET", "/api/invites", nil},
		{"DELETE", "/api/invites/1", nil},
		{"POST", "/api/users/" + adminID + "/reset-link", nil},
		{"POST", "/api/users/" + adminID + "/deactivate", nil},
		{"GET", "/api/admin/settings", nil},
		{"PATCH", "/api/admin/settings", map[string]any{"message.max_chars": 600}},
		{"PUT", "/api/admin/license", map[string]any{"license": ""}},
		{"GET", "/api/admin/push", nil},
		{"POST", "/api/admin/mail/test", nil},
		{"GET", "/api/admin/storage", nil},
		{"POST", "/api/admin/storage/test", nil},
		{"GET", "/api/admin/webhooks", nil},
		{"POST", "/api/admin/webhooks", map[string]any{"channel_id": "1", "name": "ci"}},
		{"POST", "/api/admin/webhooks/1/token", nil},
		{"DELETE", "/api/admin/webhooks/1", nil},
	} {
		if code, out := call(t, srv, r.method, r.path, bob, r.body); code != 403 || out["error"] != "forbidden" {
			t.Errorf("%s %s as a member: %d %v", r.method, r.path, code, out)
		}
		if code, out := call(t, srv, r.method, r.path, "", r.body); code != 401 || out["error"] != "unauthorized" {
			t.Errorf("%s %s without a session: %d %v", r.method, r.path, code, out)
		}
	}
	if code, _ := call(t, srv, "GET", "/api/me", admin, nil); code != 200 {
		t.Fatal("the admin lost their session")
	}
}

// A reset link lasts 3 days, an invite 7.
func TestLinkLifetimes(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, bobID := join(t, srv, admin, "bob@example.com")
	for path, ttl := range map[string]time.Duration{"/api/users/" + bobID + "/reset-link": 3 * 24 * time.Hour, "/api/invites": 7 * 24 * time.Hour} {
		code, out := call(t, srv, "POST", path, admin, map[string]any{})
		expires, err := time.Parse(time.RFC3339, fmt.Sprint(out["expires_at"]))
		if code != 201 || err != nil {
			t.Fatalf("%s: %d %v %v", path, code, out, err)
		}
		if d := time.Until(expires) - ttl; d < -time.Minute || d > time.Minute {
			t.Errorf("%s: expires at %v, off by %v", path, expires, d)
		}
	}
}

// resetLink makes a reset link for id as an admin and returns its token.
func resetLink(t *testing.T, srv *httptest.Server, admin, id string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/users/"+id+"/reset-link", admin, nil)
	if code != 201 || out["expires_at"] == nil {
		t.Fatalf("reset link: %d %v", code, out)
	}
	return out["token"].(string)
}

// An admin makes a link; only the person who opens it picks the new password.
// Old sessions end and the old keys can no longer be opened.
func TestResetLink(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	for _, id := range []string{"abc", "999999"} {
		if code, _ := call(t, srv, "POST", "/api/users/"+id+"/reset-link", admin, nil); code != 404 {
			t.Fatalf("reset link for %s: %d", id, code)
		}
	}
	// making a link changes nothing yet
	token := resetLink(t, srv, admin, bobID)
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 200 {
		t.Fatalf("session after the link: %d", code)
	}

	body := map[string]any{"auth_key": authKey("new password"), "salt": testSalt, "key": testKey, "device": app}
	if code, out := call(t, srv, "POST", "/api/reset/"+token, "", map[string]any{"auth_key": "x", "device": app}); code != 400 || out["error"] != "invalid_input" {
		t.Fatalf("bad input: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/reset/not-a-token", "", body); code != 404 || out["error"] != "reset_invalid" {
		t.Fatalf("wrong token: %d %v", code, out)
	}
	code, out := call(t, srv, "POST", "/api/reset/"+token, "", body)
	if code != 200 || out["token"] == nil || out["user"].(map[string]any)["email"] != "bob@example.com" {
		t.Fatalf("reset: %d %v", code, out)
	}
	fresh := out["token"].(string)
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 401 {
		t.Fatalf("old session: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/reset/"+token, "", body); code != 404 {
		t.Fatalf("second use: %d", code)
	}
	// the key from the invite stays for old messages but nothing opens it; the new one is open
	// the sealed keys need the password, not only the session
	if code, out := call(t, srv, "POST", "/api/me/keys", fresh, map[string]any{"auth_key": authKey("bob password")}); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("keys with the old password: %d %v", code, out)
	}
	_, keys := call(t, srv, "POST", "/api/me/keys", fresh, map[string]any{"auth_key": authKey("new password")})
	list := keys["keys"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["locked"] != nil || list[1].(map[string]any)["locked"] != testKey["locked"] {
		t.Fatalf("keys: %v", keys)
	}
	if code, _ := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("bob password"), "device": app,
	}); code != 401 {
		t.Fatalf("login with the old password: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("new password"), "device": app,
	}); code != 200 {
		t.Fatalf("login with the new password: %d", code)
	}

	// a link from an admin who is no longer one stops working
	eveCode, eveOut := accept(t, srv, invite(t, srv, admin, "admin"), "eve@example.com", "eve password")
	if eveCode != 201 {
		t.Fatalf("accept: %d %v", eveCode, eveOut)
	}
	evesLink := resetLink(t, srv, eveOut["token"].(string), bobID)
	if code, _ := call(t, srv, "POST", "/api/users/"+eveOut["user"].(map[string]any)["id"].(string)+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate eve: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/reset/"+evesLink, "", body); code != 404 {
		t.Fatalf("link of a removed admin: %d", code)
	}

	// a link stops working when the account is deactivated, and does not come back with it
	token = resetLink(t, srv, admin, bobID)
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/reset/"+token, "", body); code != 404 {
		t.Fatalf("reset of a deactivated account: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+bobID+"/reset-link", admin, nil); code != 404 {
		t.Fatalf("link for a deactivated account: %d", code)
	}
}

// Prelogin gives the salt of the account, and a made up one, the same each
// time, to an email without a password: the answer looks the same either way.
func TestPrelogin(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	pre := func(email string) map[string]any {
		t.Helper()
		code, out := call(t, srv, "POST", "/api/prelogin", "", map[string]any{"email": email})
		if code != 200 || out["kdf"] == nil {
			t.Fatalf("prelogin %s: %d %v", email, code, out)
		}
		return out
	}
	// before setup there is no secret, but still an answer
	pre("ada@example.com")
	setup(t, srv)
	if got := pre("ADA@example.com"); got["salt"] != testSalt {
		t.Fatalf("account salt: %v", got)
	}
	unknown := pre("nobody@example.com")
	if s := unknown["salt"].(string); s == testSalt || len(s) != len(testSalt) || pre("Nobody@example.com")["salt"] != s {
		t.Fatalf("fake salt: %v", unknown)
	}
	if kdf := unknown["kdf"].(map[string]any); kdf["alg"] != "argon2id13" || kdf["ops"] != 3.0 || kdf["mem"] != float64(64<<20) {
		t.Fatalf("kdf: %v", kdf)
	}
	// an account whose password the upgrade cleared looks unknown too
	db.DB().Exec("UPDATE users SET password_hash = ''")
	if s := pre("ada@example.com")["salt"]; s == testSalt || s == unknown["salt"] {
		t.Fatalf("cleared account: %v", s)
	}
	if code, _ := call(t, srv, "POST", "/api/prelogin", "", map[string]any{"email": strings.Repeat("a", 255)}); code != 400 {
		t.Fatalf("long email: %d", code)
	}
}

// Changing the password seals the keys again; the old password stops working and
// other sessions end.
func TestChangePassword(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	other := logIn(t, srv, "ada@example.com", "correct horse")
	_, keys := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("correct horse")})
	kid := keys["keys"].([]any)[0].(map[string]any)["kid"].(string)
	change := func(old string, locked map[string]any) (int, map[string]any) {
		return call(t, srv, "POST", "/api/me/password", admin, map[string]any{
			"old_auth_key": authKey(old), "auth_key": authKey("new horse"), "salt": b64(16), "locked": locked,
		})
	}
	if code, out := change("correct horse", map[string]any{kid: "not base64!"}); code != 400 {
		t.Fatalf("bad locked: %d %v", code, out)
	}
	if code, out := change("correct horse", map[string]any{}); code != 400 {
		t.Fatalf("newest key left out: %d %v", code, out)
	}
	if code, out := change("wrong", map[string]any{kid: b64(100)}); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	if code, out := change("correct horse", map[string]any{kid: b64(100)}); code != 204 {
		t.Fatalf("change: %d %v", code, out)
	}
	if code, _ := call(t, srv, "GET", "/api/me", other, nil); code != 401 {
		t.Fatalf("other session: %d", code)
	}
	_, keys = call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("new horse")})
	if k := keys["keys"].([]any)[0].(map[string]any); k["locked"] != b64(100) {
		t.Fatalf("relocked: %v", k)
	}
	logIn(t, srv, "ada@example.com", "new horse")

	// guessing the old password from a stolen session is limited like a login
	if code, _ := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"auth.login_attempts_per_15m": 3}); code != 200 {
		t.Fatalf("settings: %d", code)
	}
	for range 3 {
		change("guess", map[string]any{kid: b64(100)})
	}
	if code, out := change("new horse", map[string]any{kid: b64(100)}); code != 429 {
		t.Fatalf("after 3 guesses: %d %v", code, out)
	}
}

func TestAdminSettings(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")

	find := func(out map[string]any, key string) map[string]any {
		for _, it := range out["settings"].([]any) {
			if m := it.(map[string]any); m["key"] == key {
				return m
			}
		}
		t.Fatalf("%s not in %v", key, out)
		return nil
	}
	code, out := call(t, srv, "GET", "/api/admin/settings", admin, nil)
	if m := find(out, "message.max_chars"); code != 200 || m["value"] != 20000.0 || m["min"] != 500.0 {
		t.Fatalf("list: %d %v", code, m)
	}
	if m := find(out, "smtp.host"); m["max"] != 253.0 || m["value"] != "" {
		t.Fatalf("text setting: %v", m)
	}

	code, out = call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"message.max_chars": 5000})
	if m := find(out, "message.max_chars"); code != 200 || m["value"] != 5000.0 || m["default"] != 20000.0 {
		t.Fatalf("patch: %d %v", code, m)
	}
	_, me := call(t, srv, "GET", "/api/me", bob, nil)
	if limits := me["limits"].(map[string]any); limits["message.max_chars"] != 5000.0 || limits["dm.max_members"] != 9.0 {
		t.Fatalf("limits: %v", me)
	}

	if code, out := call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"dm.max_members": 50}); code != 400 || out["error"] != "invalid_setting" {
		t.Fatalf("bad value: %d %v", code, out)
	}
	if code, _ := call(t, srv, "GET", "/api/admin/settings", bob, nil); code != 403 {
		t.Fatalf("member list: %d", code)
	}
}

// testNick is a nick that stays the same for an email and differs between emails.
func testNick(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(email)))
	return "u" + hex.EncodeToString(sum[:5])
}
