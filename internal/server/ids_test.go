package server

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/budgiechat/budgiechat/internal/auth"
)

var wireID = regexp.MustCompile(`^[1-9][0-9]{16,18}$`)

// notRowIDs are id named fields that hold no row id.
var notRowIDs = map[string]bool{
	"client_id":        true, // the client's uuid
	"parent_client_id": true, // the root's
	"kid":              true, // a key's fingerprint, 32 hex
}

// checkWire walks a response: row ids are strings of app made ids (or null), never
// JSON numbers; rev and seq are numbers. seen gets every field it checked.
func checkWire(t *testing.T, where string, v any, seen map[string]bool) {
	t.Helper()
	switch v := v.(type) {
	case []any:
		for i, e := range v {
			checkWire(t, fmt.Sprintf("%s[%d]", where, i), e, seen)
		}
	case map[string]any:
		for k, e := range v {
			at := where + "." + k
			switch {
			case notRowIDs[k]:
				seen[k+" (not a row id)"] = true
			case k == "id" || k == "created_by" || strings.HasSuffix(k, "_id"):
				seen[k] = true
				if s, ok := e.(string); e != nil && (!ok || !wireID.MatchString(s)) {
					t.Errorf("%s = %#v, want an id string", at, e)
				}
			case strings.HasSuffix(k, "_ids"):
				seen[k] = true
				list, ok := e.([]any)
				if e != nil && !ok {
					t.Errorf("%s = %#v, want a list", at, e)
				}
				for _, x := range list {
					if s, ok := x.(string); !ok || !wireID.MatchString(s) {
						t.Errorf("%s holds %#v, want id strings", at, x)
					}
				}
			case k == "rev" || k == "seq":
				seen[k] = true
				// a reply has no seq
				if _, ok := e.(float64); !ok && (k == "rev" || e != nil) {
					t.Errorf("%s = %#v, want a JSON number", at, e)
				}
			default:
				checkWire(t, at, e, seen)
			}
		}
	}
}

// Every id the API sends is a string of an app made id; rev and seq stay numbers.
func TestWireIDs(t *testing.T) {
	t.Parallel()
	srv, admin, adminID, bob, bobID, dm := e2eSetup(t)
	general := channels(t, srv, admin)["general"]["id"].(string)
	code, file := upload(t, srv, admin, "notes.txt", "text/plain", []byte("hello"))
	if code != 201 {
		t.Fatalf("upload: %d %v", code, file)
	}
	code, top := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{
		"client_id": clientID(), "body": "<@" + bobID + "> look", "file_ids": []string{file["id"].(string)}})
	if code != 201 {
		t.Fatalf("send: %d %v", code, top)
	}
	root := top["id"].(string)
	code, reply := call(t, srv, "POST", "/api/channels/"+general+"/messages", bob, map[string]any{
		"client_id": clientID(), "body": "reply", "parent_id": root})
	if code != 201 {
		t.Fatalf("reply: %d %v", code, reply)
	}
	// a reply names who wrote its root and the root's client_id; a top level message does not
	if reply["parent_user_id"] != adminID || reply["parent_client_id"] != top["client_id"] || top["parent_user_id"] != nil {
		t.Fatalf("root of the reply: %v %v", reply, top)
	}
	members := map[string]string{adminID: kidOf(t, srv, admin, adminID), bobID: kidOf(t, srv, admin, bobID)}
	code, sealed := call(t, srv, "POST", "/api/channels/"+dm+"/messages", admin, map[string]any{
		"client_id": clientID(), "e2e": env(members[adminID], members)})
	if code != 201 {
		t.Fatalf("encrypted send: %d %v", code, sealed)
	}
	reminder := remind(t, srv, admin, root)
	_ = invite(t, srv, admin, "") // stays open, so the list has it
	// bob gets a new key
	code, out := call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("bob new"), "salt": testSalt, "key": testKey, "device": app})
	if code != 200 {
		t.Fatalf("reset: %d %v", code, out)
	}
	bob = out["token"].(string)
	code, hook := call(t, srv, "POST", "/api/admin/webhooks", admin, map[string]any{"channel_id": general, "name": "CI"})
	if code != 201 {
		t.Fatalf("webhook: %d %v", code, hook)
	}

	seen := map[string]bool{}
	for _, r := range []struct{ token, path string }{
		{admin, "/api/me"},
		{admin, "/api/users"},
		{admin, "/api/channels"},
		{admin, "/api/channels/browse"},
		{admin, "/api/channels/" + general + "/members"},
		{admin, "/api/channels/" + general + "/messages"},
		{admin, "/api/channels/" + dm + "/messages"},
		{admin, "/api/messages/" + root},
		{admin, "/api/messages/" + root + "/replies"},
		{admin, "/api/sync?since=1"},
		{admin, "/api/reminders"},
		{admin, "/api/invites"},
		{admin, "/api/search?q=look"},
		{admin, "/api/admin/webhooks"},
	} {
		code, out := call(t, srv, "GET", r.path, r.token, nil)
		if code != 200 || out == nil {
			t.Fatalf("%s: %d %v", r.path, code, out)
		}
		checkWire(t, r.path, out, seen)
	}
	_, keys := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("correct horse")})
	for name, v := range map[string]map[string]any{"POST /api/me/keys": keys, "upload": file, "send": top,
		"reply": reply, "encrypted send": sealed, "POST /api/admin/webhooks": hook} {
		checkWire(t, name, v, seen)
	}
	if reminder == "" || !wireID.MatchString(reminder) {
		t.Errorf("reminder id %q", reminder)
	}
	// the walk reached the fields that matter
	for _, k := range []string{"id", "kid (not a row id)", "created_by", "user_id", "channel_id", "parent_id", "message_id", "rev", "seq"} {
		if !seen[k] {
			t.Errorf("no %s in any response", k)
		}
	}
	t.Logf("fields checked: %v", seen)
}

