package call

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pion/stun/v4"
)

// fakeConn is a connection from a made up address.
type fakeConn struct {
	net.Conn
	addr   net.Addr
	closed int
	mu     sync.Mutex
}

func (c *fakeConn) RemoteAddr() net.Addr { return c.addr }
func (c *fakeConn) Close() error {
	c.mu.Lock()
	c.closed++
	c.mu.Unlock()
	return nil
}
func (c *fakeConn) closes() int { c.mu.Lock(); defer c.mu.Unlock(); return c.closed }

// fakeListener hands out the connections it is given, then an error.
type fakeListener struct {
	ch chan any
}

func (l *fakeListener) Accept() (net.Conn, error) {
	v, ok := <-l.ch
	if !ok {
		return nil, net.ErrClosed
	}
	if err, ok := v.(error); ok {
		return nil, err
	}
	return v.(net.Conn), nil
}
func (l *fakeListener) Close() error   { return nil }
func (l *fakeListener) Addr() net.Addr { return &net.TCPAddr{} }

func tcpFrom(ip string) *fakeConn {
	return &fakeConn{addr: &net.TCPAddr{IP: net.ParseIP(ip), Port: 40000}}
}

// how remote addresses are grouped.
func TestSourceKey(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		same bool
	}{
		{"203.0.113.9", "203.0.113.10", false},
		{"203.0.113.9", "203.0.113.9", true},
		{"203.0.113.9", "::ffff:203.0.113.9", true},
		{"2001:db8:1:2::1", "2001:db8:1:2:ffff:ffff:ffff:ffff", true},
		{"2001:db8:1:2::1", "2001:db8:1:3::1", false},
		{"2001:db8:1:2::1", "2001:db8:2:2::1", false},
		{"::1", "127.0.0.1", false},
	} {
		ka := sourceKey(&net.TCPAddr{IP: net.ParseIP(tt.a)})
		kb := sourceKey(&net.TCPAddr{IP: net.ParseIP(tt.b)})
		if (ka == kb) != tt.same {
			t.Errorf("%s vs %s: %q %q, same=%v", tt.a, tt.b, ka, kb, tt.same)
		}
	}
	if sourceKey(&net.UnixAddr{Name: "x", Net: "unix"}) == "" {
		t.Error("non tcp address")
	}
}

// the per source cap and its counter.
func TestPerSourceLimit(t *testing.T) {
	fl := &fakeListener{ch: make(chan any, 5000)}
	l := perSource(fl, 3).(*sourceLimit)
	acceptOn := func(l *sourceLimit) net.Conn {
		t.Helper()
		type res struct {
			c   net.Conn
			err error
		}
		ch := make(chan res, 1)
		go func() { c, err := l.Accept(); ch <- res{c, err} }()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.c
		case <-time.After(2 * time.Second):
			t.Fatal("Accept blocked: a connection that should be served was dropped or a slot was not freed")
			return nil
		}
	}
	accept := func() net.Conn { t.Helper(); return acceptOn(l) }
	// five from one host: three come through, two are closed unseen
	var mine []*fakeConn
	for range 5 {
		c := tcpFrom("203.0.113.9")
		mine = append(mine, c)
		fl.ch <- c
	}
	other := tcpFrom("203.0.113.10")
	fl.ch <- other
	var got []net.Conn
	for range 4 { // 3 + the other host
		got = append(got, accept())
	}
	for i, c := range mine {
		if want := map[bool]int{true: 0, false: 1}[i < 3]; c.closes() != want {
			t.Errorf("conn %d closed %d times, want %d", i, c.closes(), want)
		}
	}
	if got[3].(*sourceConn).Conn != net.Conn(other) {
		t.Error("the other host was not served")
	}
	// the mapped form and the plain form are one host
	m := tcpFrom("::ffff:203.0.113.9")
	fl.ch <- m
	fl.ch <- tcpFrom("198.51.100.1")
	next := accept() // m is dropped, the next one is returned
	if m.closes() != 1 || next.(*sourceConn).key != "198.51.100.1" {
		t.Errorf("mapped closes=%d next=%v", m.closes(), next.(*sourceConn).key)
	}
	// closing frees a slot, twice is one slot
	got[0].Close()
	got[0].Close()
	fl.ch <- tcpFrom("203.0.113.9")
	fl.ch <- tcpFrom("203.0.113.9")
	again := accept()
	if again.(*sourceConn).key != "203.0.113.9" {
		t.Fatalf("slot not freed: %v", again)
	}
	extra := tcpFrom("203.0.113.9")
	fl.ch <- extra
	fl.ch <- tcpFrom("198.51.100.77")
	accept().Close()
	if extra.closes() != 1 {
		t.Errorf("double close freed two slots (or none): extra closed %d", extra.closes())
	}
	// an accept error leaves the counters alone
	fl.ch <- fmt.Errorf("accept: boom")
	if _, err := l.Accept(); err == nil {
		t.Fatal("error swallowed")
	}
	// open and close 1000 and nothing is left
	for _, c := range append(got, next, again) {
		c.Close()
	}
	l2 := perSource(fl, 3).(*sourceLimit)
	for i := range 1000 {
		fl.ch <- tcpFrom(fmt.Sprintf("10.0.%d.%d", i/250, i%250))
		acceptOn(l2).Close()
	}
	fl.ch <- tcpFrom("192.0.2.1")
	fl.ch <- tcpFrom("192.0.2.1")
	fl.ch <- tcpFrom("192.0.2.1")
	fl.ch <- tcpFrom("192.0.2.1")
	fl.ch <- tcpFrom("192.0.2.2")
	var held []net.Conn
	for range 4 {
		held = append(held, acceptOn(l2))
	}
	for _, c := range held {
		c.Close()
	}
	l2.mu.Lock()
	n := len(l2.open)
	l2.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d counters left", n)
	}
	l.mu.Lock()
	n = len(l.open)
	l.mu.Unlock()
	if n != 0 {
		t.Errorf("first listener has %d counters left: %v", n, l.open)
	}
}

