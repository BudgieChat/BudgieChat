package realtime

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func newHub() *Hub {
	return NewHub(nil, func(int64) time.Duration { return 15 * time.Minute })
}

// fake adds a connection without a socket and reports when it is closed.
// Its device is an unused desktop, so the user is away.
func fake(h *Hub, ws, user, session int64, buffer int) (*conn, context.Context) {
	return fakeDevice(h, ws, user, session, buffer, device{})
}

func fakeDevice(h *Hub, ws, user, session int64, buffer int, d device) (*conn, context.Context) {
	ctx, cancel := context.WithCancel(context.Background())
	cn := &conn{ws: ws, user: user, session: session, send: make(chan []byte, buffer), cancel: cancel, device: d}
	h.add(cn)
	return cn, ctx
}

func TestFanOut(t *testing.T) {
	h := newHub()
	a1, _ := fake(h, 1, 10, 100, 4)
	a2, _ := fake(h, 1, 10, 101, 4) // same user, second device
	b, _ := fake(h, 1, 11, 102, 4)
	other, _ := fake(h, 2, 20, 200, 4) // other workspace

	h.ToUsers([]int64{10}, map[string]string{"type": "x"})
	if len(a1.send) != 1 || len(a2.send) != 1 || len(b.send) != 0 {
		t.Fatalf("to user 10: %d %d %d", len(a1.send), len(a2.send), len(b.send))
	}
	if got := string(<-a1.send); got != `{"type":"x"}` {
		t.Fatalf("event: %s", got)
	}
	h.ToWorkspace(1, map[string]string{"type": "y"})
	if len(a1.send) != 1 || len(b.send) != 1 || len(other.send) != 0 {
		t.Fatalf("to workspace 1: %d %d %d", len(a1.send), len(b.send), len(other.send))
	}
	h.ToUsers([]int64{10}, func() {}) // does not marshal: dropped
	h.ToWorkspace(1, func() {})
	if len(a2.send) != 2 {
		t.Fatalf("bad event was sent: %d", len(a2.send))
	}

	h.remove(b)
	if _, ok := h.users[11]; ok {
		t.Fatal("user 11 still in the hub")
	}
}

func TestSlowClientIsClosed(t *testing.T) {
	h := newHub()
	_, closed := fake(h, 1, 10, 100, 1)
	h.ToUsers([]int64{10}, 1)
	if closed.Err() != nil {
		t.Fatal("closed with room in the buffer")
	}
	h.ToUsers([]int64{10}, 2)
	if closed.Err() == nil {
		t.Fatal("a full buffer did not close the connection")
	}
}

func TestKick(t *testing.T) {
	h := newHub()
	_, phone := fake(h, 1, 10, 100, 1)
	_, mac := fake(h, 1, 10, 101, 1)
	_, web := fake(h, 1, 10, 102, 1)
	_, bob := fake(h, 1, 11, 103, 1)

	h.KickSession(10, 100)
	if phone.Err() == nil || mac.Err() != nil {
		t.Fatal("KickSession closed the wrong session")
	}
	h.Kick(10, 101) // password reset from the mac
	if mac.Err() != nil || web.Err() == nil || bob.Err() != nil {
		t.Fatal("Kick closed the wrong sessions")
	}
	h.CloseAll()
	if mac.Err() == nil || bob.Err() == nil {
		t.Fatal("CloseAll left a connection")
	}
}

func TestPublishNotifiesOneSocket(t *testing.T) {
	h := newHub()
	mac, _ := fake(h, 1, 10, 100, 4)
	phone, _ := fake(h, 1, 10, 101, 4)
	bob, _ := fake(h, 1, 11, 200, 4)

	h.Publish([]int64{10, 11}, map[string]any{"type": "message.new"}, map[int64]int64{10: 101})
	for name, tt := range map[string]struct {
		cn   *conn
		want string
	}{
		"mac":   {mac, `{"notify":false,"type":"message.new"}`},
		"phone": {phone, `{"notify":true,"type":"message.new"}`},
		"bob":   {bob, `{"notify":false,"type":"message.new"}`},
	} {
		if got := string(<-tt.cn.send); got != tt.want {
			t.Errorf("%s: %s", name, got)
		}
	}
	h.Publish([]int64{10}, map[string]any{"bad": func() {}}, nil)
	if len(mac.send) != 0 {
		t.Fatal("bad event was sent")
	}
}

