// Package call is the voice and screen server: a small SFU inside the binary. It
// never decodes media, it copies RTP packets from senders to listeners.
//
// Every participant negotiates once. The server's offer has fixed tracks: mid 0 is
// the mic and mid 1 the screen going up, then three voices and one screen coming
// down. When people join, leave or speak only the server's routing table changes,
// so no second offer exists and two negotiations can never cross. A broken
// connection does not renegotiate either: the client joins again with a new one.
package call

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"
	"golang.org/x/time/rate"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/realtime"
)

const (
	maxPeers    = 25
	audioSlots  = maxPeers - 1 // a slot for everyone else, so no speaker goes unheard
	quietVoices = 4            // the quiet still forwarded, so a small call never loses the first syllable
	audioClock  = 48000
	videoClock  = 90000

	speakHold     = 1500 * time.Millisecond // a voice keeps its place this long after its last word
	speakingShown = 800 * time.Millisecond  // clients show someone as speaking this long
	speakersEvery = 500 * time.Millisecond  // most often call.speakers goes out for a room
	tickEvery     = 100 * time.Millisecond
	notifyEvery   = 200 * time.Millisecond // call.updated events of this long are merged
	connectWithin = 20 * time.Second       // from join to a running connection
	socketGrace   = 10 * time.Second       // a lost socket may come back and join again
	idleAfter     = 30 * time.Minute       // a call without a voice this long ends
	joinGap       = time.Second            // building a connection costs CPU, so one a second per user
	keyframeGap   = 3 * time.Second        // a keyframe costs every viewer quality, so a lossy one cannot ask often
	shareWithin   = 30 * time.Second       // from the seat to the first screen packet; past connectWithin on purpose

	// a new call writes a line that notifies, so starts are counted apart from joins
	callStarts     = 5
	callStartEvery = time.Minute
)

// Reasons in call.ended.
const (
	endReplaced = "replaced" // the user joined on another socket or in another call
	endRemoved  = "removed"  // the user left the channel or logged out
	endIdle     = "idle"
	endFailed   = "failed" // the connection broke or never came up; join again
	endShutdown = "shutdown"
)

// Codes in call.error.
const (
	errForbidden = "forbidden"
	errFull      = "full"
	errTooFast   = "too_fast"
	errTooMany   = "too_many_calls" // too many new calls; not retried by clients
	errFailed    = "failed"
	errShare     = "share_taken"
)

// Config is where the server takes media.
type Config struct {
	UDPAddr, TCPAddr string
	// PublicIPs (numbers, no host names) are added to the addresses clients try, for
	// a server behind NAT.
	PublicIPs []string
	// Loopback also offers 127.0.0.1, for tests on one machine.
	Loopback bool
}

// Hub is how events reach the clients; realtime.Hub is one.
type Hub interface {
	ToSocket(user int64, id uint64, event any)
	ToUsers(users []int64, event any)
}

// Deps is what the manager needs from the server.
type Deps struct {
	Hub Hub
	// Access says if a user may read (or write) a channel. An error is not a no.
	Access func(ctx context.Context, ws, channel, user int64, write bool) (bool, error)
	// Members lists who hears about a call in this channel.
	Members func(ctx context.Context, channel int64) ([]int64, error)
}

// Manager keeps every call.
//
// ponytail: one lock for all rooms. Only joins, leaves and the tick take it and
// packets never do, so it is fine for one server; give each room a lock if a
// profile ever shows it. Nothing that can block runs under it: no Pion, no
// database. Those run after the unlock, see effects.
type Manager struct {
	// Lines writes what a call leaves in its conversation; set before the first join,
	// nil for none.
	Lines Lines

	deps   Deps
	engine *engine
	udp    net.PacketConn
	tcp    net.Listener

	mu      sync.Mutex
	rooms   map[int64]*room // by channel
	byUser  map[int64]*peer // a user is in one call at a time
	joinAt  map[int64]time.Time
	starts  map[int64]*rate.Limiter // new calls, by user
	pending map[int64]update        // call.updated to send, by channel
	waiting map[int64]*record       // calls without anyone that someone can still come back to, by channel
	lines   chan line
	nextID  int64
	closed  bool
	loadAt  time.Time

	queueDrops atomic.Int64 // since the last call load line: packets a listener was too slow for
	overLimit  atomic.Int64 // and packets over a sender's limit

	stop chan struct{}
	wg   sync.WaitGroup
}

