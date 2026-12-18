package call

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
	"github.com/pion/webrtc/v4"

	"github.com/budgiechat/budgiechat/internal/realtime"
)

const within = 10 * time.Second

// fakeHub keeps what the manager sends, per socket and per user.
type fakeHub struct {
	mu      sync.Mutex
	sockets map[uint64][]map[string]any
	users   map[int64][]map[string]any
}

func toMap(event any) map[string]any {
	b, err := json.Marshal(event)
	if err != nil {
		panic(err)
	}
	var m map[string]any
	json.Unmarshal(b, &m)
	return m
}

func (h *fakeHub) ToSocket(user int64, id uint64, event any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sockets[id] = append(h.sockets[id], toMap(event))
}

func (h *fakeHub) ToUsers(users []int64, event any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, u := range users {
		h.users[u] = append(h.users[u], toMap(event))
	}
}

func (h *fakeHub) socketEvents(id uint64, typ string) []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, e := range h.sockets[id] {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

func (h *fakeHub) lastUpdate(user int64) map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	if evs := h.users[user]; len(evs) > 0 {
		return evs[len(evs)-1]
	}
	return nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

type env struct {
	t         *testing.T
	m         *Manager
	hub       *fakeHub
	denied    atomic.Bool
	accessErr atomic.Bool // Access fails as a broken database would
	nextID    atomic.Uint64
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, hub: &fakeHub{sockets: map[uint64][]map[string]any{}, users: map[int64][]map[string]any{}}}
	m, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", Loopback: true}, Deps{
		Hub: e.hub,
		Access: func(ctx context.Context, ws, channel, user int64, write bool) (bool, error) {
			if e.accessErr.Load() {
				return false, errors.New("database is locked")
			}
			return !e.denied.Load() && ws == 1, nil
		},
		Members: func(ctx context.Context, channel int64) ([]int64, error) {
			if channel == 666 {
				return nil, errors.New("no such channel")
			}
			return []int64{1000}, nil // someone who is not in the call
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.m = m
	t.Cleanup(m.Close)
	return e
}

func (e *env) socket(user int64) realtime.Socket {
	return realtime.Socket{WS: 1, User: user, ID: e.nextID.Add(1)}
}

func (e *env) frame(s realtime.Socket, typ string, f map[string]any) {
	b, err := json.Marshal(f)
	if err != nil {
		e.t.Fatal(err)
	}
	e.m.Frame(context.Background(), s, typ, b)
}

// ready lets a user join again now, without the wait between joins.
func (e *env) ready(user int64) {
	e.m.mu.Lock()
	delete(e.m.joinAt, user)
	e.m.mu.Unlock()
}

// offer sends call_join and returns the session and the sdp of the offer.
func (e *env) offer(s realtime.Socket, channel int64) (session, sdp string) {
	e.t.Helper()
	n := len(e.hub.socketEvents(s.ID, "call.offer"))
	e.frame(s, "call_join", map[string]any{"channel_id": strconv.FormatInt(channel, 10), "ref": "r"})
	evs := e.hub.socketEvents(s.ID, "call.offer")
	if len(evs) != n+1 {
		e.t.Fatalf("user %d: %d offers after join, had %d; events: %v", s.User, len(evs), n, e.hub.socketEvents(s.ID, "call.error"))
	}
	last := evs[len(evs)-1]
	return last["session"].(string), last["sdp"].(string)
}

// client is a real WebRTC peer on the other side, the way an app does it.
type client struct {
	e         *env
	s         realtime.Socket
	session   string
	pc        *webrtc.PeerConnection
	mic       *webrtc.TrackLocalStaticRTP
	cam       *webrtc.TrackLocalStaticRTP
	levelID   uint8
	micSender *webrtc.RTPSender
	camSender *webrtc.RTPSender
	seq       uint16
	screenSeq uint16

	mu     sync.Mutex
	voice  map[string][]rtp.Packet // by track id
	screen []rtp.Packet
	plis   atomic.Int32
}

var levelRE = regexp.MustCompile(`a=extmap:(\d+)[^\r\n]*ssrc-audio-level`)

func (e *env) join(user, channel int64) *client {
	e.t.Helper()
	e.ready(user)
	s := e.socket(user)
	session, sdp := e.offer(s, channel)
	return e.answerAs(s, session, sdp)
}

// answerAs builds the client from an offer it got and sends the answer.
func (e *env) answerAs(s realtime.Socket, session, offerSDP string) *client {
	e.t.Helper()
	c := &client{e: e, s: s, session: session, voice: map[string][]rtp.Packet{}}
	me := &webrtc.MediaEngine{}
	if err := me.RegisterDefaultCodecs(); err != nil {
		e.t.Fatal(err)
	}
	if err := me.RegisterHeaderExtension(webrtc.RTPHeaderExtensionCapability{URI: sdp.AudioLevelURI}, webrtc.RTPCodecTypeAudio); err != nil {
		e.t.Fatal(err)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(me))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { pc.Close() })
	c.pc = pc
	c.mic, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, "mic", fmt.Sprint(s.User))
	if err != nil {
		e.t.Fatal(err)
	}
	c.cam, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "screen", fmt.Sprint(s.User))
	if err != nil {
		e.t.Fatal(err)
	}
	if tr, err := pc.AddTransceiverFromTrack(c.mic, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
		e.t.Fatal(err)
	} else {
		c.micSender = tr.Sender()
	}
	if tr, err := pc.AddTransceiverFromTrack(c.cam, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
		e.t.Fatal(err)
	} else {
		c.camSender = tr.Sender()
		go func() {
			for {
				pkts, _, err := c.camSender.ReadRTCP()
				if err != nil {
					return
				}
				if wantsKeyframe(pkts) {
					c.plis.Add(1)
				}
			}
		}()
	}
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, err := track.ReadRTP()
			if err != nil {
				return
			}
			c.mu.Lock()
			if track.Kind() == webrtc.RTPCodecTypeAudio {
				c.voice[track.ID()] = append(c.voice[track.ID()], *pkt)
			} else {
				c.screen = append(c.screen, *pkt)
			}
			c.mu.Unlock()
		}
	})
	if m := levelRE.FindStringSubmatch(offerSDP); m != nil {
		id, _ := strconv.Atoi(m[1])
		c.levelID = uint8(id)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offerSDP}); err != nil {
		e.t.Fatal(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		e.t.Fatal(err)
	}
	e.frame(s, "call_answer", map[string]any{"session": session, "sdp": pc.LocalDescription().SDP})
	return c
}