// rev counts per workspace: two workspaces on one server each start at 1 and
// their sync never shows the other's messages.
func TestRevPerWorkspace(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	ada := setup(t, srv)
	ctx := t.Context()
	// the second workspace has no setup of its own over the API
	ws2, err := db.Workspaces().Create(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.Users().Create(ctx, ws2, "o@example.com", "O", "o", "x", "admin")
	if err != nil {
		t.Fatal(err)
	}
	other, err := auth.CreateSession(ctx, db, u.ID, "macos", "test")
	if err != nil {
		t.Fatal(err)
	}
	otherCh := createChannel(t, srv, other, "talk", "public")
	general := channels(t, srv, ada)["general"]["id"].(string)

	for i := range 3 {
		send(t, srv, ada, general, fmt.Sprint("a", i))
	}
	b1 := send(t, srv, other, otherCh, "b0")["id"].(string)
	b2 := send(t, srv, other, otherCh, "b1")["id"].(string)
	send(t, srv, ada, general, "a3")

	sync := func(token string, since int) map[string]any {
		t.Helper()
		code, out := call(t, srv, "GET", fmt.Sprint("/api/sync?since=", since), token, nil)
		if code != 200 {
			t.Fatalf("sync: %d %v", code, out)
		}
		return out
	}
	revs := func(out map[string]any) (revs []float64, ids []string) {
		t.Helper()
		if out["reset"] != nil {
			t.Fatalf("reset: %v", out)
		}
		for _, c := range out["changes"].([]any) {
			c := c.(map[string]any)
			revs = append(revs, c["rev"].(float64))
			ids = append(ids, c["message"].(map[string]any)["id"].(string))
		}
		return revs, ids
	}
	// from 0 the log has gone past the client: start again at the newest rev
	if out := sync(other, 0); out["reset"] != true || out["rev"] != float64(2) {
		t.Fatalf("other from 0: %v", out)
	}
	if r, ids := revs(sync(other, 1)); fmt.Sprint(r) != "[2]" || ids[0] != b2 {
		t.Fatalf("other since 1: revs %v ids %v (b1 %s b2 %s)", r, ids, b1, b2)
	}
	if r, _ := revs(sync(ada, 1)); fmt.Sprint(r) != "[2 3 4]" {
		t.Fatalf("ada since 1: revs %v", r)
	}
	// ada's rev 4 is past the other workspace's last one
	if out := sync(other, 4); out["reset"] != true || out["rev"] != float64(2) {
		t.Fatalf("other ahead: %v", out)
	}
}
