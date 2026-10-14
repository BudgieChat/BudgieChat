package realtime

import (
	"context"
	"testing"
	"time"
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
