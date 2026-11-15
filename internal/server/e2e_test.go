package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// kidOf is the newest kid of a user, from the user list.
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

// env is an envelope from sender to the members, given as id: kid.
func env(senderKid string, members map[string]string) map[string]any {
	keys := []any{}
	for id, kid := range members {
		keys = append(keys, map[string]any{"user_id": id, "kid": kid, "enc": b64(80)})
	}
	return map[string]any{"v": 1, "kid": senderKid, "nonce": b64(24), "ct": b64(40), "sig": b64(64), "keys": keys}
}

// e2eSetup is a pro server with a license, the admin, bob and their dm.
func e2eSetup(t *testing.T) (srv *httptest.Server, admin, adminID, bob, bobID, dm string) {
	t.Helper()
	srv, _ = newServerPro(t, fakePro{})
	admin = setup(t, srv)
	unlimited(t, srv, admin)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID = me["id"].(string)
	uid := me["workspace"].(map[string]any)["uid"].(string)
	if code, _ := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|" + uid + "|2099-01-01T00:00:00Z"}); code != 200 {
		t.Fatalf("license: %d", code)
	}
	bob, bobID = join(t, srv, admin, "bob@example.com")
	_, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	return srv, admin, adminID, bob, bobID, out["id"].(string)
}