// peer reads the manager's current peer of a user.
func (e *env) peer(user int64) *peer {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return e.m.byUser[user]
}

func (e *env) roomCount() int {
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	return len(e.m.rooms)
}

// The server's DTLS is done before the client gets the server's last flight: a
// client that closes in between sends no close_notify, and the server only sees
// it go when ICE fails, after the test's timeout. So both sides must be up.
func (c *client) waitConnected() {
	c.e.t.Helper()
	eventually(c.e.t, "connection is up", func() bool {
		if c.pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
			return false
		}
		c.e.m.mu.Lock()
		defer c.e.m.mu.Unlock()
		p := c.e.m.byUser[c.s.User]
		return p != nil && p.session == c.session && p.connected
	})
}

// speak sends n voice packets, each saying which sender they come from in the payload.
func (c *client) speak(n int, level uint8) {
	c.e.t.Helper()
	for range n {
		c.seq++
		pkt := &rtp.Packet{
			Header:  rtp.Header{Version: 2, SequenceNumber: c.seq, Timestamp: uint32(c.seq) * 960, Marker: false},
			Payload: []byte(fmt.Sprintf("from-%d-long-enough", c.s.User)),
		}
		if c.levelID != 0 {
			b, _ := rtp.AudioLevelExtension{Level: level, Voice: level < 90}.Marshal()
			if err := pkt.SetExtension(c.levelID, b); err != nil {
				c.e.t.Fatal(err)
			}
		}
		if err := c.mic.WriteRTP(pkt); err != nil {
			c.e.t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func (c *client) sendScreen(n int) {
	c.e.t.Helper()
	for range n {
		c.screenSeq++
		pkt := &rtp.Packet{
			Header:  rtp.Header{Version: 2, SequenceNumber: c.screenSeq, Timestamp: uint32(c.screenSeq) * 3000, Marker: true},
			Payload: []byte(fmt.Sprintf("screen-from-%d", c.s.User)),
		}
		if err := c.cam.WriteRTP(pkt); err != nil {
			c.e.t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
}

func (c *client) heardFrom(user int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	want := fmt.Sprintf("from-%d-long-enough", user)
	n := 0
	for _, pkts := range c.voice {
		for _, p := range pkts {
			if string(p.Payload) == want {
				n++
			}
		}
	}
	return n
}

func (c *client) screenFrom(user int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	want := fmt.Sprintf("screen-from-%d", user)
	n := 0
	for _, p := range c.screen {
		if string(p.Payload) == want {
			n++
		}
	}
	return n
}

func TestVoiceGoesToOthersAndNotBack(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()

	eventually(t, "b hears a", func() bool {
		a.speak(2, 20)
		return b.heardFrom(1) > 0
	})
	if a.heardFrom(1) != 0 {
		t.Fatal("a heard itself")
	}
	if a.pc.RemoteDescription() == nil || a.pc.ConnectionState() != webrtc.PeerConnectionStateConnected {
		t.Fatal("client is not connected")
	}
	// the extension id of the sender is not passed on
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, pkts := range b.voice {
		for _, p := range pkts {
			if p.Extension {
				t.Fatal("a forwarded packet still has header extensions")
			}
		}
	}
}

// Everyone negotiates exactly once. People joining and leaving send no new offer:
// this is what rules out crossed negotiations and the lost tracks they cause.
func TestPeopleComingAndGoingNeedNoNewOffer(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	b := e.join(2, 7)
	b.waitConnected()

	offers := func(c *client) int { return len(e.hub.socketEvents(c.s.ID, "call.offer")) }
	for i := int64(3); i < 8; i++ {
		c := e.join(i, 7)
		c.waitConnected()
		eventually(t, "b hears the new one, with no negotiation", func() bool {
			c.speak(2, 20)
			return b.heardFrom(i) > 0
		})
		e.frame(c.s, "call_leave", map[string]any{"session": c.session})
	}
	if offers(a) != 1 || offers(b) != 1 {
		t.Fatalf("offers: a %d, b %d", offers(a), offers(b))
	}
	if got := a.pc.SignalingState(); got != webrtc.SignalingStateStable {
		t.Fatalf("a is in %v", got)
	}
}

// Five people talk at once and nobody stops for breath. A quiet listener still
// hears every one of them, and each track stays one unbroken stream for the browser.
func TestEverySpeakerIsHeard(t *testing.T) {
	e := newEnv(t)
	var cs []*client
	for i := int64(1); i <= 6; i++ {
		c := e.join(i, 7)
		c.waitConnected()
		cs = append(cs, c)
	}
	listener := cs[5]
	eventually(t, "the listener hears all five", func() bool {
		for _, c := range cs[:5] {
			c.speak(4, 20)
		}
		for i := int64(1); i <= 5; i++ {
			if listener.heardFrom(i) == 0 {
				return false
			}
		}
		return true
	})
	listener.mu.Lock()
	tracks := len(listener.voice)
	for id, pkts := range listener.voice {
		seqs := map[uint16]bool{}
		for _, p := range pkts {
			if seqs[p.SequenceNumber] {
				t.Errorf("track %s repeats seq %d", id, p.SequenceNumber)
			}
			seqs[p.SequenceNumber] = true
		}
	}
	listener.mu.Unlock()
	if tracks != 5 {
		t.Fatalf("%d voice tracks", tracks)
	}
	if got := listener.heardFrom(6); got != 0 {
		t.Fatalf("heard itself %d times", got)
	}
}

func TestQuietPeopleDoNotPushOutTheSpeaker(t *testing.T) {
	e := newEnv(t)
	var cs []*client
	for i := int64(1); i <= 6; i++ {
		c := e.join(i, 7)
		c.waitConnected()
		cs = append(cs, c)
	}
	eventually(t, "someone is marked as speaking", func() bool {
		cs[0].speak(5, 20)
		return !e.peer(1).spokeAt().IsZero()
	})
	cs[5].speak(5, 120) // background noise from someone else
	if !e.peer(6).spokeAt().IsZero() {
		t.Fatal("noise counted as speech")
	}
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if !slices.Contains(e.m.rooms[7].active, 1) {
		t.Fatalf("speaker not active: %v", e.m.rooms[7].active)
	}
}

func TestMutedIsNotForwarded(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()
	e.frame(a.s, "call_mute", map[string]any{"session": a.session, "muted": true})
	a.speak(30, 20)
	time.Sleep(50 * time.Millisecond)
	if got := b.heardFrom(1); got != 0 {
		t.Fatalf("muted voice came through %d times", got)
	}
	eventually(t, "others are told", func() bool {
		u := e.hub.lastUpdate(1000)
		if u == nil {
			return false
		}
		for _, x := range u["users"].([]any) {
			if x := x.(map[string]any); x["id"] == "1" && x["muted"] == true {
				return true
			}
		}
		return false
	})
	e.frame(a.s, "call_mute", map[string]any{"session": a.session, "muted": false})
	eventually(t, "voice is back", func() bool {
		a.speak(2, 20)
		return b.heardFrom(1) > 0
	})
}

func TestOneScreenAtATime(t *testing.T) {
	e := newEnv(t)
	a, b, c := e.join(1, 7), e.join(2, 7), e.join(3, 7)
	a.waitConnected()
	b.waitConnected()
	c.waitConnected()

	e.frame(a.s, "call_share", map[string]any{"session": a.session, "on": true})
	e.frame(b.s, "call_share", map[string]any{"session": b.session, "on": true})
	refused := e.hub.socketEvents(b.s.ID, "call.error")
	if len(refused) != 1 || refused[0]["code"] != errShare {
		t.Fatalf("second sharer: %v", refused)
	}
	eventually(t, "c sees a's screen", func() bool {
		a.sendScreen(2)
		return c.screenFrom(1) > 0
	})
	if a.screenFrom(1) != 0 {
		t.Fatal("a got its own screen")
	}
	b.sendScreen(5)
	time.Sleep(50 * time.Millisecond)
	if c.screenFrom(2) != 0 {
		t.Fatal("a screen without the seat went out")
	}
	eventually(t, "the sharer is announced", func() bool {
		u := e.hub.lastUpdate(1000)
		return u != nil && u["sharer"] == "1"
	})

	// someone who does not have the seat cannot end it
	e.frame(b.s, "call_share", map[string]any{"session": b.session, "on": false})
	e.m.mu.Lock()
	if e.m.rooms[7].sharer == nil {
		t.Fatal("b ended a's share")
	}
	e.m.mu.Unlock()

	// leaving frees the seat, and the viewers' screen track goes on unbroken
	e.frame(a.s, "call_leave", map[string]any{"session": a.session})
	e.frame(b.s, "call_share", map[string]any{"session": b.session, "on": true})
	eventually(t, "c sees b's screen", func() bool {
		b.sendScreen(2)
		return c.screenFrom(2) > 0
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	seqs := map[uint16]bool{}
	for _, p := range c.screen {
		if seqs[p.SequenceNumber] {
			t.Fatalf("screen track repeats seq %d after the sharer changed", p.SequenceNumber)
		}
		seqs[p.SequenceNumber] = true
	}
}

func TestNewViewerGetsAKeyframeAndRequestsAreSpaced(t *testing.T) {
	e := newEnv(t)
	sharer := e.join(1, 7)
	sharer.waitConnected()
	e.frame(sharer.s, "call_share", map[string]any{"session": sharer.session, "on": true})
	viewer := e.join(2, 7)
	eventually(t, "the server has the screen track", func() bool {
		sharer.sendScreen(1)
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.byUser[1].screenTrack.Load() != nil
	})
	viewer.waitConnected()
	eventually(t, "the sharer is asked for a keyframe", func() bool { return sharer.plis.Load() > 0 })

	// many requests in one go make one more, a gap later, not many
	before := sharer.plis.Load()
	var ssrc uint32
	for _, tr := range viewer.pc.GetTransceivers() {
		if tr.Mid() == "5" { // the screen
			ssrc = uint32(tr.Receiver().Track().SSRC())
		}
	}
	for range 20 {
		if err := viewer.pc.WriteRTCP([]rtcp.Packet{&rtcp.PictureLossIndication{MediaSSRC: ssrc}}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "a spaced request arrives", func() bool { return sharer.plis.Load() > before })
	time.Sleep(200 * time.Millisecond)
	if got := sharer.plis.Load() - before; got > 2 {
		t.Fatalf("%d keyframe requests for one burst", got)
	}
}

func TestStaleAnswerCannotTouchANewerConnection(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	oldSession, oldSDP := e.offer(s, 7)
	e.ready(1)
	session, sdp := e.offer(s, 7) // joined twice, as after a quick reconnect
	if oldSession == session {
		t.Fatal("same session twice")
	}
	if ended := e.hub.socketEvents(s.ID, "call.ended"); len(ended) != 1 || ended[0]["session"] != oldSession || ended[0]["reason"] != endReplaced {
		t.Fatalf("old session: %v", ended)
	}
	// the answer for the old offer arrives late: dropped, the new one still works
	e.frame(s, "call_answer", map[string]any{"session": oldSession, "sdp": oldSDP})
	e.m.mu.Lock()
	used := e.m.byUser[1].answered
	e.m.mu.Unlock()
	if used {
		t.Fatal("old answer used")
	}
	c := e.answerAs(s, session, sdp)
	c.waitConnected()

	// a second answer for the same session is dropped too; one offer, one answer
	e.frame(s, "call_answer", map[string]any{"session": session, "sdp": "garbage"})
	if e.peer(1) == nil || c.pc.ConnectionState() == webrtc.PeerConnectionStateFailed {
		t.Fatal("second answer hurt the connection")
	}
}

func TestFramesFromAnotherSocketAreDropped(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	other := e.socket(1)
	e.frame(other, "call_leave", map[string]any{"session": a.session})
	e.frame(other, "call_mute", map[string]any{"session": a.session, "muted": true})
	stranger := realtime.Socket{WS: 1, User: 2, ID: a.s.ID}
	e.frame(stranger, "call_leave", map[string]any{"session": a.session})
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	p := e.m.byUser[1]
	if p == nil || p.muted {
		t.Fatalf("another socket changed the call: %+v", p)
	}
}

func TestBadAnswerEndsThatConnectionOnly(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	s := e.socket(2)
	session, _ := e.offer(s, 7)
	e.frame(s, "call_answer", map[string]any{"session": session, "sdp": "this is not sdp"})
	ended := e.hub.socketEvents(s.ID, "call.ended")
	if len(ended) != 1 || ended[0]["reason"] != endFailed {
		t.Fatalf("ended: %v", ended)
	}
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	if e.m.byUser[2] != nil || e.m.byUser[1] == nil {
		t.Fatal("wrong peers left")
	}
}

// These answers are valid SDP that crash Pion in a goroutine nobody can recover,
// so they must never reach it. If this test dies, one member can kill the server.
func TestAnswersThatWouldCrashPionAreRefused(t *testing.T) {
	cases := map[string]func(string) string{
		"two ssrcs in a section": func(a string) string {
			return strings.Replace(a, "a=mid:0\r\n", "a=mid:0\r\na=ssrc:12345 cname:x\r\na=ssrc:67890 msid:other track\r\n", 1)
		},
		"a section left out": func(a string) string {
			i := strings.Index(a, "m=video")
			j := strings.Index(a[i:], "m=audio")
			return a[:i] + a[i+j:]
		},
		"the media line gone": func(a string) string { return strings.Replace(a, "m=video 9", "x=video 9", 1) },
		"sections swapped":    func(a string) string { return strings.Replace(a, "a=mid:0", "a=mid:9", 1) },
		"wrong kind":          func(a string) string { return strings.Replace(a, "m=audio 9", "m=video 9", 1) },
		"ssrc group": func(a string) string {
			return strings.Replace(a, "a=mid:1\r\n", "a=mid:1\r\na=ssrc-group:FID 1 2\r\n", 1)
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			s := e.socket(1)
			session, offer := e.offer(s, 7)
			answer := realAnswer(t, offer)
			if err := checkAnswer(answer); err != nil {
				t.Fatalf("a real answer was refused: %v", err)
			}
			e.frame(s, "call_answer", map[string]any{"session": session, "sdp": change(answer)})
			ended := e.hub.socketEvents(s.ID, "call.ended")
			if len(ended) != 1 || ended[0]["reason"] != endFailed {
				t.Fatalf("ended: %v", ended)
			}
			time.Sleep(50 * time.Millisecond) // long enough for a crash to show
		})
	}
}

// realAnswer makes the answer a client would, without connecting.
func realAnswer(t *testing.T, offer string) string {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	for _, codec := range []webrtc.RTPCodecCapability{{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2}, {MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}} {
		track, err := webrtc.NewTrackLocalStaticRTP(codec, "t", "s")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pc.AddTransceiverFromTrack(track, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendonly}); err != nil {
			t.Fatal(err)
		}
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		t.Fatal(err)
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		t.Fatal(err)
	}
	return answer.SDP
}

// Every SSRC a client names costs buffers until the connection closes.
func TestMadeUpSSRCsEndTheConnection(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := range 300 {
		reports := make([]rtcp.ReceptionReport, 31)
		for j := range reports {
			reports[j].SSRC = uint32(i*100 + j + 1000)
		}
		if err := a.pc.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverReport{SSRC: 1, Reports: reports}}); err != nil {
			break // the server has closed the connection
		}
	}
	eventually(t, "the server ends this connection", func() bool { return e.peer(1) == nil })
	if ended := e.hub.socketEvents(a.s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endFailed {
		t.Fatalf("ended: %v", ended)
	}
	runtime.ReadMemStats(&after)
	if grown := int64(after.HeapAlloc) - int64(before.HeapAlloc); grown > 100<<20 {
		t.Fatalf("heap grew %d MB", grown>>20)
	}
	if e.peer(2) == nil {
		t.Fatal("the other person is gone too")
	}
}

func TestSameMuteTwiceSendsNoUpdate(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	session, _ := e.offer(s, 7)
	e.m.flush()
	before := len(e.hub.users[1000])
	e.frame(s, "call_mute", map[string]any{"session": session, "muted": false})
	e.m.flush()
	if got := len(e.hub.users[1000]); got != before {
		t.Fatalf("%d updates for no change", got-before)
	}
}

func TestStatsAreLoggedForTheCurrentSessionAndSpaced(t *testing.T) {
	e := newEnv(t)
	c := e.join(1, 7)
	logs := &logLines{}
	old := slog.Default()
	slog.SetDefault(slog.New(logs))
	defer slog.SetDefault(old)

	stats := map[string]any{"rtt_ms": 12}
	e.frame(c.s, "call_stats", map[string]any{"session": "nope", "stats": stats})
	if n := logs.count("call stats"); n != 0 {
		t.Fatalf("another session's frame: %d lines", n)
	}
	e.frame(c.s, "call_stats", map[string]any{"session": c.session, "stats": stats})
	e.frame(c.s, "call_stats", map[string]any{"session": c.session, "stats": stats})
	if n := logs.count("call stats"); n != 1 {
		t.Fatalf("two frames in a row: %d lines", n)
	}
	// the last words come with the leave, right after a frame
	e.frame(c.s, "call_leave", map[string]any{"session": c.session, "stats": map[string]any{"events": "mic_stopped@1"}})
	if n := logs.count("call stats"); n != 2 {
		t.Fatalf("after the leave: %d lines", n)
	}
	if e.peer(1) != nil {
		t.Fatal("still in the call")
	}
}

// logLines counts log lines by message.
type logLines struct {
	mu     sync.Mutex
	lines  []string
	levels map[string]slog.Level
}

// level is the level of the last line with this message.
func (l *logLines) level(msg string) slog.Level {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.levels[msg]
}

func (l *logLines) Enabled(context.Context, slog.Level) bool { return true }
func (l *logLines) WithAttrs([]slog.Attr) slog.Handler       { return l }
func (l *logLines) WithGroup(string) slog.Handler            { return l }
func (l *logLines) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, r.Message)
	if l.levels == nil {
		l.levels = map[string]slog.Level{}
	}
	l.levels[r.Message] = r.Level
	return nil
}
func (l *logLines) count(msg string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, m := range l.lines {
		if m == msg {
			n++
		}
	}
	return n
}

func TestBrokenFramesAreDropped(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	e.m.Frame(context.Background(), s, "call_join", []byte("{not json"))
	e.frame(s, "call_join", map[string]any{"channel_id": "0"})
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": string(make([]byte, 65))})
	e.frame(s, "call_unknown", map[string]any{})
	e.frame(s, "call_answer", map[string]any{"session": "1"})
	e.frame(s, "call_share", map[string]any{"session": "1", "on": true})
	if len(e.hub.sockets) != 0 || e.roomCount() != 0 {
		t.Fatalf("a broken frame had effects: %v", e.hub.sockets)
	}
}

func TestJoinsAreLimited(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	e.offer(s, 7)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "second"})
	errs := e.hub.socketEvents(s.ID, "call.error")
	if len(errs) != 1 || errs[0]["code"] != errTooFast || errs[0]["ref"] != "second" {
		t.Fatalf("errors: %v", errs)
	}
	e.m.tick(time.Now().Add(joinGap))
	e.m.mu.Lock()
	_, waiting := e.m.joinAt[1]
	e.m.mu.Unlock()
	if waiting {
		t.Fatal("tick did not clean up")
	}
}

func TestCallStartsAreLimited(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	for ch := int64(1); ch <= callStarts; ch++ {
		e.offer(s, ch)
		e.ready(1)
	}
	// back into a call that is still running is not a new one
	e.offer(s, callStarts)
	e.ready(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "99", "ref": "spam"})
	errs := e.hub.socketEvents(s.ID, "call.error")
	if len(errs) != 1 || errs[0]["code"] != errTooMany || errs[0]["ref"] != "spam" {
		t.Fatalf("errors: %v", errs)
	}
	e.m.tick(time.Now().Add(callStarts * callStartEvery))
	e.m.mu.Lock()
	_, left := e.m.starts[1]
	e.m.mu.Unlock()
	if left {
		t.Fatal("tick did not clean up")
	}
}