// room is one call. Only routes is read without the lock.
type room struct {
	ws, channel int64
	peers       map[int64]*peer // by user
	sharer      *peer
	sharedAt    time.Time // when sharer got the seat
	sharedIn    int64     // sharer's screenIn then
	active      []int64   // voices being forwarded
	routes      atomic.Pointer[routes]
	frames      keyframes
	lastVoice   time.Time
	speaking    []int64
	speakingAt  time.Time // when call.speakers last went out
	startedAt   time.Time
	peak        int // most people at once
	record      *record
}

// routes is an immutable table of where packets go; readers load it per packet.
type routes struct {
	audio  map[*peer][]out
	sharer *peer
	screen []out
}

type out struct {
	to   *peer
	slot *slot
}

// effects are the things to do after the lock is released.
type effects []func()

func (fx effects) run() {
	for _, f := range fx {
		f()
	}
}

// New opens the media ports and starts the loops. The caller sets hub.Calls.
func New(cfg Config, deps Deps) (*Manager, error) {
	for i, ip := range cfg.PublicIPs {
		cfg.PublicIPs[i] = strings.TrimSpace(ip)
		if _, err := netip.ParseAddr(cfg.PublicIPs[i]); err != nil {
			return nil, fmt.Errorf("public ip: %w", err)
		}
	}
	udp, err := net.ListenPacket("udp", cfg.UDPAddr)
	if err != nil {
		return nil, err
	}
	tcp, err := net.Listen("tcp", cfg.TCPAddr)
	if err != nil {
		udp.Close()
		return nil, err
	}
	eng, err := newEngine(cfg, udp, tcp)
	if err != nil {
		udp.Close()
		tcp.Close()
		return nil, err
	}
	m := &Manager{deps: deps, engine: eng, udp: udp, tcp: tcp,
		rooms: map[int64]*room{}, byUser: map[int64]*peer{}, joinAt: map[int64]time.Time{},
		starts: map[int64]*rate.Limiter{}, pending: map[int64]update{}, waiting: map[int64]*record{}, lines: make(chan line, maxQueuedLines), stop: make(chan struct{})}
	m.wg.Go(m.tickLoop)
	m.wg.Go(m.notifyLoop)
	m.wg.Go(m.lineLoop)
	return m, nil
}

// Close ends every call and frees the ports. New joins are refused from here on.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	var fx effects
	for _, p := range m.byUser {
		m.removeLocked(p, endShutdown, &fx)
	}
	// nobody comes back to these; lineLoop writes their lines while it drains
	for channel, c := range m.waiting {
		delete(m.waiting, channel)
		m.endRecordLocked(c)
	}
	m.mu.Unlock()
	fx.run()
	close(m.stop)
	m.wg.Wait()
	m.udp.Close()
	m.tcp.Close()
}

type frame struct {
	ChannelID httpx.ID `json:"channel_id"`
	Ref       string   `json:"ref"`
	Session   string   `json:"session"`
	SDP       string   `json:"sdp"`
	Muted     bool     `json:"muted"`
	On        bool     `json:"on"`

	Stats map[string]any `json:"stats"`
}