func TestDevices(t *testing.T) {
	h := newHub()
	fakeDevice(h, 1, 10, 100, 1, device{act: activity{IdleS: 30, Locked: true, at: time.Now().Add(-time.Minute)}})
	fakeDevice(h, 1, 10, 101, 1, device{mobile: true, act: activity{Foreground: true, at: time.Now()}})
	got := map[int64]DeviceState{}
	for _, d := range h.Devices(10) {
		got[d.Session] = d
	}
	mac, phone := got[100], got[101]
	if len(got) != 2 || !mac.Locked || mac.Mobile || mac.Idle < 90*time.Second || mac.Idle > 95*time.Second || !phone.Mobile || !phone.Foreground {
		t.Fatalf("devices: %+v", got)
	}
	if len(h.Devices(99)) != 0 {
		t.Fatal("devices of a user without sockets")
	}
}

func TestSessionCap(t *testing.T) {
	h := newHub()
	_, first := fake(h, 1, 10, 100, 1)
	_, other := fake(h, 1, 10, 101, 1) // another session of the same user
	for range maxPerSession - 1 {
		fake(h, 1, 10, 100, 1)
	}
	if first.Err() != nil {
		t.Fatal("closed below the cap")
	}
	fake(h, 1, 10, 100, 1)
	if first.Err() == nil || other.Err() != nil {
		t.Fatalf("over the cap: first closed %v, other session closed %v", first.Err() != nil, other.Err() != nil)
	}
	// fakes never run remove: the cap holds by itself
	for range 10 {
		fake(h, 1, 10, 100, 1)
	}
	if n := len(h.users[10]); n != maxPerSession+1 {
		t.Fatalf("sockets of user 10: %d", n)
	}
}

func TestFrameBucket(t *testing.T) {
	var b bucket
	now := time.Now()
	for i := range frameBurst {
		if !b.take(now) {
			t.Fatalf("frame %d of the burst refused", i)
		}
	}
	if b.take(now) {
		t.Fatal("frame over the burst taken")
	}
	// a second later frameRate more fit
	now = now.Add(time.Second)
	for i := range frameRate {
		if !b.take(now) {
			t.Fatalf("frame %d after a second refused", i)
		}
	}
	if b.take(now) {
		t.Fatal("frame over the rate taken")
	}
}

// Each way the server ends a socket says why, so clients know whether to come back.
func TestCloseCodes(t *testing.T) {
	h := newHub()
	slow, _ := fake(h, 1, 10, 100, 0)
	kicked, _ := fake(h, 1, 11, 200, 1)
	stopped, _ := fake(h, 1, 12, 300, 1)
	h.ToUsers([]int64{10}, 1)
	h.Kick(11, 0)
	h.Kick(10, 0) // a later reason does not replace the first
	h.CloseAll()
	for name, tt := range map[string]struct {
		cn   *conn
		want websocket.StatusCode
	}{"slow": {slow, closeBehind}, "kicked": {kicked, closeEnded}, "stopped": {stopped, websocket.StatusGoingAway}} {
		if code, _ := tt.cn.closedWith(); code != tt.want {
			t.Errorf("%s: %d", name, code)
		}
	}
}

// A frame read after the socket left the hub does not put it back in a list;
// leaving a channel drops what the user's sockets show of it.
func TestLateFramesAndLeaving(t *testing.T) {
	ctx := context.Background()
	h := newHub()
	h.Access = func(context.Context, int64, int64, int64, bool) (bool, error) { return true, nil }
	gone, _ := fake(h, 1, 10, 100, 4)
	h.remove(gone)
	h.handle(ctx, gone, []byte(`{"type":"view","channel_id":"5"}`))
	h.handle(ctx, gone, []byte(`{"type":"presence_sub","user_ids":["11"]}`))
	if len(h.views) != 0 || len(h.watchers) != 0 {
		t.Fatalf("closed socket came back: views %v, watchers %v", h.views, h.watchers)
	}

	phone, _ := fake(h, 1, 10, 101, 4)
	other, _ := fake(h, 1, 11, 200, 4)
	h.handle(ctx, phone, []byte(`{"type":"view","channel_id":"5","root_id":"70"}`))
	h.handle(ctx, other, []byte(`{"type":"view","channel_id":"5"}`))
	h.LeftChannel(10, 5)
	if phone.view != (viewKey{}) || len(h.views) != 1 || other.view.channel != 5 {
		t.Fatalf("after leaving: phone %v, views %v", phone.view, h.views)
	}
}

