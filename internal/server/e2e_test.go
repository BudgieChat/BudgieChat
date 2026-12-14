package server

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

// randB64 is n random bytes, base64.
func randB64(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}

// kidOf is the current kid of a user, from the user list.
func kidOf(t *testing.T, srv *httptest.Server, token, id string) string {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/users", token, nil)
	for _, u := range out["users"].([]any) {
		if u := u.(map[string]any); u["id"] == id {
			return u["key"].(map[string]any)["kid"].(string)
		}
	}
	t.Fatalf("no key for %s", id)
	return ""
}

// env is a v6 envelope from the sender's kid with a copy for each member: id to kid.
func env(senderKid string, members map[string]string) map[string]any {
	keys := []any{}
	for id, kid := range members {
		keys = append(keys, map[string]any{"user_id": id, "kid": kid, "enc": randB64(1192)})
	}
	return map[string]any{"v": 6, "kid": senderKid, "nonce": b64(24), "ct": b64(40), "kc": b64(32), "keys": keys, "sig": b64(64)}
}

// e2eSetup is a server, the admin, bob and their dm. Bob gets a key of his own,
// so the two kids differ.
func e2eSetup(t *testing.T) (srv *httptest.Server, admin, adminID, bob, bobID, dm string) {
	t.Helper()
	srv, _ = newServer(t)
	admin = setup(t, srv)
	unlimited(t, srv, admin)
	adminID = myID(t, srv, admin)
	_, bobID = join(t, srv, admin, "bob@example.com")
	_, out := call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob password"), "salt": testSalt, "key": freshKey(), "device": app})
	bob = out["token"].(string)
	_, out = call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	return srv, admin, adminID, bob, bobID, out["id"].(string)
}

