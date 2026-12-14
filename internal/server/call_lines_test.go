package server

import (
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/budgiechat/budgiechat/push"
)

// cursors returns last_seq and last_read_seq of a channel for this user.
func cursors(t *testing.T, srv *httptest.Server, token, id string) (last, read float64) {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/channels", token, nil)
	for _, c := range out["channels"].([]any) {
		if c := c.(map[string]any); c["id"] == id {
			return c["last_seq"].(float64), c["last_read_seq"].(float64)
		}
	}
	t.Fatalf("no channel %s", id)
	return 0, 0
}

func unreadOf(t *testing.T, srv *httptest.Server, token, id string) int {
	t.Helper()
	last, read := cursors(t, srv, token, id)
	return int(last - read)
}

// lineOn waits for the next message.new and returns its call.
func lineOn(t *testing.T, c *websocket.Conn) (msg, line map[string]any) {
	t.Helper()
	return lineIn(t, waitFor(t, c, "message.new"))
}

func lineIn(t *testing.T, e map[string]any) (msg, line map[string]any) {
	t.Helper()
	msg = e["message"].(map[string]any)
	line, ok := msg["call"].(map[string]any)
	if !ok {
		t.Fatalf("no call in %v", msg)
	}
	if msg["body"] != "" || msg["e2e"] != nil || msg["parent_id"] != nil || msg["client_id"] == "" {
		t.Fatalf("line message: %v", msg)
	}
	return msg, line
}