// A user with many sessions still keeps maxPerUser sockets at most.
func TestUserCap(t *testing.T) {
	h := newHub()
	_, first := fake(h, 1, 10, 0, 1)
	for i := 1; i < maxPerUser; i++ {
		fake(h, 1, 10, int64(i), 1) // a session per socket
	}
	if first.Err() != nil {
		t.Fatal("closed below the cap")
	}
	fake(h, 1, 10, maxPerUser, 1)
	if first.Err() == nil || len(h.users[10]) != maxPerUser {
		t.Fatalf("over the cap: first closed %v, sockets %d", first.Err() != nil, len(h.users[10]))
	}
}

type fakeCalls struct {
	frames []string
	gone   []bool
	left   [][2]int64
}

func (f *fakeCalls) Frame(_ context.Context, s Socket, typ string, _ []byte) {
	f.frames = append(f.frames, typ)
}
func (f *fakeCalls) SocketGone(_ Socket, ended bool) { f.gone = append(f.gone, ended) }
func (f *fakeCalls) LeftChannel(user, channel int64) {
	f.left = append(f.left, [2]int64{user, channel})
}

// lockCheck is a Calls that fails the test when the hub holds h.mu while calling it.
type lockCheck struct {
	fakeCalls
	t *testing.T
	h *Hub
}

func (c *lockCheck) SocketGone(s Socket, ended bool) {
	if !c.h.mu.TryLock() {
		c.t.Error("SocketGone runs under h.mu")
	} else {
		c.h.mu.Unlock()
	}
	c.fakeCalls.SocketGone(s, ended)
}

// a kicked socket's call ends at once, not after the close handshake
func TestKickEndsTheCallAtOnce(t *testing.T) {
	h := newHub()
	calls := &lockCheck{t: t, h: h}
	h.Calls = calls
	fake(h, 1, 10, 100, 4)
	fake(h, 1, 10, 101, 4)
	fake(h, 1, 10, 102, 4)
	h.Kick(10, 100)
	if len(calls.gone) != 2 || !calls.gone[0] || !calls.gone[1] {
		t.Fatalf("after Kick: %v", calls.gone)
	}
	h.KickSession(10, 100)
	if len(calls.gone) != 3 || !calls.gone[2] {
		t.Fatalf("after KickSession: %v", calls.gone)
	}
}

func TestHubTellsCalls(t *testing.T) {
	h := newHub()
	calls := &fakeCalls{}
	h.Calls = calls
	a, _ := fake(h, 1, 10, 100, 4)
	b, _ := fake(h, 1, 10, 101, 4)

	h.handle(context.Background(), a, []byte(`{"type":"call_join","channel_id":"7"}`))
	h.handle(context.Background(), a, []byte(`{"type":"unknown"}`))
	if len(calls.frames) != 1 || calls.frames[0] != "call_join" {
		t.Fatalf("frames: %v", calls.frames)
	}

	h.ToSocket(10, a.socket().ID, map[string]string{"type": "x"})
	h.ToSocket(11, a.socket().ID, map[string]string{"type": "wrong user"})
	h.ToSocket(10, a.socket().ID, func() {}) // does not marshal: dropped
	if len(a.send) != 1 || len(b.send) != 0 {
		t.Fatalf("to one socket: %d %d", len(a.send), len(b.send))
	}

	h.LeftChannel(10, 7)
	if len(calls.left) != 1 || calls.left[0] != [2]int64{10, 7} {
		t.Fatalf("left: %v", calls.left)
	}

	h.remove(a)
	b.close(closeEnded, "session ended")
	h.remove(b)
	if len(calls.gone) != 2 || calls.gone[0] || !calls.gone[1] {
		t.Fatalf("gone: %v", calls.gone)
	}
}
