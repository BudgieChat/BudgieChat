package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/coder/websocket"

	callsrv "github.com/budgiechat/budgiechat/internal/call"
	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/push"
)

func withCalls(t *testing.T) func(*realtime.Hub, *sqlite.Store) *callsrv.Manager {
	return func(hub *realtime.Hub, db *sqlite.Store) *callsrv.Manager {
		m, err := callsrv.New(callsrv.Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", Loopback: true}, callsrv.Deps{
			Hub: hub,
			Access: func(ctx context.Context, ws, channel, user int64, write bool) (bool, error) {
				return hub.Access(ctx, ws, channel, user, write)
			},
			Members: db.Channels().MemberIDs,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Close)
		return m
	}
}

func sendFrame(t *testing.T, c *websocket.Conn, frame map[string]any) {
	t.Helper()
	b, _ := json.Marshal(frame)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

// waitFor reads events until one of this type comes.
func waitFor(t *testing.T, c *websocket.Conn, typ string) map[string]any {
	t.Helper()
	for {
		if e := next(t, c); e["type"] == typ {
			return e
		}
	}
}

func TestCallOverTheSocket(t *testing.T) {
	srv, _ := startCalls(t, push.Log{}, nil, withCalls(t))
	admin := setup(t, srv)
	bob, bobID := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	adminWS, bobWS := dial(t, srv, admin), dial(t, srv, bob)

	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "first"})
	offer := waitFor(t, adminWS, "call.offer")
	if offer["ref"] != "first" || offer["channel_id"] != general || offer["sdp"] == "" {
		t.Fatalf("offer: %v", offer)
	}

	// someone who is not in the call hears of it and can see it
	u := waitFor(t, bobWS, "call.updated")
	if u["channel_id"] != general || len(u["users"].([]any)) != 1 {
		t.Fatalf("update: %v", u)
	}
	code, list := call(t, srv, "GET", "/api/calls", bob, nil)
	if code != 200 || list["enabled"] != true || len(list["calls"].([]any)) != 1 {
		t.Fatalf("list: %d %v", code, list)
	}

	sendFrame(t, adminWS, map[string]any{"type": "call_share", "session": offer["session"], "on": true})
	if u = waitFor(t, bobWS, "call.updated"); u["sharer"] == "" || u["sharer"] == nil {
		t.Fatalf("share: %v", u)
	}

	// a member removed from the channel is out of its call
	sendFrame(t, bobWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "bob"})
	waitFor(t, bobWS, "call.offer")
	if code, _ := call(t, srv, "DELETE", "/api/channels/"+general+"/members/"+bobID, admin, nil); code >= 300 {
		t.Fatalf("remove: %d", code)
	}
	if e := waitFor(t, bobWS, "call.ended"); e["reason"] != "removed" {
		t.Fatalf("ended: %v", e)
	}

	// and cannot come back
	time.Sleep(1100 * time.Millisecond)
	sendFrame(t, bobWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "again"})
	if e := waitFor(t, bobWS, "call.error"); e["code"] != "forbidden" || e["ref"] != "again" {
		t.Fatalf("join as a stranger: %v", e)
	}

	// a closed socket has a grace; here the admin says it is over
	sendFrame(t, adminWS, map[string]any{"type": "call_leave", "session": offer["session"]})
	for {
		if u = waitFor(t, adminWS, "call.updated"); len(u["users"].([]any)) == 0 {
			break
		}
	}
	if _, list = call(t, srv, "GET", "/api/calls", admin, nil); len(list["calls"].([]any)) != 0 {
		t.Fatalf("after the call: %v", list)
	}
}

// the list holds the calls whose changes reach you: not those of a public channel
// you only could read
func TestCallsListIsWhatYouHearAbout(t *testing.T) {
	srv, _ := startCalls(t, push.Log{}, nil, withCalls(t))
	admin := setup(t, srv)
	bob, _ := join(t, srv, admin, "bob@example.com")
	general := channels(t, srv, admin)["general"]["id"].(string)
	adminWS := dial(t, srv, admin)
	sendFrame(t, adminWS, map[string]any{"type": "call_join", "channel_id": general, "ref": "x"})
	waitFor(t, adminWS, "call.offer")
	if code, _ := call(t, srv, "POST", "/api/channels/"+general+"/leave", bob, nil); code != 204 {
		t.Fatalf("leave: %d", code)
	}
	if _, list := call(t, srv, "GET", "/api/calls", bob, nil); len(list["calls"].([]any)) != 0 {
		t.Fatalf("list of someone out of the channel: %v", list)
	}
}

func TestCallsOff(t *testing.T) {
	srv, _ := newServer(t)
	admin := setup(t, srv)
	general := channels(t, srv, admin)["general"]["id"].(string)
	code, list := call(t, srv, "GET", "/api/calls", admin, nil)
	if code != 200 || list["enabled"] != false || len(list["calls"].([]any)) != 0 {
		t.Fatalf("list: %d %v", code, list)
	}
	// the socket stays open and nothing comes back
	ws := dial(t, srv, admin)
	sendFrame(t, ws, map[string]any{"type": "call_join", "channel_id": general, "ref": "x"})
	sendFrame(t, ws, map[string]any{"type": "typing", "channel_id": general})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, b, err := ws.Read(ctx); err == nil {
		t.Fatalf("an answer: %s", b)
	}
}

func TestCallsNeedALogin(t *testing.T) {
	srv, _ := startCalls(t, push.Log{}, nil, withCalls(t))
	if code, _ := call(t, srv, "GET", "/api/calls", "", nil); code != 401 {
		t.Fatalf("no token: %d", code)
	}
}