func TestAccess(t *testing.T) {
	e := newEnv(t)
	e.denied.Store(true)
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	if errs := e.hub.socketEvents(s.ID, "call.error"); len(errs) != 1 || errs[0]["code"] != errForbidden {
		t.Fatalf("errors: %v", errs)
	}
	if e.roomCount() != 0 {
		t.Fatal("a room appeared")
	}
}

func TestAccessLostDuringJoinEndsTheCall(t *testing.T) {
	var calls atomic.Int32
	e := newEnv(t)
	e.m.deps.Access = func(context.Context, int64, int64, int64, bool) (bool, error) {
		return calls.Add(1) == 1, nil
	}
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	if ended := e.hub.socketEvents(s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endRemoved {
		t.Fatalf("ended: %v", ended)
	}
	if e.peer(1) != nil {
		t.Fatal("still in the call")
	}
}

// a database error is failed, which a client retries, not forbidden or removed
func TestAccessErrorIsFailed(t *testing.T) {
	e := newEnv(t)
	e.accessErr.Store(true)
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	if errs := e.hub.socketEvents(s.ID, "call.error"); len(errs) != 1 || errs[0]["code"] != errFailed {
		t.Fatalf("errors: %v", errs)
	}

	// the check after the insert
	var calls atomic.Int32
	e.m.deps.Access = func(context.Context, int64, int64, int64, bool) (bool, error) {
		if calls.Add(1) == 1 {
			return true, nil
		}
		return false, errors.New("database is locked")
	}
	e.ready(2)
	s = e.socket(2)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	if ended := e.hub.socketEvents(s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endFailed {
		t.Fatalf("ended: %v", ended)
	}
}

func TestLeftChannelAndLogoutEndTheCall(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	e.m.LeftChannel(1, 8) // another channel: nothing
	if e.peer(1) == nil {
		t.Fatal("left the wrong call")
	}
	e.m.LeftChannel(1, 7)
	if e.peer(1) != nil {
		t.Fatal("still in the call after leaving the channel")
	}
	if ended := e.hub.socketEvents(a.s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endRemoved {
		t.Fatalf("ended: %v", ended)
	}
	e.m.SocketGone(b.s, true)
	if e.peer(2) != nil {
		t.Fatal("still in the call after logout")
	}
	if e.roomCount() != 0 {
		t.Fatal("empty room stays")
	}
	eventually(t, "the end of the call is announced", func() bool {
		u := e.hub.lastUpdate(1000)
		return u != nil && len(u["users"].([]any)) == 0
	})
}

func TestLostSocketHasGraceThenEnds(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	other := e.socket(1)
	e.m.SocketGone(other, false) // not the socket of the call
	e.m.mu.Lock()
	lost := !e.m.byUser[1].socketLost.IsZero()
	e.m.mu.Unlock()
	if lost {
		t.Fatal("wrong socket counted")
	}
	e.m.SocketGone(a.s, false)
	now := time.Now()
	e.m.tick(now.Add(socketGrace - time.Second))
	if e.peer(1) == nil {
		t.Fatal("ended within the grace")
	}
	e.m.tick(now.Add(socketGrace + time.Second))
	if e.peer(1) != nil {
		t.Fatal("still in the call after the grace")
	}
}

func TestReconnectInGraceReplacesTheOldConnection(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	b := e.join(2, 7)
	b.waitConnected()
	e.m.SocketGone(a.s, false)
	again := e.join(1, 7)
	again.waitConnected()
	eventually(t, "b hears the new connection", func() bool {
		again.speak(2, 20)
		return b.heardFrom(1) > 0
	})
	e.m.tick(time.Now().Add(socketGrace + time.Second))
	if p := e.peer(1); p == nil || p.session != again.session {
		t.Fatal("the grace of the old socket ended the new connection")
	}
}

func TestConnectionThatNeverComesUpEnds(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	e.offer(s, 7) // never answers
	e.m.tick(time.Now().Add(connectWithin + time.Second))
	if e.peer(1) != nil {
		t.Fatal("still waiting")
	}
	if ended := e.hub.socketEvents(s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endFailed {
		t.Fatalf("ended: %v", ended)
	}
}

func TestClientClosingItsConnectionLeavesTheCall(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	a.pc.Close()
	eventually(t, "the peer is gone", func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.byUser[1] == nil
	})
}

func TestIdleCallEnds(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()
	e.m.tick(time.Now().Add(idleAfter - time.Minute))
	if e.roomCount() != 1 {
		t.Fatal("ended too early")
	}
	e.m.tick(time.Now().Add(idleAfter + time.Minute))
	if e.roomCount() != 0 {
		t.Fatal("idle call goes on")
	}
	for _, c := range []*client{a, b} {
		if ended := e.hub.socketEvents(c.s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endIdle {
			t.Fatalf("ended: %v", ended)
		}
	}
}

func TestSpeakersEvent(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()
	eventually(t, "b is told a speaks", func() bool {
		a.speak(4, 20)
		evs := e.hub.socketEvents(b.s.ID, "call.speakers")
		return len(evs) > 0 && slices.Contains(evs[len(evs)-1]["user_ids"].([]any), any("1"))
	})
	eventually(t, "b is told a stopped", func() bool {
		evs := e.hub.socketEvents(b.s.ID, "call.speakers")
		return len(evs[len(evs)-1]["user_ids"].([]any)) == 0
	})
}

func TestFullCallRefusesTheNextOne(t *testing.T) {
	e := newEnv(t)
	for i := int64(1); i <= maxPeers; i++ {
		e.offer(e.socket(i), 7)
	}
	s := e.socket(100)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "late"})
	if errs := e.hub.socketEvents(s.ID, "call.error"); len(errs) != 1 || errs[0]["code"] != errFull {
		t.Fatalf("errors: %v", errs)
	}
	// someone already in may still come back on a new connection
	e.ready(1)
	e.offer(e.socket(1), 7)
}

func TestOneCallPerUser(t *testing.T) {
	e := newEnv(t)
	s := e.socket(1)
	e.offer(s, 7)
	e.ready(1)
	e.offer(e.socket(1), 8)
	e.m.mu.Lock()
	inEight := len(e.m.rooms) == 1 && e.m.rooms[8] != nil
	e.m.mu.Unlock()
	if !inEight {
		t.Fatal("not only in the new call")
	}
	if ended := e.hub.socketEvents(s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endReplaced {
		t.Fatalf("ended: %v", ended)
	}
}

func TestMemberErrorStillTellsParticipants(t *testing.T) {
	e := newEnv(t)
	e.offer(e.socket(1), 666)
	e.offer(e.socket(2), 7)
	eventually(t, "the other channel's update goes out", func() bool { return e.hub.lastUpdate(1000) != nil })
	eventually(t, "a participant hears of its own call", func() bool { return e.hub.lastUpdate(1) != nil })
}

// Joins and leaves from many people at once, on the same channels, with real
// connections for some of them. The race detector and the leak check do the judging.
func TestConcurrentChurn(t *testing.T) {
	e := newEnv(t)
	before := runtime.NumGoroutine()
	stable := e.join(1, 7)
	stable.waitConnected()
	listener := e.join(2, 7)
	listener.waitConnected()

	var wg sync.WaitGroup
	for u := int64(10); u < 22; u++ {
		wg.Go(func() {
			for i := range 6 {
				e.ready(u)
				s := e.socket(u)
				channel := int64(7 + i%2)
				e.frame(s, "call_join", map[string]any{"channel_id": strconv.FormatInt(channel, 10), "ref": "x"})
				evs := e.hub.socketEvents(s.ID, "call.offer")
				if len(evs) == 0 {
					continue
				}
				session := evs[0]["session"].(string)
				e.frame(s, "call_mute", map[string]any{"session": session, "muted": i%2 == 0})
				e.frame(s, "call_share", map[string]any{"session": session, "on": true})
				switch i % 3 {
				case 0:
					e.frame(s, "call_leave", map[string]any{"session": session})
				case 1:
					e.m.SocketGone(s, true)
				case 2:
					e.m.LeftChannel(u, channel)
				}
				e.frame(s, "call_share", map[string]any{"session": session, "on": false})
			}
		})
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 200 {
			stable.speak(1, 20)
		}
	}()
	wg.Wait()

	eventually(t, "only the two stayed", func() bool {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return len(e.m.byUser) == 2 && len(e.m.rooms) == 1
	})
	// the two who stayed were not hurt: still one offer each, and voice still flows
	if n := len(e.hub.socketEvents(stable.s.ID, "call.offer")); n != 1 {
		t.Fatalf("%d offers", n)
	}
	got := listener.heardFrom(1)
	eventually(t, "voice still flows", func() bool {
		stable.speak(2, 20)
		return listener.heardFrom(1) > got
	})

	e.frame(stable.s, "call_leave", map[string]any{"session": stable.session})
	e.frame(listener.s, "call_leave", map[string]any{"session": listener.session})
	stable.pc.Close()
	listener.pc.Close()
	eventually(t, "goroutines go back", func() bool {
		return runtime.NumGoroutine() <= before+5
	})
}

func TestCloseEndsCallsAndRefusesJoins(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	e.m.Close()
	e.m.Close() // twice is fine
	if ended := e.hub.socketEvents(a.s.ID, "call.ended"); len(ended) != 1 || ended[0]["reason"] != endShutdown {
		t.Fatalf("ended: %v", ended)
	}
	s := e.socket(2)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	if errs := e.hub.socketEvents(s.ID, "call.error"); len(errs) != 1 || errs[0]["code"] != errFailed {
		t.Fatalf("errors: %v", errs)
	}
}

func TestPublicIPMustBeANumber(t *testing.T) {
	if _, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", PublicIPs: []string{"chat.example.com"}}, Deps{}); err == nil {
		t.Fatal("a host name passed")
	}
	cfg := Config{UDPAddr: "127.0.0.1:0", TCPAddr: "127.0.0.1:0", PublicIPs: []string{" 203.0.113.9"}}
	m, err := New(cfg, Deps{})
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
}

func TestPeersDoNotListenForMDNS(t *testing.T) {
	e := newEnv(t)
	before := runtime.NumGoroutine()
	for u := int64(1); u <= 10; u++ {
		e.enter(u, 7)
	}
	after := runtime.NumGoroutine()
	t.Logf("goroutines: %d before, %d after 10 peers", before, after)
	buf := make([]byte, 1<<22)
	if s := string(buf[:runtime.Stack(buf, true)]); strings.Contains(s, "pion/mdns") {
		t.Fatal("a peer listens for mDNS")
	}
}

// a wall clock step (NTP on a Pi without RTC) must not age the last word
func TestSpeechTimeIsMonotonic(t *testing.T) {
	e := newEnv(t)
	a := e.join(1, 7)
	a.waitConnected()
	eventually(t, "a speaks", func() bool {
		a.speak(4, 20)
		return !e.peer(1).spokeAt().IsZero()
	})
	if at := e.peer(1).spokeAt(); !strings.Contains(at.String(), " m=") {
		t.Fatalf("no monotonic reading: %v", at)
	}
}

func TestRefusedJoinsAreLimited(t *testing.T) {
	var asked atomic.Int32
	e := newEnv(t)
	e.m.deps.Access = func(context.Context, int64, int64, int64, bool) (bool, error) {
		asked.Add(1)
		return false, nil
	}
	logs := &logLines{}
	old := slog.Default()
	slog.SetDefault(slog.New(logs))
	defer slog.SetDefault(old)
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "y"})
	errs := e.hub.socketEvents(s.ID, "call.error")
	if len(errs) != 2 || errs[0]["code"] != errForbidden || errs[1]["code"] != errTooFast || asked.Load() != 1 {
		t.Fatalf("errors %v, access asked %d times", errs, asked.Load())
	}
	if lvl := logs.level("call refused"); lvl != slog.LevelDebug {
		t.Fatalf("call refused logged at %v", lvl)
	}
}