func TestEncryptedDM(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, bob, bobID, dm := e2eSetup(t)
	ak, bk := kidOf(t, srv, admin, adminID), kidOf(t, srv, admin, bobID)
	members := map[string]string{adminID: ak, bobID: bk}
	path := "/api/channels/" + dm + "/messages"
	general := channels(t, srv, admin)["general"]["id"].(string)
	bobSocket := dial(t, srv, bob)

	for _, tt := range []struct {
		name  string
		path  string
		body  map[string]any
		code  int
		error string
	}{
		{"plain body", path, map[string]any{"body": "before"}, 201, ""},
		{"not a dm", "/api/channels/" + general + "/messages", map[string]any{"e2e": env(ak, members)}, 400, "invalid_input"},
		{"with body", path, map[string]any{"body": "hi", "e2e": env(ak, members)}, 400, "invalid_input"},
		{"old kid", path, map[string]any{"e2e": env("999", members)}, 409, "keys_changed"},
		{"no bob", path, map[string]any{"e2e": env(ak, map[string]string{adminID: ak})}, 409, "keys_changed"},
		{"not v1", path, map[string]any{"e2e": map[string]any{"v": 2}}, 400, "invalid_input"},
		{"huge", path, map[string]any{"e2e": map[string]any{"v": 1, "ct": strings.Repeat("a", 200<<10)}}, 400, "too_long"},
	} {
		tt.body["client_id"] = clientID()
		if code, out := call(t, srv, "POST", tt.path, admin, tt.body); code != tt.code || tt.error != "" && out["error"] != tt.error {
			t.Errorf("%s: %d %v", tt.name, code, out)
		}
	}
	next(t, bobSocket) // the plain message

	// the first encrypted message turns the dm encrypted
	code, m := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, members)})
	if code != 201 || m["body"] != "" || len(m["e2e"].(map[string]any)["keys"].([]any)) != 2 || m["locked"] != nil {
		t.Fatalf("send: %d %v", code, m)
	}
	if e := next(t, bobSocket); e["message"].(map[string]any)["e2e"] == nil {
		t.Fatalf("event without e2e: %v", e)
	}
	_, list := call(t, srv, "GET", "/api/channels", bob, nil)
	for _, c := range list["channels"].([]any) {
		if c := c.(map[string]any); c["id"] == dm && c["encrypted"] != true {
			t.Fatalf("dm not encrypted: %v", c)
		}
	}
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "plain"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain after: %d %v", code, out)
	}
	id := m["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "plain edit"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain edit: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"e2e": env(ak, members)}); code != 200 || out["edited_at"] == nil || out["e2e"] == nil {
		t.Fatalf("edit: %d %v", code, out)
	}
	code, reply := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "parent_id": id, "e2e": env(ak, members)})
	if code != 201 {
		t.Fatalf("reply: %d %v", code, reply)
	}
	// list and sync carry it; search never finds it
	_, page := call(t, srv, "GET", path, bob, nil)
	if msgs := page["messages"].([]any); msgs[len(msgs)-1].(map[string]any)["e2e"] == nil {
		t.Fatalf("list: %v", page)
	}
	_, sync := call(t, srv, "GET", "/api/sync?since=1", bob, nil)
	if !strings.Contains(fmt.Sprint(sync), "e2e:map[ct:") {
		t.Fatalf("sync: %v", sync)
	}

	// without the license nothing changes: encrypted dms need no Pro
	if code, _ := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": ""}); code != 200 {
		t.Fatalf("remove license: %d", code)
	}
	_, page = call(t, srv, "GET", path, bob, nil)
	if last := page["messages"].([]any)[1].(map[string]any); last["e2e"] == nil || last["locked"] != nil {
		t.Fatalf("open: %v", last)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, members)}); code != 201 || out["e2e"] == nil {
		t.Fatalf("send without license: %d %v", code, out)
	}
	// every other read carries it too: replies, sync and the events
	openAll := func(what string, v any) {
		t.Helper()
		if s := fmt.Sprint(v); !strings.Contains(s, "e2e:map[") || strings.Contains(s, "locked:true") {
			t.Fatalf("%s not open: %v", what, v)
		}
	}
	_, got := call(t, srv, "GET", "/api/messages/"+id, bob, nil)
	openAll("get", got)
	_, replies := call(t, srv, "GET", "/api/messages/"+id+"/replies", bob, nil)
	openAll("replies", replies)
	_, sync = call(t, srv, "GET", "/api/sync?since=1", bob, nil)
	openAll("sync", sync)
	// deleting the reply updates its root, which goes out with its envelope
	if code, _ := call(t, srv, "DELETE", "/api/messages/"+reply["id"].(string), admin, nil); code != 204 {
		t.Fatalf("delete reply: %d", code)
	}
	// events from before the license went come first
	off := false
	for i := 0; ; i++ {
		e := next(t, bobSocket)
		off = off || e["type"] == "license.updated"
		if m, _ := e["message"].(map[string]any); off && e["type"] == "message.updated" && m["id"] == id {
			openAll("event", e)
			break
		}
		if i > 20 {
			t.Fatal("no update of the root")
		}
	}
	// an encrypted message takes reactions, but no plain text over it
	sealed := page["messages"].([]any)[1].(map[string]any)["id"].(string)
	if code, out := call(t, srv, "PUT", "/api/messages/"+sealed+"/reactions/x", bob, nil); code != 204 {
		t.Fatalf("react without license: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+sealed, admin, map[string]any{"body": "over it"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain edit of an encrypted message: %d %v", code, out)
	}
	// the dm takes no plain text; the plain one from before takes reactions
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "still here"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain without license: %d %v", code, out)
	}
	plainID := page["messages"].([]any)[0].(map[string]any)["id"].(string)
	if code, out := call(t, srv, "PUT", "/api/messages/"+plainID+"/reactions/x", admin, nil); code != 200 && code != 204 {
		t.Fatalf("react to plain: %d %v", code, out)
	}
	if code, out := call(t, srv, "PATCH", "/api/messages/"+plainID, admin, map[string]any{"body": "still"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("edit plain: %d %v", code, out)
	}
	// key recovery needs no license either
	if code, out := call(t, srv, "POST", "/api/dms/"+dm+"/key-requests", bob, map[string]any{"kid": bk}); code != 204 {
		t.Fatalf("ask without license: %d %v", code, out)
	}
	if _, out := call(t, srv, "GET", "/api/key-requests", admin, nil); len(out["requests"].([]any)) != 1 {
		t.Fatalf("requests without license: %v", out)
	}

	// the license back: nothing changes either, the plain one stays plain
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	uid := me["workspace"].(map[string]any)["uid"].(string)
	if code, _ := call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|" + uid + "|2099-01-01T00:00:00Z"}); code != 200 {
		t.Fatalf("license back: %d", code)
	}
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "plain again"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain with license back: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(ak, members)}); code != 201 || out["e2e"] == nil {
		t.Fatalf("encrypted with license back: %d %v", code, out)
	}
	_, page = call(t, srv, "GET", path, bob, nil)
	for _, v := range page["messages"].([]any) {
		m := v.(map[string]any)
		switch {
		case m["id"] == sealed && (m["e2e"] == nil || m["locked"] != nil):
			t.Fatalf("not open: %v", m)
		case m["id"] == plainID && (m["e2e"] != nil || m["body"] != "before"):
			t.Fatalf("plain one changed: %v", m)
		}
	}
	for _, p := range []string{"/api/messages/" + id, "/api/messages/" + id + "/replies", "/api/sync?since=1"} {
		_, out := call(t, srv, "GET", p, bob, nil)
		openAll("with license "+p, out)
	}
}

