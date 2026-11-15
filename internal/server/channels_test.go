package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

// channels returns the channel list of a user, keyed by name ("" for dms).
func channels(t *testing.T, srv *httptest.Server, token string) map[string]map[string]any {
	t.Helper()
	code, out := call(t, srv, "GET", "/api/channels", token, nil)
	if code != 200 {
		t.Fatalf("channels: %d %v", code, out)
	}
	m := map[string]map[string]any{}
	for _, c := range out["channels"].([]any) {
		c := c.(map[string]any)
		name, _ := c["name"].(string)
		m[name] = c
	}
	return m
}

// memberIDs returns the member list of a channel, or nil when the call is not 200.
func memberIDs(t *testing.T, srv *httptest.Server, token, id string) []any {
	t.Helper()
	code, out := call(t, srv, "GET", "/api/channels/"+id+"/members", token, nil)
	if code != 200 {
		return nil
	}
	return out["user_ids"].([]any)
}

func createChannel(t *testing.T, srv *httptest.Server, token, name, kind string) string {
	t.Helper()
	code, out := call(t, srv, "POST", "/api/channels", token, map[string]any{"name": name, "kind": kind})
	if code != 201 {
		t.Fatalf("create %s: %d %v", name, code, out)
	}
	return out["id"].(string)
}

func TestGeneral(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	if _, ok := channels(t, srv, admin)["general"]; !ok {
		t.Fatal("admin is not in #general")
	}
	// old messages do not count as unread for people who join later
	db.DB().ExecContext(t.Context(), "UPDATE channels SET last_seq = 7")
	bob, _ := join(t, srv, admin, "bob@example.com")
	g := channels(t, srv, bob)["general"]
	if g == nil || g["last_read_seq"] != 7.0 || g["notify_level"] != "mentions" {
		t.Fatalf("bob in general: %v", g)
	}
}

func TestCreateChannel(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)

	createChannel(t, srv, admin, "Random", "")
	if code, out := call(t, srv, "POST", "/api/channels", admin, map[string]any{"name": "#random"}); code != 409 || out["error"] != "name_taken" {
		t.Fatalf("same name: %d %v", code, out)
	}
	for _, body := range []map[string]any{{"name": " "}, {"name": "x", "kind": "dm"}} {
		if code, _ := call(t, srv, "POST", "/api/channels", admin, body); code != 400 {
			t.Fatalf("%v: %d", body, code)
		}
	}
	if c := channels(t, srv, admin)["Random"]; c == nil || c["kind"] != "public" {
		t.Fatalf("creator is not in the channel: %v", c)
	}
}

func TestPrivateChannel(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	id := createChannel(t, srv, admin, "secret", "private")

	// people outside cannot see it in any way
	_, out := call(t, srv, "GET", "/api/channels/browse", bob, nil)
	for _, c := range out["channels"].([]any) {
		if c.(map[string]any)["name"] == "secret" {
			t.Fatal("private channel in browse")
		}
	}
	for _, path := range []string{"/join", "/leave", "/members"} {
		if code, _ := call(t, srv, "POST", "/api/channels/"+id+path, bob, map[string]any{"user_id": bobID}); code != 404 {
			t.Fatalf("%s from outside: %d", path, code)
		}
	}

	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/join", admin, nil); code != 404 {
		t.Fatalf("join a private channel, even as a member: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/members", admin, map[string]any{"user_id": bobID}); code != 204 {
		t.Fatalf("add bob: %d", code)
	}
	if _, ok := channels(t, srv, bob)["secret"]; !ok {
		t.Fatal("bob is not in the channel")
	}
	if ids := memberIDs(t, srv, bob, id); len(ids) != 2 || !slices.Contains(ids, any(bobID)) {
		t.Fatalf("members: %v", ids)
	}
	if code, _ := call(t, srv, "GET", "/api/channels/"+id+"/members", carol, nil); code != 404 {
		t.Fatalf("members from outside: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/members", admin, map[string]any{"user_id": "999999"}); code != 400 {
		t.Fatalf("add unknown user: %d", code)
	}
	// only admins and the creator can remove people
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+id+"/members/"+bobID, carol, nil); code != 404 {
		t.Fatalf("remove from outside: %d", code)
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+id+"/members/"+bobID, bob, nil); code != 403 {
		t.Fatalf("member removes: %d", code)
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+id+"/members/"+bobID, admin, nil); code != 204 {
		t.Fatalf("admin removes: %d", code)
	}
	if _, ok := channels(t, srv, bob)["secret"]; ok {
		t.Fatal("bob is still in the channel")
	}
}

