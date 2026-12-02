package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/budgiechat/budgiechat/push"
)

// dial opens a socket and reads hello.
func dial(t *testing.T, srv *httptest.Server, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/ws", &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	if e := next(t, c); e["type"] != "hello" {
		t.Fatalf("first event: %v", e)
	}
	return c
}

// next reads one event.
func next(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var e map[string]any
	if err := json.Unmarshal(b, &e); err != nil {
		t.Fatalf("event is not a json object: %v: %.200s", err, b)
	}
	return e
}

func TestRealtimeMessage(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	sent := send(t, srv, admin, general, "hello *bob*")
	for _, c := range []*websocket.Conn{bobWS, adminWS} { // the writer gets the echo too
		e := next(t, c)
		m := e["message"].(map[string]any)
		if e["type"] != "message.new" || e["rev"] == nil || m["id"] != sent["id"] || m["client_id"] != sent["client_id"] {
			t.Fatalf("event: %v", e)
		}
	}

	// a reply sends the reply and the root with its new count
	call(t, srv, "POST", "/api/channels/"+general+"/messages", bob,
		map[string]any{"client_id": clientID(), "body": "hi", "parent_id": sent["id"]})
	if e := next(t, adminWS); e["type"] != "message.new" {
		t.Fatalf("reply event: %v", e)
	}
	if e := next(t, adminWS); e["type"] != "message.updated" || e["message"].(map[string]any)["reply_count"] != 1.0 {
		t.Fatalf("root event: %v", e)
	}
}

func TestRealtimeEvents(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	id := send(t, srv, admin, general, "react to me")["id"].(string)
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	call(t, srv, "PUT", "/api/messages/"+id+"/reactions/"+url.PathEscape("👍"), bob, nil)
	if e := next(t, adminWS); e["type"] != "message.updated" || len(e["message"].(map[string]any)["reactions"].([]any)) != 1 {
		t.Fatalf("reaction: %v", e)
	}
	next(t, bobWS)

	call(t, srv, "POST", "/api/channels/"+general+"/read", bob, map[string]any{"seq": 1})
	if e := next(t, bobWS); e["type"] != "read" || e["channel_id"] != general || e["last_read_seq"] != 1.0 {
		t.Fatalf("read: %v", e)
	}

	random := createChannel(t, srv, admin, "random", "public")
	if e := next(t, adminWS); e["type"] != "channel.updated" || e["channel_id"] != random {
		t.Fatalf("create: %v", e)
	}
	call(t, srv, "POST", "/api/channels/"+random+"/join", bob, nil)
	for _, c := range []*websocket.Conn{adminWS, bobWS} {
		if e := next(t, c); e["type"] != "member.joined" || e["user_id"] != bobID {
			t.Fatalf("join: %v", e)
		}
	}
	call(t, srv, "POST", "/api/channels/"+random+"/leave", bob, nil)
	for _, c := range []*websocket.Conn{adminWS, bobWS} { // bob hears it too and drops the channel
		if e := next(t, c); e["type"] != "member.left" || e["user_id"] != bobID {
			t.Fatalf("leave: %v", e)
		}
	}

	// a new person is announced to the workspace
	join(t, srv, admin, "carol@example.com")
	if e := next(t, bobWS); e["type"] != "user.updated" || e["user"].(map[string]any)["email"] != "carol@example.com" {
		t.Fatalf("new user: %v", e)
	}
	next(t, adminWS)

	// logout closes this session's socket
	call(t, srv, "POST", "/api/logout", bob, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := bobWS.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("socket still open after logout: %v", err)
	}
}

func TestDeactivateClosesSockets(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	call(t, srv, "POST", "/api/users/"+bobID+"/deactivate", admin, nil)
	if e := next(t, adminWS); e["type"] != "user.updated" || e["user"].(map[string]any)["deactivated"] != true {
		t.Fatalf("deactivate event: %v", e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := bobWS.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("socket still open after deactivate: %v", err)
	}
}

func TestSocketNeedsAuthAndSameOrigin(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/ws"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, resp, err := websocket.Dial(ctx, u, nil); err == nil || resp.StatusCode != 401 {
		t.Fatalf("no token: %v", err)
	}
	// a page on another site could only bring the cookie
	_, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{
		"Cookie": {"budgie_session=" + admin},
		"Origin": {"https://evil.example"},
	}})
	if err == nil || resp.StatusCode != 403 {
		t.Fatalf("other origin: %v", err)
	}
	// a bearer token cannot come from a browser page, so an app's Origin does not matter
	c, _, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: http.Header{
		"Authorization": {"Bearer " + admin},
		"Origin":        {"https://proxy.example"},
	}})
	if err != nil {
		t.Fatalf("app behind another host: %v", err)
	}
	c.CloseNow()
}