func TestEncryptedDM(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, bob, bobID, dm := e2eSetup(t)
	ak, bk := kidOf(t, srv, admin, adminID), kidOf(t, srv, admin, bobID)
	if ak == bk || len(ak) != 32 {
		t.Fatalf("kids: %q %q", ak, bk)
	}
	members := map[string]string{adminID: ak, bobID: bk}
	path := "/api/channels/" + dm + "/messages"
	general := channels(t, srv, admin)["general"]["id"].(string)
	bobSocket := dial(t, srv, bob)

	with := func(k string, v any) map[string]any {
		e := env(ak, members)
		if v == nil {
			delete(e, k)
		} else {
			e[k] = v
		}
		return e
	}
	copyOf := func(id, kid string, n int) map[string]any {
		return map[string]any{"user_id": id, "kid": kid, "enc": randB64(n)}
	}
	for _, tt := range []struct {
		name  string
		path  string
		body  map[string]any
		code  int
		error string
	}{
		{"plain body", path, map[string]any{"body": "hi"}, 409, "dm_encrypted"},
		{"not a dm", "/api/channels/" + general + "/messages", map[string]any{"e2e": env(ak, members)}, 400, "invalid_input"},
		{"with body", path, map[string]any{"body": "hi", "e2e": env(ak, members)}, 400, "invalid_input"},
		{"huge", path, map[string]any{"e2e": map[string]any{"v": 6, "ct": strings.Repeat("a", 200<<10)}}, 400, "too_long"},
		{"not an envelope", path, map[string]any{"e2e": "x"}, 400, "invalid_input"},
		{"v3", path, map[string]any{"e2e": with("v", 3)}, 400, "invalid_input"},
		{"short nonce", path, map[string]any{"e2e": with("nonce", b64(23))}, 400, "invalid_input"},
		{"short sig", path, map[string]any{"e2e": with("sig", b64(63))}, 400, "invalid_input"},
		{"short ct", path, map[string]any{"e2e": with("ct", b64(15))}, 400, "invalid_input"},
		{"no kc", path, map[string]any{"e2e": with("kc", nil)}, 400, "invalid_input"},
		{"short enc", path, map[string]any{"e2e": with("keys", []any{copyOf(adminID, ak, 1191), copyOf(bobID, bk, 1192)})}, 400, "invalid_input"},
		{"twice", path, map[string]any{"e2e": with("keys", []any{copyOf(adminID, ak, 1192), copyOf(bobID, bk, 1192), copyOf(bobID, bk, 1192)})}, 400, "invalid_input"},
		{"padded id", path, map[string]any{"e2e": with("keys", []any{copyOf("0"+adminID, ak, 1192), copyOf(bobID, bk, 1192)})}, 400, "invalid_input"},
		{"old sender kid", path, map[string]any{"e2e": env(strings.Repeat("0", 32), members)}, 409, "keys_changed"},
		{"bob missing", path, map[string]any{"e2e": env(ak, map[string]string{adminID: ak})}, 409, "keys_changed"},
		{"bob at an old kid", path, map[string]any{"e2e": env(ak, map[string]string{adminID: ak, bobID: ak})}, 409, "keys_changed"},
		{"a stranger", path, map[string]any{"e2e": env(ak, map[string]string{adminID: ak, bobID: bk, "1": ak})}, 409, "keys_changed"},
	} {
		tt.body["client_id"] = clientID()
		if code, out := call(t, srv, "POST", tt.path, admin, tt.body); code != tt.code || out["error"] != tt.error && tt.error != "" {
			t.Errorf("%s: %d %v", tt.name, code, out)
		}
	}

	// only the envelope's own fields stay; the dm turns encrypted
	e := env(ak, members)
	e["x"] = 1
	code, m := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": e})
	if got, _ := m["e2e"].(map[string]any); code != 201 || m["body"] != "" || len(got) != 7 || got["x"] != nil || len(got["keys"].([]any)) != 2 {
		t.Fatalf("send: %d %v", code, m)
	}
	if e := next(t, bobSocket); e["message"].(map[string]any)["e2e"] == nil {
		t.Fatalf("event without e2e: %v", e)
	}
	id := m["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "plain edit"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain edit: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"e2e": env(ak, map[string]string{adminID: ak})}); code != 409 || out["error"] != "keys_changed" {
		t.Fatalf("edit without bob: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"e2e": env(ak, members)}); code != 200 || out["edited_at"] == nil || out["e2e"] == nil {
		t.Fatalf("edit: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "parent_id": id, "e2e": env(bk, members)}); code != 201 {
		t.Fatalf("reply: %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/x", bob, nil); code != 204 {
		t.Fatalf("react: %d %v", code, out)
	}
	// list, replies and sync carry it
	for _, p := range []string{path, "/api/messages/" + id, "/api/messages/" + id + "/replies", "/api/sync?since=1"} {
		if _, out := call(t, srv, "GET", p, bob, nil); !strings.Contains(fmt.Sprint(out), "e2e:map[") {
			t.Fatalf("%s: %v", p, out)
		}
	}
}

// A deactivated member gets no copy; a member with no key blocks the dm.
func TestEncryptedDMMembers(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, _, bobID, _ := e2eSetup(t)
	_, carolID := join(t, srv, admin, "carol@example.com")
	_, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID, carolID}})
	path := "/api/channels/" + out["id"].(string) + "/messages"
	ak, bk, ck := kidOf(t, srv, admin, adminID), kidOf(t, srv, admin, bobID), kidOf(t, srv, admin, carolID)
	all := map[string]string{adminID: ak, bobID: bk, carolID: ck}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, all)}); code != 201 {
		t.Fatalf("three: %d %v", code, out)
	}
	if code, _ := call(t, srv, "POST", "/api/users/"+carolID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, all)}); code != 409 || out["error"] != "keys_changed" {
		t.Fatalf("copy for carol who is off: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, map[string]string{adminID: ak, bobID: bk})}); code != 201 {
		t.Fatalf("without carol: %d %v", code, out)
	}
}

// POST /api/me/keys gives the current key and its password lock only.
func TestMyKeys(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, _, _, _ := e2eSetup(t)
	if code, out := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("wrong")}); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	code, out := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("correct horse")})
	k, _ := out["key"].(map[string]any)
	if code != 200 || k["kid"] != kidOf(t, srv, admin, adminID) || k["locked"] != b64(136) || k["recovery_locked"] != nil || out["has_recovery"] != true {
		t.Fatalf("keys: %d %v", code, out)
	}
}