// Frame takes a call_* frame from a socket. Frames for a session that is not
// the current one of this socket are dropped, so a late frame cannot touch a
// newer connection.
func (m *Manager) Frame(ctx context.Context, s realtime.Socket, typ string, b []byte) {
	var f frame
	if json.Unmarshal(b, &f) != nil {
		return
	}
	switch typ {
	case "call_join":
		m.join(ctx, s, int64(f.ChannelID), f.Ref, f.Muted)
	case "call_answer":
		m.answer(s, f.Session, f.SDP)
	case "call_mute":
		m.withPeer(s, f.Session, func(p *peer, fx *effects) {
			if p.muted != f.Muted { // clients repeat it after every answer
				p.muted = f.Muted
				m.rebuildLocked(p.room, time.Now())
				m.changedLocked(p.room)
			}
		})
	case "call_share":
		m.share(s, f.Session, f.On)
	case "call_leave":
		m.withPeer(s, f.Session, func(p *peer, fx *effects) {
			// what the client noted last; a peer leaves once, so this cannot flood
			if len(f.Stats) > 0 {
				channel := p.room.channel
				*fx = append(*fx, func() { logStats(channel, p.user, p.session, f.Stats) })
			}
			m.removeLocked(p, "", fx)
		})
	case "call_stats":
		m.withPeer(s, f.Session, func(p *peer, fx *effects) {
			now := time.Now()
			if now.Sub(p.statsAt) < statsGap {
				return
			}
			p.statsAt = now
			channel := p.room.channel
			*fx = append(*fx, func() { logStats(channel, p.user, p.session, f.Stats) })
		})
	}
}

// withPeer runs f under the lock if this socket's session is the current one.
func (m *Manager) withPeer(s realtime.Socket, session string, f func(*peer, *effects)) {
	var fx effects
	// defer inside: a panic in f must not keep the lock, and fx runs without it
	func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if p := m.byUser[s.User]; p != nil && p.sock == s.ID && p.session == session {
			f(p, &fx)
		}
	}()
	fx.run()
}

func (m *Manager) fail(s realtime.Socket, ref, code string) {
	slog.Debug("call refused", "user", s.User, "code", code)
	m.deps.Hub.ToSocket(s.User, s.ID, errorEvent{Type: "call.error", Ref: ref, Code: code})
}

func (m *Manager) join(ctx context.Context, s realtime.Socket, channel int64, ref string, muted bool) {
	if channel == 0 || len(ref) > 64 {
		return
	}
	// every join counts toward joinGap, also one refused below, so a refused one costs no query
	now := time.Now()
	m.mu.Lock()
	code := m.joinProblemLocked(s.User, channel, now)
	if code != errTooFast {
		m.joinAt[s.User] = now
	}
	if code == "" && m.startsCallLocked(s.User, channel) && !m.startLimitLocked(s.User).AllowN(now, 1) {
		code = errTooMany
	}
	m.mu.Unlock()
	if code != "" {
		m.fail(s, ref, code)
		return
	}
	if ok, err := m.deps.Access(ctx, s.WS, channel, s.User, true); err != nil {
		slog.Error("call: access", "channel", channel, "err", err)
		m.fail(s, ref, errFailed)
		return
	} else if !ok {
		m.fail(s, ref, errForbidden)
		return
	}
	dmSize := 0
	if m.Lines != nil {
		var err error
		if dmSize, err = m.Lines.DMSize(ctx, s.WS, channel, s.User); err != nil {
			slog.Error("call: dm size", "channel", channel, "err", err)
			m.fail(s, ref, errFailed)
			return
		}
	}
	m.mu.Lock()
	code = m.joinProblemLocked(s.User, channel, time.Time{})
	if code == "" {
		m.nextID++
		// Close waits for this join, and the peer's goroutines start under it
		m.wg.Add(1)
		defer m.wg.Done()
	}
	id := m.nextID
	m.mu.Unlock()
	if code != "" {
		m.fail(s, ref, code)
		return
	}

	// the slow part runs outside the lock; the room is checked again after it
	p, offer, err := m.newPeer(s, id, muted)
	if err != nil {
		slog.Error("call: new connection", "channel", channel, "err", err)
		m.fail(s, ref, errFailed)
		return
	}
	var fx effects
	m.mu.Lock()
	if code = m.joinProblemLocked(s.User, channel, time.Time{}); code != "" {
		m.mu.Unlock()
		p.close()
		m.fail(s, ref, code)
		return
	}
	m.insertLocked(p, s, channel, dmSize, time.Now(), &fx)
	// under the lock: a call.ended for this session comes from a later holder, so after it
	m.deps.Hub.ToSocket(s.User, s.ID, offerEvent{Type: "call.offer", ChannelID: channel, Ref: ref, Session: p.session, SDP: offer})
	m.mu.Unlock()
	fx.run()

	// a LeftChannel between the Access above and the insert found nobody to remove
	if ok, err := m.deps.Access(ctx, s.WS, channel, s.User, true); err != nil {
		slog.Error("call: access", "channel", channel, "err", err)
		m.removePeer(p, endFailed)
	} else if !ok {
		m.removePeer(p, endRemoved)
	}
}

