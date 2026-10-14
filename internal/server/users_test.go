package server

import (
	"context"
	"net/http/httptest"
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
		"email": email, "display_name": "Bob", "password": password, "device": app,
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
	login := map[string]any{"email": "bob@example.com", "password": "bob password", "device": app}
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
}

func TestResetPassword(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	path := "/api/users/" + bobID + "/reset-password"

	if code, _ := call(t, srv, "POST", path, admin, map[string]any{"password": "short"}); code != 400 {
		t.Fatalf("short password: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/abc/reset-password", admin, map[string]any{"password": "new password"}); code != 404 {
		t.Fatalf("bad id: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/users/999999/reset-password", admin, map[string]any{"password": "new password"}); code != 404 {
		t.Fatalf("unknown id: %d", code)
	}
	if code, _ := call(t, srv, "POST", path, admin, map[string]any{"password": "new password"}); code != 204 {
		t.Fatalf("reset: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/me", bob, nil); code != 401 {
		t.Fatalf("old session: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "password": "new password", "device": app,
	}); code != 200 {
		t.Fatalf("login with new password: %d", code)
	}

	// own password: the admin stays logged in on this device
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	if code, _ := call(t, srv, "POST", "/api/users/"+me["id"].(string)+"/reset-password", admin, map[string]any{"password": "admin new password"}); code != 204 {
		t.Fatalf("own reset: %d", code)
	}
	if code, _ := call(t, srv, "GET", "/api/me", admin, nil); code != 200 {
		t.Fatalf("admin after own reset: %d", code)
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
	if m := find(out, "push.content"); m["enum"] == nil || m["min"] != nil {
		t.Fatalf("enum setting: %v", m)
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