func stunBinding(t *testing.T, user string) []byte {
	t.Helper()
	m, err := stun.Build(stun.TransactionID, stun.BindingRequest, stun.NewUsername(user), stun.NewShortTermIntegrity("password"), stun.Fingerprint)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2, 2+len(m.Raw))
	binary.BigEndian.PutUint16(b, uint16(len(m.Raw)))
	return append(b, m.Raw...)
}

// readsEOFWithin says the server closed c within d.
func closedWithin(c net.Conn, d time.Duration) (time.Duration, bool) {
	start := time.Now()
	c.SetReadDeadline(start.Add(d))
	_, err := io.Copy(io.Discard, c)
	return time.Since(start), err == nil
}

// a binding for an ufrag no call has does not keep its slot for the pion default (30 s)
// or for the stranger time (5 s).
func TestUnknownUfragIsShort(t *testing.T) {
	m, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", Loopback: true}, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	if unknownUfragTime <= 0 || unknownUfragTime >= time.Second {
		t.Fatalf("unknownUfragTime = %v", unknownUfragTime)
	}
	c, err := net.Dial("tcp", m.tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(stunBinding(t, "nobody:someone")); err != nil {
		t.Fatal(err)
	}
	if d, ok := closedWithin(c, 2500*time.Millisecond); !ok {
		t.Fatalf("still open after %v", d)
	}
}

// a host that fills its slots does not stop another host's connections from being read.
func TestOneHostCannotFillThePool(t *testing.T) {
	m, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: "[::]:0", Loopback: true}, Deps{})
	if err != nil {
		t.Skipf("no dual stack listener: %v", err)
	}
	t.Cleanup(m.Close)
	_, port, _ := net.SplitHostPort(m.tcp.Addr().String())
	var hogs []net.Conn
	t.Cleanup(func() {
		for _, c := range hogs {
			c.Close()
		}
	})
	for range maxTCPConns + 80 {
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		hogs = append(hogs, c)
	}
	// the cap closes the extras: most of the hog's connections are shut by the server
	time.Sleep(300 * time.Millisecond)
	open := 0
	for _, c := range hogs {
		c.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); err != nil && !isTimeout(err) {
			continue // closed by the server
		}
		open++
	}
	if open > maxTCPPerSource+2 {
		t.Fatalf("one host holds %d connections, cap is %d", open, maxTCPPerSource)
	}
	// another host (::1) is served while the first one is at its cap: its binding is read and answered by closing
	c, err := net.DialTimeout("tcp", net.JoinHostPort("::1", port), 2*time.Second)
	if err != nil {
		t.Skipf("no ::1: %v", err)
	}
	defer c.Close()
	c.Write(stunBinding(t, "nobody:someone"))
	if d, ok := closedWithin(c, 3*time.Second); !ok {
		t.Fatalf("the other host's connection was not served for %v", d)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}