// joinProblemLocked says why this join cannot go on. A zero now skips the rate limit.
func (m *Manager) joinProblemLocked(user, channel int64, now time.Time) string {
	if m.closed {
		return errFailed
	}
	if at, ok := m.joinAt[user]; ok && !now.IsZero() && now.Sub(at) < joinGap {
		return errTooFast
	}
	if r := m.rooms[channel]; r != nil {
		n := len(r.peers)
		if _, again := r.peers[user]; again {
			n--
		}
		if n >= maxPeers {
			return errFull
		}
	}
	return ""
}

// startsCallLocked says if this join writes a started line, as openRecordLocked decides it.
func (m *Manager) startsCallLocked(user, channel int64) bool {
	if m.rooms[channel] != nil {
		return false
	}
	c := m.waiting[channel]
	if c == nil {
		return true
	}
	_, same := c.people[user]
	return c.direct() && !c.together && !same
}

func (m *Manager) startLimitLocked(user int64) *rate.Limiter {
	l := m.starts[user]
	if l == nil {
		l = rate.NewLimiter(rate.Every(callStartEvery), callStarts)
		m.starts[user] = l
	}
	return l
}

func (m *Manager) insertLocked(p *peer, s realtime.Socket, channel int64, dmSize int, now time.Time, fx *effects) {
	if old := m.byUser[s.User]; old != nil {
		m.removeLocked(old, endReplaced, fx)
	}
	r := m.rooms[channel]
	if r == nil {
		r = &room{ws: s.WS, channel: channel, peers: map[int64]*peer{}, lastVoice: now, startedAt: now,
			record: m.openRecordLocked(s.WS, channel, s.User, dmSize, now)}
		m.rooms[channel] = r
	}
	r.record.people[s.User] = struct{}{}
	p.room = r
	p.joinedAt = now
	r.peers[s.User] = p
	m.byUser[s.User] = p
	r.peak = max(r.peak, len(r.peers))
	r.record.together = r.record.together || len(r.peers) >= 2
	m.rebuildLocked(r, now)
	m.changedLocked(r)
	people, muted := len(r.peers), p.muted
	*fx = append(*fx, func() {
		slog.Info("call join", "channel", channel, "user", s.User, "session", p.session, "people", people, "muted", muted)
	})
}

func (m *Manager) answer(s realtime.Socket, session, sdp string) {
	var p *peer
	m.withPeer(s, session, func(c *peer, fx *effects) {
		if !c.answered {
			c.answered = true
			p = c
		}
	})
	if p == nil {
		return
	}
	err := checkAnswer(sdp)
	if err == nil {
		err = p.pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: sdp})
	}
	if err != nil {
		slog.Warn("call: bad answer", "user", s.User, "err", err)
		m.removePeer(p, endFailed)
	}
}

