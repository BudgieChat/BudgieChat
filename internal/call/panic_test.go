package call

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/budgiechat/budgiechat/internal/realtime"
	"github.com/pion/webrtc/v4"
)

func isLocked(m *Manager) bool {
	if m.mu.TryLock() {
		m.mu.Unlock()
		return false
	}
	return true
}

// panicEnv is newEnv with a cleanup that frees a lock a panic kept and drops the bad rooms,
// so a failing test fails instead of hanging in Close.
func panicEnv(t *testing.T) *env {
	e := newEnv(t)
	t.Cleanup(func() {
		got := false
		for range 100 {
			if got = e.m.mu.TryLock(); got {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !got {
			e.m.mu.Unlock() // stuck for a second: a panic kept it
			e.m.mu.Lock()
		}
		delete(e.m.rooms, 5)
		e.m.mu.Unlock()
	})
	return e
}

// mustLock takes the lock or fails the test after a moment.
func mustLock(t *testing.T, m *Manager, what string) {
	t.Helper()
	for range 200 {
		if m.mu.TryLock() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s: the manager lock is stuck (a panic kept it)", what)
}

// mustBeFree fails the test when the lock stays held.
func mustBeFree(t *testing.T, m *Manager, what string) {
	t.Helper()
	mustLock(t, m, what)
	m.mu.Unlock()
}

// a panic under the lock frees it, and the effects run outside of it.
func TestWithPeerPanicFreesTheLock(t *testing.T) {
	e := panicEnv(t)
	sock := realtime.Socket{WS: 1, User: 7, ID: 9}
	e.m.mu.Lock()
	e.m.byUser[7] = &peer{m: e.m, user: 7, sock: 9, session: "s"}
	e.m.mu.Unlock()

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		e.m.withPeer(sock, "s", func(p *peer, fx *effects) { panic("boom") })
	}()
	mustBeFree(t, e.m, "withPeer")
	// fx runs without the lock
	var ranUnlocked atomic.Bool
	e.m.withPeer(sock, "s", func(p *peer, fx *effects) {
		*fx = append(*fx, func() { ranUnlocked.Store(!isLocked(e.m)) })
	})
	if !ranUnlocked.Load() {
		t.Fatal("effects ran under the lock (or not at all)")
	}
	// the wrong session or socket does not call f
	called := false
	e.m.withPeer(sock, "other", func(*peer, *effects) { called = true })
	e.m.withPeer(realtime.Socket{User: 7, ID: 1}, "s", func(*peer, *effects) { called = true })
	if called {
		t.Fatal("f ran for a peer that is not current")
	}
	// the manager still takes new joins
	e.m.mu.Lock()
	delete(e.m.byUser, 7)
	e.m.mu.Unlock()
	c := e.join(8, 1)
	c.waitConnected()
}

// List frees the lock when something under it panics.
func TestListPanicFreesTheLock(t *testing.T) {
	e := panicEnv(t)
	e.m.mu.Lock()
	e.m.rooms[5] = nil // room.update() on nil panics
	e.m.mu.Unlock()
	req := httptest.NewRequest("GET", "/api/calls", nil)
	func() {
		defer func() { recover() }()
		e.m.List(httptest.NewRecorder(), req)
	}()
	mustBeFree(t, e.m, "List")
	e.m.mu.Lock()
	delete(e.m.rooms, 5)
	e.m.mu.Unlock()
}

// one bad tick is logged and the loop goes on; the lock is free for the next one.
func TestTickLoopSurvivesAPanic(t *testing.T) {
	e := panicEnv(t)
	e.m.mu.Lock()
	e.m.rooms[5] = nil // tickRoomLocked(nil) panics
	e.m.joinAt[42] = time.Now().Add(-time.Hour)
	e.m.mu.Unlock()
	time.Sleep(3 * tickEvery) // several bad ticks
	mustLock(t, e.m, "tick")
	delete(e.m.rooms, 5)
	e.m.joinAt[43] = time.Now().Add(-time.Hour)
	e.m.mu.Unlock()
	// the loop is alive and the lock was never kept: a clean tick removes the old join gaps
	eventually(t, "a tick runs after the panics", func() bool {
		if !e.m.mu.TryLock() {
			return false
		}
		defer e.m.mu.Unlock()
		_, a := e.m.joinAt[42]
		_, b := e.m.joinAt[43]
		return !a && !b
	})
}

type countHub struct {
	n atomic.Int32
}

func (h *countHub) ToSocket(int64, uint64, any) {}
func (h *countHub) ToUsers([]int64, any)        { h.n.Add(1) }

// same for the notify loop.
func TestNotifyLoopSurvivesAPanic(t *testing.T) {
	hub := &countHub{}
	var boom atomic.Bool
	boom.Store(true)
	m, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", Loopback: true}, Deps{
		Hub: hub,
		Members: func(context.Context, int64) ([]int64, error) {
			if boom.Load() {
				panic("members blew up")
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	m.mu.Lock()
	m.pending[1] = update{ChannelID: 1}
	m.mu.Unlock()
	time.Sleep(3 * notifyEvery) // flushed and panicked, more than once is fine
	boom.Store(false)
	m.mu.Lock()
	m.pending[2] = update{ChannelID: 2}
	m.mu.Unlock()
	eventually(t, "the loop flushes after a panic", func() bool { return hub.n.Load() >= 1 })
}

// a call over TCP only (UDP closed for the client) connects.
func TestTCPOnlyClientConnects(t *testing.T) {
	e := newEnv(t)
	e.ready(21)
	s := e.socket(21)
	session, offer := e.offer(s, 1)
	se := webrtc.SettingEngine{}
	se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
	se.SetIncludeLoopbackCandidate(true)
	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		t.Fatal(err)
	}
	pc, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		t.Fatal(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	e.frame(s, "call_answer", map[string]any{"session": session, "sdp": pc.LocalDescription().SDP})
	eventually(t, "tcp only client is connected", func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		p := e.m.byUser[21]
		return p != nil && p.connected
	})
}