// A new recovery code needs the password and the current kid.
func TestSetRecovery(t *testing.T) {
	t.Parallel()
	srv, admin, _, bob, bobID, _ := e2eSetup(t)
	bk := kidOf(t, srv, admin, bobID)
	put := func(password, kid string) (int, map[string]any) {
		return call(t, srv, "PUT", "/api/me/recovery", bob, map[string]any{"auth_key": authKey(password), "kid": kid, "recovery_locked": randB64(136)})
	}
	if code, out := put("wrong", bk); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("wrong password: %d %v", code, out)
	}
	if code, out := put("bob password", strings.Repeat("0", 32)); code != 409 || out["error"] != "key_changed" {
		t.Fatalf("old kid: %d %v", code, out)
	}
	rl := randB64(136)
	if code, _ := call(t, srv, "PUT", "/api/me/recovery", bob, map[string]any{"auth_key": authKey("bob password"), "kid": bk, "recovery_locked": rl}); code != 204 {
		t.Fatalf("put: %d", code)
	}
	_, out := call(t, srv, "GET", "/api/reset/"+resetLink(t, srv, admin, bobID), "", nil)
	if k := out["key"].(map[string]any); k["recovery_locked"] != rl || k["locked"] != nil || k["kid"] != bk {
		t.Fatalf("reset key: %v", out)
	}
}

// A reset link: GET shows the key without using the link; POST with kid and
// locked keeps the key, with key it starts a new one.
func TestResetWithRecoveryCode(t *testing.T) {
	t.Parallel()
	srv, admin, _, _, bobID, _ := e2eSetup(t)
	bk := kidOf(t, srv, admin, bobID)
	token := resetLink(t, srv, admin, bobID)
	for range 2 {
		if code, out := call(t, srv, "GET", "/api/reset/"+token, "", nil); code != 200 || out["key"].(map[string]any)["kid"] != bk {
			t.Fatalf("get: %d %v", code, out)
		}
	}
	if code, _ := call(t, srv, "GET", "/api/reset/nope", "", nil); code != 404 {
		t.Fatalf("bad link: %d", code)
	}
	keep := func(kid string) (int, map[string]any) {
		return call(t, srv, "POST", "/api/reset/"+token, "", map[string]any{
			"auth_key": authKey("bob new"), "salt": testSalt, "kid": kid, "locked": b64(140), "device": app})
	}
	// a kid that is not current changes nothing, the link still works
	if code, out := keep(strings.Repeat("0", 32)); code != 409 || out["error"] != "key_changed" {
		t.Fatalf("old kid: %d %v", code, out)
	}
	code, out := keep(bk)
	if code != 200 || kidOf(t, srv, admin, bobID) != bk {
		t.Fatalf("keep: %d %v", code, out)
	}
	bob := out["token"].(string)
	_, keys := call(t, srv, "POST", "/api/me/keys", bob, map[string]any{"auth_key": authKey("bob new")})
	if k := keys["key"].(map[string]any); k["locked"] != b64(140) {
		t.Fatalf("relocked: %v", keys)
	}
	if code, _ := keep(bk); code != 404 {
		t.Fatalf("twice: %d", code)
	}

	// without the code: a new key, and the workspace hears of it
	adminSocket := dial(t, srv, admin)
	code, out = call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob newer"), "salt": testSalt, "key": freshKey(), "device": app})
	if code != 200 || kidOf(t, srv, admin, bobID) == bk {
		t.Fatalf("new key: %d %v", code, out)
	}
	if e := next(t, adminSocket); e["type"] != "user.updated" {
		t.Fatalf("event: %v", e)
	}
	// a key without a recovery lock is turned away
	k := freshKey()
	delete(k, "recovery_locked")
	if code, _ := call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob newest"), "salt": testSalt, "key": k, "device": app}); code != 400 {
		t.Fatalf("no recovery lock: %d", code)
	}
}

// A new password seals the current key again; a stale kid is turned away.
func TestChangePasswordKeepsKey(t *testing.T) {
	t.Parallel()
	srv, admin, _, bob, bobID, _ := e2eSetup(t)
	bk := kidOf(t, srv, admin, bobID)
	change := func(kid string) (int, map[string]any) {
		return call(t, srv, "POST", "/api/me/password", bob, map[string]any{"old_auth_key": authKey("bob password"),
			"auth_key": authKey("bob new"), "salt": testSalt, "kid": kid, "locked": b64(150)})
	}
	if code, out := change(strings.Repeat("0", 32)); code != 409 || out["error"] != "key_changed" {
		t.Fatalf("old kid: %d %v", code, out)
	}
	if code, out := change(bk); code != 204 {
		t.Fatalf("change: %d %v", code, out)
	}
	_, keys := call(t, srv, "POST", "/api/me/keys", bob, map[string]any{"auth_key": authKey("bob new")})
	if k := keys["key"].(map[string]any); k["kid"] != bk || k["locked"] != b64(150) {
		t.Fatalf("keys: %v", keys)
	}
}