func (m *Manager) share(s realtime.Socket, session string, on bool) {
	refused := false
	var seated *room
	m.withPeer(s, session, func(p *peer, fx *effects) {
		r := p.room
		switch {
		case on && r.sharer != nil && r.sharer != p:
			refused = true
			return
		case on:
			r.sharer, r.sharedAt, r.sharedIn = p, time.Now(), p.screenIn.Load()
			seated = r
		case r.sharer == p:
			r.sharer = nil
		default:
			return
		}
		m.rebuildLocked(r, time.Now())
		m.changedLocked(r)
		*fx = append(*fx, func() {
			slog.Info("call share", "channel", r.channel, "user", p.user, "session", p.session, "on", on)
		})
	})
	if refused {
		m.fail(s, session, errShare)
	}
	// a browser sends no keyframe when a sender it already used gets a track again
	if seated != nil {
		m.keyframe(seated)
	}
}

// SocketGone starts the grace for the user's call; a logout ends it at once.
func (m *Manager) SocketGone(s realtime.Socket, ended bool) {
	var fx effects
	m.mu.Lock()
	if p := m.byUser[s.User]; p != nil && p.sock == s.ID {
		if ended {
			m.removeLocked(p, endRemoved, &fx)
		} else {
			p.socketLost = time.Now()
		}
	}
	m.mu.Unlock()
	fx.run()
}

// LeftChannel takes the user out of the call of a channel they no longer are in.
func (m *Manager) LeftChannel(user, channel int64) {
	var fx effects
	m.mu.Lock()
	if p := m.byUser[user]; p != nil && p.room.channel == channel {
		m.removeLocked(p, endRemoved, &fx)
	}
	m.mu.Unlock()
	fx.run()
}

func (m *Manager) removePeer(p *peer, reason string) {
	var fx effects
	m.mu.Lock()
	m.removeLocked(p, reason, &fx)
	m.mu.Unlock()
	fx.run()
}

// removeLocked takes a peer out if it is still in. Every way out comes here, so a
// peer is closed once and an old callback finds nothing to do. An empty reason
// sends no call.ended: the client left on its own.
func (m *Manager) removeLocked(p *peer, reason string, fx *effects) {
	if m.byUser[p.user] != p {
		return
	}
	delete(m.byUser, p.user)
	r := p.room
	delete(r.peers, p.user)
	if r.sharer == p {
		r.sharer = nil
	}
	now := time.Now()
	r.record.left(p, now)
	m.rebuildLocked(r, now)
	m.changedLocked(r)
	secs := int(now.Sub(p.joinedAt).Seconds())
	connected := p.connected
	*fx = append(*fx, func() {
		slog.Info("call leave", "channel", r.channel, "user", p.user, "session", p.session, "reason", cmp.Or(reason, "left"),
			"secs", secs, "connected", connected, "voice_in", p.voiceIn.Load(), "screen_in", p.screenIn.Load(),
			"over_limit", p.overLimit.Load(), "queue_drops", p.queueDrops.Load())
	})
	if len(r.peers) == 0 {
		delete(m.rooms, r.channel)
		over, peak := int(now.Sub(r.startedAt).Seconds()), r.peak
		*fx = append(*fx, func() { slog.Info("call over", "channel", r.channel, "secs", over, "peak", peak) })
		m.closeRecordLocked(r.record, reason)
	}
	if reason != "" {
		*fx = append(*fx, func() {
			m.deps.Hub.ToSocket(p.user, p.sock, endedEvent{Type: "call.ended", ChannelID: r.channel, Session: p.session, Reason: reason})
		})
	}
	// a close can take a while, and it runs the state callback that takes this lock
	m.wg.Go(p.close)
}