func TestPresenceOverSocket(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID := me["id"].(string)
	bob, _ := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)
	ctx := context.Background()

	bobWS.Write(ctx, websocket.MessageText, []byte(`{"type":"presence_sub","user_ids":["`+adminID+`"]}`))
	if e := next(t, bobWS); e["type"] != "presence_list" || e["statuses"].(map[string]any)[adminID] != "online" {
		t.Fatalf("list: %v", e)
	}
	adminWS.Write(ctx, websocket.MessageText, []byte(`{"type":"activity","idle_s":0,"locked":true}`))
	if e := next(t, bobWS); e["type"] != "presence" || e["user_id"] != adminID || e["status"] != "away" {
		t.Fatalf("locked: %v", e)
	}
	adminWS.Close(websocket.StatusNormalClosure, "")
	if e := next(t, bobWS); e["status"] != "offline" {
		t.Fatalf("closed: %v", e)
	}

	// <!here> mentions bob, who is online, not carol, who has no socket
	send(t, srv, admin, general, "<!here> standup")
	next(t, bobWS)
	if m := channels(t, srv, bob)["general"]["mention_count"]; m != 1.0 {
		t.Fatalf("bob mentions: %v", m)
	}
	if m := channels(t, srv, carol)["general"]["mention_count"]; m != 0.0 {
		t.Fatalf("carol mentions: %v", m)
	}
}

func TestWebSocketControlPingAndRepeatedPresenceSubscriptions(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	_, me := call(t, srv, "GET", "/api/me", admin, nil)
	adminID := me["id"].(string)
	c := dial(t, srv, admin)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	want := []struct {
		ids      []string
		statuses map[string]string
	}{
		{[]string{}, map[string]string{}},
		{[]string{}, map[string]string{}},
		{[]string{adminID}, map[string]string{adminID: "online"}},
		{[]string{adminID}, map[string]string{adminID: "online"}},
	}
	for _, tc := range want {
		sendFrame(t, c, map[string]any{"type": "presence_sub", "user_ids": tc.ids})
		e := next(t, c)
		statuses, ok := e["statuses"].(map[string]any)
		if e["type"] != "presence_list" || !ok || len(statuses) != len(tc.statuses) {
			t.Fatalf("subscription %v: %v", tc.ids, e)
		}
		for id, status := range tc.statuses {
			if statuses[id] != status {
				t.Fatalf("subscription %v: %v", tc.ids, e)
			}
		}
	}

	// Ping awaits the matching control pong while a reader processes it.
	c.CloseRead(ctx)
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("control pong: %v", err)
	}
}

func TestTypingOnlyToViewers(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	carol, _ := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	secret := createChannel(t, srv, admin, "secret", "private")
	adminWS, bobWS, carolWS := dial(t, srv, admin), dial(t, srv, bob), dial(t, srv, carol)
	ctx := context.Background()

	bobWS.Write(ctx, websocket.MessageText, []byte(`{"type":"view","channel_id":"`+general+`"}`))
	carolWS.Write(ctx, websocket.MessageText, []byte(`{"type":"view","channel_id":"`+secret+`"}`)) // not a member
	time.Sleep(100 * time.Millisecond)                                                             // let the views land before typing
	adminWS.Write(ctx, websocket.MessageText, []byte(`{"type":"typing","channel_id":"`+general+`"}`))
	adminWS.Write(ctx, websocket.MessageText, []byte(`{"type":"typing","channel_id":"`+secret+`"}`))

	if e := next(t, bobWS); e["type"] != "typing" || e["channel_id"] != general {
		t.Fatalf("bob: %v", e)
	}
	// carol shows another channel and may not see secret: she hears nothing
	quiet, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	if _, b, err := carolWS.Read(quiet); err == nil {
		t.Fatalf("carol got %s", b)
	}
}

