package server

import (
	"testing"
)

func TestPatchMe(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	bobWS := dial(t, srv, bob)

	code, me := call(t, srv, "PATCH", "/api/me", admin, map[string]any{"display_name": "  Ada L.  ", "dnd": map[string]any{"until": "2030-01-02T03:04:05Z"}})
	if dnd, _ := me["dnd"].(map[string]any); code != 200 || me["display_name"] != "Ada L." || dnd["until"] != "2030-01-02T03:04:05Z" ||
		dnd["focus"] != false || me["limits"] == nil {
		t.Fatalf("patch: %d %v", code, me)
	}
	if e := next(t, bobWS); e["type"] != "user.updated" || e["user"].(map[string]any)["display_name"] != "Ada L." {
		t.Fatalf("event: %v", e)
	}
	// a missing field stays; null ends dnd
	if _, me := call(t, srv, "PATCH", "/api/me", admin, map[string]any{"dnd": nil}); me["dnd"] != nil || me["display_name"] != "Ada L." {
		t.Fatalf("clear dnd: %v", me)
	}
	for _, body := range []map[string]any{{"display_name": " "}, {"dnd": map[string]any{"until": "tomorrow"}},
		{"dnd": map[string]any{"until": "2001-01-01T00:00:00Z"}}, {"dnd": "soon"}} {
		if code, _ := call(t, srv, "PATCH", "/api/me", admin, body); code != 400 {
			t.Fatalf("%v: %d", body, code)
		}
	}
}

func TestChannelPrefs(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	path := "/api/channels/" + general + "/prefs"
	bobWS := dial(t, srv, bob)

	code, c := call(t, srv, "PATCH", path, bob, map[string]any{"notify_level": "all"})
	if code != 200 || c["notify_level"] != "all" || c["muted"] != false {
		t.Fatalf("level: %d %v", code, c)
	}
	if e := next(t, bobWS); e["type"] != "channel.updated" || e["channel_id"] != general {
		t.Fatalf("event: %v", e)
	}

	// with level all a message makes a job; muting drops it
	send(t, srv, admin, general, "hello all")
	next(t, bobWS)
	var jobs int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM notify_jobs").Scan(&jobs)
	if jobs != 1 {
		t.Fatalf("jobs before mute: %d", jobs)
	}
	if _, c := call(t, srv, "PATCH", path, bob, map[string]any{"muted": true}); c["muted"] != true || c["notify_level"] != "all" {
		t.Fatalf("mute: %v", c)
	}
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM notify_jobs").Scan(&jobs)
	if jobs != 0 {
		t.Fatalf("jobs after mute: %d", jobs)
	}

	if code, _ := call(t, srv, "PATCH", path, bob, map[string]any{"notify_level": "loud"}); code != 400 {
		t.Fatalf("bad level: %d", code)
	}
	random := createChannel(t, srv, admin, "random", "public")
	if code, _ := call(t, srv, "PATCH", "/api/channels/"+random+"/prefs", bob, map[string]any{"muted": true}); code != 404 {
		t.Fatalf("not a member: %d", code)
	}
}