// rebuildLocked works out who hears whom and publishes the new table.
func (m *Manager) rebuildLocked(r *room, now time.Time) {
	r.active = pickActive(r.active, m.candidatesLocked(r), now, quietVoices, speakHold)
	rt := &routes{audio: map[*peer][]out{}, sharer: r.sharer}
	for _, l := range r.peers {
		l.assign = assignSlots(l.assign, r.active, l.user)
		for i, id := range l.assign {
			if src := r.peers[id]; src != nil {
				rt.audio[src] = append(rt.audio[src], out{to: l, slot: l.voices[i]})
			}
		}
		if r.sharer != nil && r.sharer != l {
			rt.screen = append(rt.screen, out{to: l, slot: l.screen})
		}
	}
	r.routes.Store(rt)
}

func (m *Manager) candidatesLocked(r *room) []candidate {
	var cs []candidate
	for _, p := range r.peers {
		if !p.muted {
			cs = append(cs, candidate{id: p.user, speakAt: p.spokeAt()})
		}
	}
	return cs
}

// changedLocked queues a call.updated with the room as it is now. An event
// already waiting for this channel is replaced.
func (m *Manager) changedLocked(r *room) {
	m.pending[r.channel] = r.update()
}

func (m *Manager) tickLoop() {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case now := <-t.C:
			// one bad tick is logged; the next one runs
			func() {
				defer guard("tick", 0)
				m.tick(now)
			}()
		}
	}
}

// tick does what is due in all rooms: timeouts, who is forwarded, who is speaking.
func (m *Manager) tick(now time.Time) {
	var fx effects
	// defer inside, so a panic here frees the lock for the next tick
	func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		for _, r := range m.rooms {
			m.tickRoomLocked(r, now, &fx)
		}
		for user, at := range m.joinAt {
			if now.Sub(at) >= joinGap {
				delete(m.joinAt, user)
			}
		}
		for user, l := range m.starts {
			if l.TokensAt(now) >= callStarts {
				delete(m.starts, user)
			}
		}
		m.endWaitingLocked(now)
		if len(m.rooms) > 0 && now.Sub(m.loadAt) >= loadEvery {
			m.loadAt = now
			rooms, people := len(m.rooms), len(m.byUser)
			fx = append(fx, func() { m.logLoad(rooms, people) })
		}
	}()
	fx.run()
}

func (m *Manager) tickRoomLocked(r *room, now time.Time, fx *effects) {
	for _, p := range r.peers {
		switch {
		case !p.socketLost.IsZero() && now.Sub(p.socketLost) >= socketGrace:
			m.removeLocked(p, endFailed, fx)
		case !p.connected && now.Sub(p.joinedAt) >= connectWithin:
			m.removeLocked(p, endFailed, fx)
		}
	}
	// a seat nobody sends a screen on frees itself, so others can share
	if p := r.sharer; p != nil && p.screenIn.Load() == r.sharedIn && now.Sub(r.sharedAt) >= shareWithin {
		r.sharer = nil
		m.rebuildLocked(r, now)
		m.changedLocked(r)
	}
	var speaking []int64
	for _, p := range r.peers {
		at := p.spokeAt()
		if at.After(r.lastVoice) {
			r.lastVoice = at
		}
		if !p.muted && !at.IsZero() && now.Sub(at) < speakingShown {
			speaking = append(speaking, p.user)
		}
	}
	if now.Sub(r.lastVoice) >= idleAfter {
		for _, p := range r.peers {
			m.removeLocked(p, endIdle, fx)
		}
		return
	}
	if len(r.peers) == 0 {
		return
	}
	if next := pickActive(r.active, m.candidatesLocked(r), now, quietVoices, speakHold); !slices.Equal(next, r.active) {
		m.rebuildLocked(r, now)
	}
	slices.Sort(speaking)
	if !slices.Equal(speaking, r.speaking) && now.Sub(r.speakingAt) >= speakersEvery {
		r.speaking, r.speakingAt = speaking, now
		e := speakersEvent{Type: "call.speakers", ChannelID: r.channel, UserIDs: stringIDs(speaking)}
		for _, p := range r.peers {
			*fx = append(*fx, func() { m.deps.Hub.ToSocket(p.user, p.sock, e) })
		}
	}
}