func TestJoinAndLeave(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID := me["id"].(string)
	bob, _ := join(t, srv, admin, "bob@example.com")
	id := createChannel(t, srv, admin, "random", "public")

	_, out := call(t, srv, "GET", "/api/channels/browse", bob, nil)
	if list := out["channels"].([]any); len(list) != 2 || list[1].(map[string]any)["joined"] != false {
		t.Fatalf("browse: %v", out)
	}
	for range 2 { // joining twice is fine
		if code, out := call(t, srv, "POST", "/api/channels/"+id+"/join", bob, nil); code != 200 || out["name"] != "random" {
			t.Fatalf("join: %d %v", code, out)
		}
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/members", bob, map[string]any{"user_id": adminID}); code != 204 {
		t.Fatalf("member adds someone: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/leave", bob, nil); code != 204 {
		t.Fatalf("leave: %d", code)
	}
	if _, ok := channels(t, srv, bob)["random"]; ok {
		t.Fatal("still a member after leave")
	}
	// a public channel's members are readable from outside
	if ids := memberIDs(t, srv, bob, id); len(ids) != 1 || ids[0] != adminID {
		t.Fatalf("members after leave: %v", ids)
	}
	for _, path := range []string{"/api/channels/999999/members", "/api/channels/abc/members"} {
		if code, _ := call(t, srv, "GET", path, bob, nil); code != 404 {
			t.Fatalf("%s: %d", path, code)
		}
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+id+"/members", bob, map[string]any{"user_id": adminID}); code != 403 {
		t.Fatalf("outsider adds someone: %d", code)
	}
	if code, _ := call(t, srv, "POST", "/api/channels/999999/join", bob, nil); code != 404 {
		t.Fatalf("unknown channel: %d", code)
	}
}

func TestDM(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID := me["id"].(string)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, carolID := join(t, srv, admin, "carol@example.com")

	// two requests at the same time for the same group get one channel
	ids := make(chan string, 2)
	b, _ := json.Marshal(map[string]any{"user_ids": []string{bobID, carolID}})
	for range 2 {
		go func() {
			req, _ := http.NewRequest("POST", srv.URL+"/api/dms", bytes.NewReader(b))
			req.Header.Set("Authorization", "Bearer "+admin)
			resp, err := srv.Client().Do(req)
			if err != nil {
				ids <- ""
				return
			}
			var out map[string]any
			json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			id, _ := out["id"].(string)
			ids <- id
		}()
	}
	group1, group2 := <-ids, <-ids
	if group1 == "" || group1 != group2 {
		t.Fatalf("got %q and %q", group1, group2)
	}
	code, out := call(t, srv, "POST", "/api/dms", bob, map[string]any{"user_ids": []string{carolID, adminID, carolID}})
	if code != 200 || out["id"] != group1 || out["kind"] != "dm" || out["notify_level"] != "all" || len(out["member_ids"].([]any)) != 3 {
		t.Fatalf("same group from bob: %d %v", code, out)
	}
	var n int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM channel_members WHERE channel_id = ?1", group1).Scan(&n)
	if n != 3 || len(memberIDs(t, srv, bob, group1)) != 3 {
		t.Fatalf("members: %d", n)
	}
	if _, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}}); out["id"] == group1 {
		t.Fatal("1:1 dm is the group dm")
	}

	for _, body := range []map[string]any{
		{"user_ids": []string{}},
		{"user_ids": []string{"999999"}},
		{"user_ids": []any{5}}, // ids are strings
	} {
		if code, out := call(t, srv, "POST", "/api/dms", admin, body); code != 400 {
			t.Fatalf("%v: %d %v", body, code, out)
		}
	}
	call(t, srv, "PATCH", "/api/admin/settings", admin, map[string]any{"dm.max_members": 2})
	if code, _ := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID, carolID}}); code != 400 {
		t.Fatalf("over dm.max_members: %d", code)
	}
	for _, path := range []string{"/leave", "/members"} {
		if code, out := call(t, srv, "POST", "/api/channels/"+group1+path, bob, map[string]any{"user_id": adminID}); code != 400 || out["error"] != "dm_members_fixed" {
			t.Fatalf("%s on dm: %d %v", path, code, out)
		}
	}
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+group1+"/members/"+bobID, admin, nil); code != 400 {
		t.Fatalf("remove from dm: %d", code)
	}

	// a dm with someone deactivated still opens; a new one with them does not
	_, withCarol := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{carolID}})
	if code, _ := call(t, srv, "POST", "/api/users/"+carolID+"/deactivate", admin, nil); code != 204 {
		t.Fatalf("deactivate: %d", code)
	}
	if code, out := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{carolID}}); code != 200 || out["id"] != withCarol["id"] {
		t.Fatalf("old dm with a deactivated user: %d %v", code, out)
	}
	if code, out := call(t, srv, "POST", "/api/dms", bob, map[string]any{"user_ids": []string{carolID}}); code != 400 {
		t.Fatalf("new dm with a deactivated user: %d %v", code, out)
	}
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM channels WHERE kind = 'dm'").Scan(&n)
	if n != 3 {
		t.Fatalf("dms: %d", n)
	}
}
