package server

import (
	"testing"

	"github.com/budgiechat/budgiechat/push"
)

// A call's start notifies like a message: notify level, mute and dnd apply, the starter is left out.
func TestCallStartNotifiesLikeAMessage(t *testing.T) {
	srv, db := startCalls(t, push.Log{}, fakePro{}, withCalls(t))
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	uid := me["workspace"].(map[string]any)["uid"].(string)
	call(t, srv, "PUT", "/api/admin/license", admin, map[string]any{"license": "ok|" + uid + "|2099-01-01T00:00:00Z"})
	general := channels(t, srv, admin)["general"]["id"].(string)

	users, tokens := map[string]string{}, map[string]string{}
	for _, name := range []string{"all", "mentions", "none", "muted", "dnd", "focus"} {
		token, id := join(t, srv, admin, name+"@example.com")
		users[name], tokens[name] = id, token
		prefs := map[string]any{"notify_level": "all"}
		switch name {
		case "mentions", "none":
			prefs["notify_level"] = name
		case "muted":
			prefs["muted"] = true
		case "dnd":
			call(t, srv, "PATCH", "/api/me", token, map[string]any{"dnd": map[string]any{}})
		case "focus":
			call(t, srv, "PATCH", "/api/me", token, map[string]any{"dnd": map[string]any{"mode": "focus"}})
		}
		if code, _ := call(t, srv, "PATCH", "/api/channels/"+general+"/prefs", token, prefs); code != 200 {
			t.Fatalf("prefs of %s: %d", name, code)
		}
	}
	allWS := dial(t, srv, tokens["all"])

	adminWS := dial(t, srv, admin)
	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "r"})
	e := waitFor(t, allWS, "message.new")
	if _, line := lineIn(t, e); line["event"] != "started" || e["notify"] != true {
		t.Fatalf("started for all: %v", e)
	}

	want := map[string]bool{"all": true, "focus": true}
	for name, id := range users {
		held, _, _, ok := heldJob(t, db, id, general)
		if ok != want[name] || held != (name == "focus") {
			t.Fatalf("%s: job %v, held %v", name, ok, held)
		}
	}
	if _, _, _, ok := heldJob(t, db, adminID, general); ok {
		t.Fatal("a job for the starter")
	}
}