func (m *Manager) notifyLoop() {
	t := time.NewTicker(notifyEvery)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			func() {
				defer guard("notify", 0)
				m.flush()
			}()
		}
	}
}

// flush sends the waiting call.updated events. It reads the database, so it has its
// own goroutine and takes the lock only to swap the map.
func (m *Manager) flush() {
	m.mu.Lock()
	pending := m.pending
	m.pending = map[int64]update{}
	m.mu.Unlock()
	for channel, u := range pending {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		users, err := m.deps.Members(ctx, channel)
		cancel()
		if err != nil {
			slog.Error("call: members", "channel", channel, "err", err)
		}
		// a participant hears it in any case: a sharer waits for this event
		for _, id := range u.Users {
			if !slices.Contains(users, int64(id.ID)) {
				users = append(users, int64(id.ID))
			}
		}
		u.Type = "call.updated"
		m.deps.Hub.ToUsers(users, u)
	}
}

// keyframe asks the room's sharer for a full frame, spaced by keyframeGap.
func (m *Manager) keyframe(r *room) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.sharer == nil || m.rooms[r.channel] != r {
		return
	}
	send, wait := r.frames.ask(time.Now(), keyframeGap)
	if send {
		m.sendKeyframeLocked(r)
	} else if wait > 0 {
		time.AfterFunc(wait, func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			r.frames.fire(time.Now())
			m.sendKeyframeLocked(r)
		})
	}
}

// sendKeyframeLocked hands the write to a goroutine, as a TCP connection can block.
func (m *Manager) sendKeyframeLocked(r *room) {
	if p := r.sharer; p != nil && !m.closed {
		m.wg.Go(p.requestKeyframe)
	}
}

// connected runs when the peer's connection is up. A new viewer needs a full frame.
func (m *Manager) connected(p *peer) {
	m.mu.Lock()
	current := m.byUser[p.user] == p
	var took time.Duration
	if current {
		p.connected = true
		took = time.Since(p.joinedAt)
	}
	m.mu.Unlock()
	if current {
		slog.Info("call connected", "channel", p.room.channel, "user", p.user, "session", p.session,
			"connect_ms", took.Milliseconds(), "net", p.transport())
		m.keyframe(p.room)
	}
}

// update is one call as clients see it: the call.updated event and GET /api/calls.
// No users means the call is over.
type update struct {
	Type      string       `json:"type,omitempty"`
	ChannelID int64        `json:"channel_id,string"`
	Users     []updateUser `json:"users"`
	Sharer    string       `json:"sharer,omitempty"`
}

type updateUser struct {
	ID    int64 `json:"id,string"`
	Muted bool  `json:"muted"`
}

func (r *room) update() update {
	u := update{ChannelID: r.channel, Users: []updateUser{}}
	for _, id := range slices.Sorted(maps.Keys(r.peers)) {
		u.Users = append(u.Users, updateUser{ID: id, Muted: r.peers[id].muted})
	}
	if r.sharer != nil {
		u.Sharer = strconv.FormatInt(r.sharer.user, 10)
	}
	return u
}

type offerEvent struct {
	Type      string `json:"type"`
	ChannelID int64  `json:"channel_id,string"`
	Ref       string `json:"ref"`
	Session   string `json:"session"`
	SDP       string `json:"sdp"`
}

type endedEvent struct {
	Type      string `json:"type"`
	ChannelID int64  `json:"channel_id,string"`
	Session   string `json:"session"`
	Reason    string `json:"reason"`
}

type errorEvent struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
	Code string `json:"code"`
}

type speakersEvent struct {
	Type      string   `json:"type"`
	ChannelID int64    `json:"channel_id,string"`
	UserIDs   []string `json:"user_ids"`
}

func stringIDs(ids []int64) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = strconv.FormatInt(id, 10)
	}
	return out
}