// A client that reached the server over https can encrypt, so its plain text
// to a dm is turned away, even before the first envelope.
func TestPlainDMOverHTTPS(t *testing.T) {
	t.Parallel()
	srv, admin, _, _, _, dm := e2eSetup(t)
	send := func(proto string) int {
		b, _ := json.Marshal(map[string]any{"client_id": clientID(), "body": "plain"})
		req, _ := http.NewRequest("POST", srv.URL+"/api/channels/"+dm+"/messages", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("X-Forwarded-Proto", proto) // from a proxy on this machine, so it counts
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := send("https"); code != 409 {
		t.Fatalf("over https: %d", code)
	}
	if code := send("http"); code != 201 {
		t.Fatalf("over http: %d", code)
	}
}

// The open source build takes encrypted messages, with no license at all.
func TestEncryptedDMWithoutPro(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	adminID := myID(t, srv, admin)
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	path := "/api/channels/" + dm["id"].(string) + "/messages"
	members := map[string]string{adminID: kidOf(t, srv, admin, adminID), bobID: kidOf(t, srv, admin, bobID)}
	code, out := call(t, srv, "POST", path, admin, map[string]any{"client_id": clientID(), "e2e": env(members[adminID], members)})
	if code != 201 || out["e2e"] == nil {
		t.Fatalf("got %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", path, bob, map[string]any{"client_id": clientID(), "body": "plain"}); code != 409 || out["error"] != "dm_encrypted" {
		t.Fatalf("plain after: %d %v", code, out)
	}
	id := out["id"].(string)
	if code, out := call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"e2e": env(members[adminID], members)}); code != 200 || out["e2e"] == nil {
		t.Fatalf("edit: %d %v", code, out)
	}
	if code, out := call(t, srv, "PUT", "/api/messages/"+id+"/reactions/x", bob, nil); code != 204 {
		t.Fatalf("react: %d %v", code, out)
	}
}

// Public keys are for everyone in the workspace; the sealed secret ones never.
// A reset tells the workspace about the new key.
func TestUserKeysAndPins(t *testing.T) {
	t.Parallel()
	srv, admin, _, bob, bobID, _ := e2eSetup(t)
	code, out := call(t, srv, "GET", "/api/users/"+bobID+"/keys", admin, nil)
	if keys := out["keys"].([]any); code != 200 || len(keys) != 1 || keys[0].(map[string]any)["locked"] != nil || keys[0].(map[string]any)["box"] == nil {
		t.Fatalf("keys: %d %v", code, out)
	}
	if code, _ := call(t, srv, "GET", "/api/users/999999/keys", admin, nil); code != 404 {
		t.Fatalf("unknown user: %d", code)
	}

	if _, out := call(t, srv, "GET", "/api/me/pins", bob, nil); out["pins"] != nil {
		t.Fatalf("no pins: %v", out)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/pins", bob, map[string]any{"pins": "sealed"}); code != 204 {
		t.Fatalf("put: %d", code)
	}
	if _, out := call(t, srv, "GET", "/api/me/pins", bob, nil); out["pins"] != "sealed" {
		t.Fatalf("pins: %v", out)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/pins", bob, map[string]any{"pins": strings.Repeat("a", 65<<10)}); code != 400 {
		t.Fatalf("long pins: %d", code)
	}

	adminSocket := dial(t, srv, admin)
	old := kidOf(t, srv, admin, bobID)
	call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob new"), "salt": testSalt, "key": testKey, "device": app})
	e := next(t, adminSocket)
	if e["type"] != "user.updated" || e["user"].(map[string]any)["key"].(map[string]any)["kid"] == old {
		t.Fatalf("event: %v", e)
	}
}

// After a reset, a device that kept the old key seals it with the new password;
// a key something still opens is left alone.
func TestLockKey(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, _, bobID, _ := e2eSetup(t)
	old := kidOf(t, srv, admin, bobID)
	_, out := call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob new"), "salt": testSalt, "key": testKey, "device": app})
	bob := out["token"].(string)
	lock := func(kid, password string, locked any) (int, map[string]any) {
		return call(t, srv, "PUT", "/api/me/keys/"+kid, bob, map[string]any{"auth_key": authKey(password), "locked": locked})
	}
	if code, _ := lock(old, "bob new", "not base64!"); code != 400 {
		t.Fatalf("bad locked: %d", code)
	}
	// a session alone does not do: it could put junk where the real key goes
	if code, out := lock(old, "bob password", b64(136)); code != 403 || out["error"] != "wrong_password" {
		t.Fatalf("old password: %d %v", code, out)
	}
	if code, _ := lock(old, "bob new", b64(136)); code != 204 {
		t.Fatalf("lock: %d", code)
	}
	if code, _ := lock(old, "bob new", b64(136)); code != 404 {
		t.Fatalf("twice: %d", code)
	}
	if code, _ := lock(kidOf(t, srv, admin, adminID), "bob new", b64(136)); code != 404 {
		t.Fatalf("someone else's: %d", code)
	}
	_, keys := call(t, srv, "POST", "/api/me/keys", bob, map[string]any{"auth_key": authKey("bob new")})
	if k := keys["keys"].([]any)[0].(map[string]any); k["locked"] != b64(136) {
		t.Fatalf("keys: %v", keys)
	}
}