// hookLog runs f once when a line with this message is logged.
type hookLog struct {
	logLines
	on   string
	once sync.Once
	f    func()
}

func (h *hookLog) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == h.on {
		h.once.Do(h.f)
	}
	return nil
}

// a removal right after the insert must not reach the client before its offer
func TestOfferGoesOutBeforeAnEnd(t *testing.T) {
	e := newEnv(t)
	old := slog.Default()
	slog.SetDefault(slog.New(&hookLog{on: "call join", f: func() { e.m.LeftChannel(1, 7) }}))
	defer slog.SetDefault(old)
	s := e.socket(1)
	e.frame(s, "call_join", map[string]any{"channel_id": "7", "ref": "x"})
	e.hub.mu.Lock()
	var order []string
	for _, ev := range e.hub.sockets[s.ID] {
		order = append(order, ev["type"].(string))
	}
	e.hub.mu.Unlock()
	if !slices.Equal(order, []string{"call.offer", "call.ended"}) {
		t.Fatalf("events: %v", order)
	}
}

func TestShareSeatWithoutVideoIsFreed(t *testing.T) {
	e := newEnv(t)
	a, b := e.join(1, 7), e.join(2, 7)
	a.waitConnected()
	b.waitConnected()
	sharer := func() *peer {
		e.m.mu.Lock()
		defer e.m.mu.Unlock()
		return e.m.rooms[7].sharer
	}
	e.frame(a.s, "call_share", map[string]any{"session": a.session, "on": true})
	e.m.tick(time.Now().Add(time.Minute))
	if sharer() != nil {
		t.Fatal("a seat without video is kept")
	}

	// a seat with video stays
	e.frame(b.s, "call_share", map[string]any{"session": b.session, "on": true})
	eventually(t, "b's screen arrives", func() bool {
		b.sendScreen(2)
		return e.peer(2).screenIn.Load() > 0
	})
	e.m.tick(time.Now().Add(time.Minute))
	if sharer() != e.peer(2) {
		t.Fatal("a seat with video was freed")
	}
}

func TestPortsInUse(t *testing.T) {
	e := newEnv(t)
	addr := e.m.udp.LocalAddr().String()
	if _, err := New(Config{UDPAddr: addr, TCPAddr: "127.0.0.1:0"}, Deps{}); err == nil {
		t.Fatal("udp port was taken")
	}
	if _, err := New(Config{UDPAddr: "127.0.0.1:0", TCPAddr: e.m.tcp.Addr().String()}, Deps{}); err == nil {
		t.Fatal("tcp port was taken")
	}
}