// Someone who leaves a channel hears no more typing there, though the app
// still shows it.
func TestNoTypingAfterLeaving(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	adminID := myID(t, srv, admin)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	secret := createChannel(t, srv, admin, "secret", "private")
	if code, _ := call(t, srv, "POST", "/api/channels/"+secret+"/members", admin, map[string]any{"user_id": bobID}); code != 204 {
		t.Fatalf("add bob: %d", code)
	}
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	// frames of a socket run in order: the list answer means the view landed
	sendFrame(t, bobWS, map[string]any{"type": "view", "channel_id": secret})
	sendFrame(t, bobWS, map[string]any{"type": "presence_sub", "user_ids": []string{adminID}})
	waitFor(t, bobWS, "presence_list")
	if code, _ := call(t, srv, "POST", "/api/channels/"+secret+"/leave", bob, nil); code != 204 {
		t.Fatalf("leave: %d", code)
	}

	// the lock comes after the typing on the same socket, so bob hears it after
	sendFrame(t, adminWS, map[string]any{"type": "typing", "channel_id": secret})
	sendFrame(t, adminWS, map[string]any{"type": "activity", "locked": true})
	for {
		e := next(t, bobWS)
		if e["type"] == "typing" {
			t.Fatalf("typing after leaving: %v", e)
		}
		if e["type"] == "presence" {
			break
		}
	}
}

// A socket that sends more frames at once than its burst is closed.
func TestFrameFloodCloses(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	c := dial(t, srv, admin)
	for range 200 {
		// the server may close mid flood; later writes fail, that is fine
		if c.Write(context.Background(), websocket.MessageText, []byte(`{"type":"noop"}`)) != nil {
			break
		}
	}
	if got := closeCode(t, c); got != websocket.StatusPolicyViolation {
		t.Fatalf("closed with %d, want %d", got, websocket.StatusPolicyViolation)
	}
}

func TestNotifyRouting(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, carolID := join(t, srv, admin, "carol@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	_, login := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("bob password"), "device": map[string]string{"platform": "ios", "name": "phone"},
	})
	bobMac, bobPhone := dial(t, srv, bob), dial(t, srv, login["token"].(string))
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	next(t, bobMac)
	next(t, bobPhone) // channel.updated for the new dm

	type job struct {
		count int
		wait  float64 // seconds from now to run_at
	}
	jobOf := func(user, channel string) *job {
		var j job
		err := db.DB().QueryRowContext(t.Context(), `SELECT msg_count, (run_at - unixepoch('subsec') * 1000) / 1000.0
			FROM notify_jobs WHERE user_id = ?1 AND channel_id = ?2 AND root_id = 0`, user, channel).Scan(&j.count, &j.wait)
		if err != nil {
			return nil
		}
		return &j
	}

	// bob is at his mac: only the mac shows it, and the phone waits for escalate_after
	send(t, srv, admin, dm["id"].(string), "hi bob")
	if e := next(t, bobMac); e["type"] != "message.new" || e["notify"] != true {
		t.Fatalf("mac: %v", e)
	}
	if e := next(t, bobPhone); e["notify"] != false {
		t.Fatalf("phone: %v", e)
	}
	if j := jobOf(bobID, dm["id"].(string)); j == nil || j.count != 1 || j.wait < 100 || j.wait > 121 {
		t.Fatalf("bob's job: %+v", j)
	}
	send(t, srv, admin, dm["id"].(string), "again")
	next(t, bobMac)
	next(t, bobPhone)
	if j := jobOf(bobID, dm["id"].(string)); j == nil || j.count != 2 {
		t.Fatalf("second message: %+v", j)
	}

	// carol has no socket: a short debounce. bob is not mentioned in #general: no job
	send(t, srv, admin, general, "<@"+carolID+"> look")
	next(t, bobMac)
	next(t, bobPhone)
	if j := jobOf(carolID, general); j == nil || j.wait > 11 {
		t.Fatalf("carol's job: %+v", j)
	}
	if j := jobOf(bobID, general); j != nil {
		t.Fatalf("bob got a job without a mention: %+v", j)
	}

	// an edit that adds bob notifies bob
	id := send(t, srv, admin, general, "nothing yet")["id"].(string)
	next(t, bobMac)
	next(t, bobPhone)
	call(t, srv, "PATCH", "/api/messages/"+id, admin, map[string]any{"body": "<@" + bobID + "> now"})
	if e := next(t, bobMac); e["type"] != "message.updated" || e["notify"] != true {
		t.Fatalf("edit event: %v", e)
	}
	if j := jobOf(bobID, general); j == nil {
		t.Fatal("no job after the edit")
	}

	// do not disturb: no job at all
	db.DB().ExecContext(t.Context(), "UPDATE users SET dnd_since = ?1, dnd_until = ?2 WHERE id = ?3", time.Now(), time.Now().Add(time.Hour), carolID)
	db.DB().ExecContext(t.Context(), "DELETE FROM notify_jobs")
	send(t, srv, admin, general, "<@"+carolID+"> again")
	if j := jobOf(carolID, general); j != nil {
		t.Fatalf("job while dnd: %+v", j)
	}
}