func TestCallLineInAChannel(t *testing.T) {
	srv, _ := startCalls(t, push.Log{}, nil, withCalls(t))
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	first := send(t, srv, admin, general, "before the call")
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": first["seq"]}); code != 204 {
		t.Fatalf("read: %d", code)
	}
	carolBefore := unreadOf(t, srv, carol, general)
	bobWS, adminWS := dial(t, srv, bob), dial(t, srv, admin)

	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "r"})
	event := waitFor(t, bobWS, "message.new")
	msg, line := lineIn(t, event)
	if line["event"] != "started" || line["by"] != adminID || msg["user_id"] != adminID {
		t.Fatalf("line: %v", msg)
	}
	for _, k := range []string{"seconds", "people", "missed"} {
		if _, ok := line[k]; ok {
			t.Fatalf("started has %s: %v", k, line)
		}
	}

	// a start is unread like a message, for everyone but the starter
	if n := unreadOf(t, srv, bob, general); n != 1 {
		t.Fatalf("bob's unread: %d", n)
	}
	if n := unreadOf(t, srv, admin, general); n != 0 {
		t.Fatalf("admin's unread: %d", n)
	}
	if n := unreadOf(t, srv, carol, general); n != carolBefore+1 {
		t.Fatalf("carol's unread: %d, was %d", n, carolBefore)
	}

	// in the list and in sync like any message, in search not
	id := msg["id"].(string)
	_, list := call(t, srv, "GET", "/api/channels/"+general+"/messages", bob, nil)
	msgs := list["messages"].([]any)
	if !slices.ContainsFunc(msgs, func(m any) bool {
		return m.(map[string]any)["id"] == id && m.(map[string]any)["call"] != nil
	}) {
		t.Fatalf("list: %v", msgs)
	}
	_, synced := call(t, srv, "GET", "/api/sync?since="+strconv.Itoa(int(event["rev"].(float64))-1), bob, nil)
	found := false
	for _, c := range synced["changes"].([]any) {
		if m := c.(map[string]any)["message"].(map[string]any); m["id"] == id && m["call"] != nil {
			found = true
		}
	}
	if !found {
		t.Fatalf("sync: %v", synced)
	}
	if _, out := call(t, srv, "GET", "/api/search?q=started", admin, nil); len(out["messages"].([]any)) != 0 {
		t.Fatalf("search: %v", out)
	}

	// a line stays as it is, for its writer and for an admin
	path := "/api/messages/" + id
	for _, c := range []struct{ method, path string }{
		{"PATCH", path}, {"DELETE", path}, {"PUT", path + "/reactions/x"}, {"DELETE", path + "/reactions/x"},
	} {
		code, out := call(t, srv, c.method, c.path, admin, map[string]any{"body": "changed"})
		if code != 400 || out["error"] != "invalid_input" {
			t.Fatalf("%s %s: %d %v", c.method, c.path, code, out)
		}
	}
	code, out := call(t, srv, "POST", "/api/channels/"+general+"/messages", bob,
		map[string]any{"client_id": clientID(), "body": "reply", "parent_id": id})
	if code != 400 {
		t.Fatalf("reply: %d %v", code, out)
	}
	code, out = call(t, srv, "POST", "/api/reminders", bob,
		map[string]any{"message_id": id, "remind_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
	if code != 404 {
		t.Fatalf("reminder: %d %v", code, out)
	}
}

func TestCallLinesInADMOfTwo(t *testing.T) {
	srv, db := startCalls(t, push.Log{}, nil, withCalls(t))
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	adminID := myID(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dmID := dm["id"].(string)
	// an encrypted dm takes these lines too, and stays encrypted
	if _, err := db.DB().Exec("UPDATE channels SET encrypted = 1 WHERE id = ?", dmID); err != nil {
		t.Fatal(err)
	}
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	// nobody answers: the start and the missed call are unread for bob and only for him, with a push job
	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": dmID, "ref": "r"})
	offer := waitFor(t, adminWS, "call.offer")
	if _, line := lineOn(t, bobWS); line["event"] != "started" || line["by"] != adminID {
		t.Fatalf("started line: %v", line)
	}
	sendFrame(t, adminWS, map[string]any{"type": "call_leave", "session": offer["session"]})
	msg, line := lineOn(t, bobWS)
	if line["event"] != "ended" || line["by"] != adminID || line["people"] != 1.0 || line["missed"] != true || line["seconds"] == nil {
		t.Fatalf("missed line: %v", msg)
	}
	if n := unreadOf(t, srv, bob, dmID); n != 2 {
		t.Fatalf("bob's unread: %d", n)
	}
	if n := unreadOf(t, srv, admin, dmID); n != 0 {
		t.Fatalf("admin's unread: %d", n)
	}
	if _, _, _, ok := heldJob(t, db, bobID, dmID); !ok {
		t.Fatal("no push job for the missed call")
	}
	if _, _, _, ok := heldJob(t, db, adminID, dmID); ok {
		t.Fatal("a push job for the caller")
	}
	if code, _ := call(t, srv, "POST", "/api/channels/"+dmID+"/read", bob, map[string]any{"seq": msg["seq"]}); code != 204 {
		t.Fatalf("read: %d", code)
	}
	if _, _, _, ok := heldJob(t, db, bobID, dmID); ok {
		t.Fatal("the read did not close the job")
	}

	// answered: both in, both out. The push that waited on the start is dropped, no missed
	time.Sleep(1100 * time.Millisecond)
	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": dmID, "ref": "r2"})
	offer = waitFor(t, adminWS, "call.offer")
	if _, line := lineOn(t, bobWS); line["event"] != "started" {
		t.Fatalf("started line: %v", line)
	}
	if _, _, _, ok := heldJob(t, db, bobID, dmID); !ok {
		t.Fatal("no push job for the start")
	}
	sendFrame(t, bobWS, map[string]any{"type": "call_join", "channel_id": dmID, "ref": "b"})
	bobOffer := waitFor(t, bobWS, "call.offer")
	sendFrame(t, adminWS, map[string]any{"type": "call_leave", "session": offer["session"]})
	sendFrame(t, bobWS, map[string]any{"type": "call_leave", "session": bobOffer["session"]})
	lineOn(t, adminWS) // its start
	_, line = lineOn(t, adminWS)
	if line["event"] != "ended" || line["people"] != 2.0 {
		t.Fatalf("answered line: %v", line)
	}
	if _, ok := line["missed"]; ok {
		t.Fatalf("answered and missed: %v", line)
	}
	if _, _, _, ok := heldJob(t, db, bobID, dmID); ok {
		t.Fatal("a push job for an answered call")
	}
	if a := channelEncrypted(t, srv, admin, dmID); !a {
		t.Fatal("the dm stopped being encrypted")
	}
}

func myID(t *testing.T, srv *httptest.Server, token string) string {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/me", token, nil)
	return out["id"].(string)
}

func channelEncrypted(t *testing.T, srv *httptest.Server, token, id string) bool {
	t.Helper()
	_, out := call(t, srv, "GET", "/api/channels", token, nil)
	for _, c := range out["channels"].([]any) {
		if c := c.(map[string]any); c["id"] == id {
			return c["encrypted"] == true
		}
	}
	return false
}

// a push job that counted a message before the call keeps it when the call ends
func TestCallEndKeepsEarlierMessagePush(t *testing.T) {
	srv, db := startCalls(t, push.Log{}, nil, withCalls(t))
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dmID := dm["id"].(string)
	first := send(t, srv, admin, dmID, "before the call")
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": dmID, "ref": "r"})
	offer := waitFor(t, adminWS, "call.offer")
	lineOn(t, bobWS) // started
	sendFrame(t, bobWS, map[string]any{"type": "call_join", "channel_id": dmID, "ref": "b"})
	bobOffer := waitFor(t, bobWS, "call.offer")
	sendFrame(t, adminWS, map[string]any{"type": "call_leave", "session": offer["session"]})
	sendFrame(t, bobWS, map[string]any{"type": "call_leave", "session": bobOffer["session"]})
	lineOn(t, adminWS) // started
	if _, line := lineOn(t, adminWS); line["event"] != "ended" {
		t.Fatalf("ended line: %v", line)
	}

	var last string
	var count int
	if err := db.DB().QueryRow(`SELECT last_message_id, msg_count FROM notify_jobs WHERE user_id = ? AND channel_id = ?`,
		bobID, dmID).Scan(&last, &count); err != nil {
		t.Fatalf("job gone: %v", err)
	}
	if last != first["id"] || count != 1 {
		t.Fatalf("job: last %s count %d, want %v 1", last, count, first["id"])
	}
}