func TestPushToken(t *testing.T) {
	t.Parallel()
	srv, db := newServer(t)
	admin := setup(t, srv)
	phoneLogin := func() string {
		_, out := call(t, srv, "POST", "/api/login", "", map[string]any{
			"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": map[string]string{"platform": "ios", "name": "iPhone"},
		})
		return out["token"].(string)
	}
	old, fresh := phoneLogin(), phoneLogin() // the app logged in again on the same phone

	for _, token := range []string{old, fresh} {
		if code, _ := call(t, srv, "PUT", "/api/me/push-token", token, map[string]any{"token": "de1ce1"}); code != 204 {
			t.Fatalf("put: %d", code)
		}
	}
	var n int
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM sessions WHERE push_token = 'de1ce1'").Scan(&n)
	if n != 1 {
		t.Fatalf("sessions with the token: %d", n)
	}
	// the phone changes hands: bob logs in on it, ada's session no longer gets its pushes
	join(t, srv, admin, "bob@example.com")
	_, bobPhone := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("bob password"), "device": map[string]string{"platform": "ios", "name": "iPhone"},
	})
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", bobPhone["token"].(string), map[string]any{"token": "de1ce1"}); code != 204 {
		t.Fatalf("bob's put: %d", code)
	}
	var owner string
	db.DB().QueryRowContext(t.Context(), "SELECT u.email FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.push_token = 'de1ce1'").Scan(&owner)
	if owner != "bob@example.com" {
		t.Fatalf("token owner: %q", owner)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", bobPhone["token"].(string), map[string]any{"token": nil}); code != 204 {
		t.Fatalf("clear: %d", code)
	}
	db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM sessions WHERE push_token IS NOT NULL").Scan(&n)
	if n != 0 {
		t.Fatalf("tokens after clear: %d", n)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", admin, map[string]any{"token": "mac"}); code != 400 {
		t.Fatalf("desktop session: %d", code)
	}
	if code, _ := call(t, srv, "PUT", "/api/me/push-token", fresh, map[string]any{"token": " "}); code != 400 {
		t.Fatalf("empty token: %d", code)
	}
}

type recorder chan push.Message

func (r recorder) Send(_ context.Context, m push.Message) error { r <- m; return nil }

func TestReadClearsPush(t *testing.T) {
	t.Parallel()
	pushes := make(recorder, 8)
	srv, db := newServerWith(t, pushes)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	_, login := call(t, srv, "POST", "/api/login", "", map[string]any{
		"email": "bob@example.com", "auth_key": authKey("bob password"), "device": map[string]string{"platform": "ios", "name": "phone"},
	})
	call(t, srv, "PUT", "/api/me/push-token", login["token"].(string), map[string]any{"token": "b0bf0e"})
	_, dm := call(t, srv, "POST", "/api/dms", admin, map[string]any{"user_ids": []string{bobID}})
	dmID := dm["id"].(string)
	_, me := call(t, srv, "GET", "/api/me", bob, nil)
	uid := me["workspace"].(map[string]any)["uid"].(string)
	jobs := func() int {
		var n int
		db.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM notify_jobs WHERE user_id = ?1", bobID).Scan(&n)
		return n
	}

	// a pending job is closed by the read without any push
	send(t, srv, admin, dmID, "one")
	call(t, srv, "POST", "/api/channels/"+dmID+"/read", bob, map[string]any{"seq": 1})
	if jobs() != 0 {
		t.Fatal("pending job left after read")
	}

	// a pushed job: its notification is on the phone, so a clear goes out
	send(t, srv, admin, dmID, "two")
	send(t, srv, admin, dmID, "three")
	db.DB().ExecContext(t.Context(), "UPDATE notify_jobs SET state = 'pushed'")        // as the worker does
	call(t, srv, "POST", "/api/channels/"+dmID+"/read", bob, map[string]any{"seq": 2}) // not all of it yet
	if jobs() != 1 {
		t.Fatal("job closed before its last message was read")
	}
	call(t, srv, "POST", "/api/channels/"+dmID+"/read", bob, map[string]any{"seq": 3})
	select {
	case m := <-pushes:
		if !m.Clear || m.Collapse != "c:"+uid+":"+dmID || m.Data["workspace"] != uid || m.Token != "b0bf0e" || m.Badge != 0 {
			t.Fatalf("clear: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no clear push")
	}
	if jobs() != 0 {
		t.Fatal("pushed job left after read")
	}

	// threads too
	general := channels(t, srv, admin)["general"]["id"].(string)
	root := send(t, srv, bob, general, "plan?")["id"].(string)
	_, reply := call(t, srv, "POST", "/api/channels/"+general+"/messages", admin, map[string]any{"client_id": clientID(), "body": "yes", "parent_id": root})
	db.DB().ExecContext(t.Context(), "UPDATE notify_jobs SET state = 'pushed'")
	call(t, srv, "POST", "/api/threads/"+root+"/read", bob, map[string]any{"message_id": reply["id"]})
	select {
	case m := <-pushes:
		if !m.Clear || m.Collapse != "t:"+uid+":"+root {
			t.Fatalf("thread clear: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no thread clear push")
	}
}

// Logout closes the session's socket with 4001, so the app does not reconnect.
func TestLogoutCloseCode(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	setup(t, srv)
	_, login := call(t, srv, "POST", "/api/login", "", map[string]any{"email": "ada@example.com", "auth_key": authKey("correct horse"), "device": app})
	tok := login["token"].(string)
	c := dial(t, srv, tok)
	if code, _ := call(t, srv, "POST", "/api/logout", tok, nil); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := c.Read(ctx)
	if websocket.CloseStatus(err) != 4001 {
		t.Fatalf("close: %v", err)
	}
}

// Sends at the same time reach a socket in rev order: a sync cursor taken from
// the last event must never skip an earlier change.
func TestEventsInRevOrder(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	unlimited(t, srv, admin)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	ws := dial(t, srv, bob)
	const n = 60
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			token := admin
			if i%2 == 0 {
				token = bob
			}
			call(t, srv, "POST", "/api/channels/"+general+"/messages", token, map[string]any{"client_id": clientID(), "body": "hi"})
		})
	}
	wg.Wait()
	last := 0.0
	for range n {
		e := next(t, ws)
		rev, _ := e["rev"].(float64)
		if e["type"] != "message.new" || rev <= last {
			t.Fatalf("event after rev %v: %v", last, e)
		}
		last = rev
	}
}

// closeCode reads until the server closes the socket and returns its close
// code; events sent before the close are skipped. A socket that stays open fails.
func closeCode(t *testing.T, c *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if ctx.Err() != nil {
				t.Fatal("the socket is still open")
			}
			return websocket.CloseStatus(err)
		}
	}
}

// A reset is for a lost or stolen password: every socket the account had open
// closes with 4001, so whoever holds an old device hears nothing more.
func TestResetClosesSockets(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	phone := logIn(t, srv, "bob@example.com", "bob password")
	adminWS := dial(t, srv, admin)
	old := []*websocket.Conn{dial(t, srv, bob), dial(t, srv, phone)}

	code, out := call(t, srv, "POST", "/api/reset/"+resetLink(t, srv, admin, bobID), "", map[string]any{
		"auth_key": authKey("new password"), "salt": testSalt, "key": testKey, "device": app})
	if code != 200 {
		t.Fatalf("reset: %d %v", code, out)
	}
	for i, c := range old {
		if got := closeCode(t, c); got != 4001 {
			t.Errorf("socket %d closed with %d, want 4001", i, got)
		}
	}
	// nobody else is cut off: the admin hears of bob's new key
	if e := waitFor(t, adminWS, "user.updated"); e["user"].(map[string]any)["id"] != bobID {
		t.Fatalf("admin's event: %v", e)
	}
	// and the session the reset made connects
	dial(t, srv, out["token"].(string))
}

// A new password ends the other devices: their sockets close with 4001, the
// one that changed it stays connected.
func TestPasswordChangeClosesOtherSockets(t *testing.T) {
	t.Parallel()
	srv, _ := newServer(t)
	admin := setup(t, srv)
	other := logIn(t, srv, "ada@example.com", "correct horse")
	mine, theirs := dial(t, srv, admin), dial(t, srv, other)
	_, keys := call(t, srv, "POST", "/api/me/keys", admin, map[string]any{"auth_key": authKey("correct horse")})
	kid := keys["keys"].([]any)[0].(map[string]any)["kid"].(string)

	if code, out := call(t, srv, "POST", "/api/me/password", admin, map[string]any{
		"old_auth_key": authKey("correct horse"), "auth_key": authKey("new horse"), "salt": b64(16),
		"locked": map[string]any{kid: b64(100)}}); code != 204 {
		t.Fatalf("change: %d %v", code, out)
	}
	if got := closeCode(t, theirs); got != 4001 {
		t.Fatalf("the other device's socket closed with %d, want 4001", got)
	}
	general := channels(t, srv, admin)["general"]["id"].(string)
	sent := send(t, srv, admin, general, "still here")
	if e := waitFor(t, mine, "message.new"); e["message"].(map[string]any)["id"] != sent["id"] {
		t.Fatalf("my own socket: %v", e)
	}
}
