// Package realtime keeps the websocket of every app and sends events to them.
// It does not know channels or messages: callers say who gets an event.
package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

const (
	pingEvery  = 25 * time.Second
	pongWithin = 45 * time.Second // with pingEvery, 70 seconds without a pong ends the connection
	writeLimit = 10 * time.Second
	sendBuffer = 64 // a client this far behind is closed; it reconnects and syncs

	// a client may send frameBurst frames at once and frameRate a second after
	// that; more closes the socket
	frameBurst = 50
	frameRate  = 10
	// typing from one socket more often than this is dropped
	typingEvery = 2 * time.Second
	// sockets per session; a new one closes the oldest, which is most likely dead
	maxPerSession = 16
	// sockets per user over all sessions: logins are not limited, and each socket holds presence state
	maxPerUser = 64
)

// Close codes the server ends a socket with; PROTOCOL lists what clients do.
const (
	closeBehind   websocket.StatusCode = 4000 // fell sendBuffer events behind: reconnect and sync
	closeEnded    websocket.StatusCode = 4001 // logout, deactivation or a password reset: do not reconnect
	closeReplaced websocket.StatusCode = 4002 // a newer socket of the session took its place
)

type conn struct {
	ws, user, session int64
	send              chan []byte
	cancel            context.CancelFunc
	closeMu           sync.Mutex
	closeCode         websocket.StatusCode // 0 closes without a close frame
	closeReason       string
	opened            uint64    // order of add, guarded by Hub.mu
	lastTyping        time.Time // read loop only
	frames            bucket    // read loop only

	// guarded by Hub.mu
	device  device
	watches map[int64]struct{} // users whose presence this socket gets
	view    viewKey            // the channel or thread on screen; zero for none
	left    uint64             // counts LeftChannel calls, for setView
}

type Hub struct {
	mu       sync.RWMutex
	users    map[int64]map[*conn]struct{}
	watchers map[int64]map[*conn]struct{} // user -> sockets that get their presence
	status   map[int64]string             // last status sent per user; missing means offline
	views    map[viewKey]map[*conn]struct{}
	opened   uint64

	seen      func(sessionID int64)
	awayAfter func(ws int64) time.Duration

	// Access says if a user may read (or write) a channel. The hub does not know
	// channels, so the server sets it before serving. The hub takes an error as a no.
	Access func(ctx context.Context, ws, channelID, userID int64, write bool) (bool, error)
	// Recheck says if the request's session still works. A socket asks it once
	// it is registered: a Kick that ran between auth and then has missed it. Nil skips.
	Recheck func(r *http.Request) bool
	// Calls gets the call_* frames and hears when a socket or a member goes. Nil
	// means calls are off. The hub never calls it with h.mu held.
	Calls Calls
}

// Socket names one websocket to code outside the hub.
type Socket struct {
	WS, User int64
	ID       uint64
}

// Calls is the part of the call server the hub talks to.
type Calls interface {
	// Frame runs in the socket's read loop, so frames of a socket stay in order.
	Frame(ctx context.Context, s Socket, typ string, frame []byte)
	// SocketGone: ended is a logout or a deactivation, the user is not coming back.
	SocketGone(s Socket, ended bool)
	LeftChannel(user, channel int64)
}

// close ends the socket with a close code the client can act on. The first
// code given wins.
func (cn *conn) close(code websocket.StatusCode, reason string) {
	cn.closeMu.Lock()
	if cn.closeCode == 0 {
		cn.closeCode, cn.closeReason = code, reason
	}
	cn.closeMu.Unlock()
	cn.cancel()
}

// socket reads opened, which add set before any frame or remove can run.
func (cn *conn) socket() Socket {
	return Socket{WS: cn.ws, User: cn.user, ID: cn.opened}
}

func (cn *conn) closedWith() (websocket.StatusCode, string) {
	cn.closeMu.Lock()
	defer cn.closeMu.Unlock()
	return cn.closeCode, cn.closeReason
}

// NewHub takes seen to keep the sessions of open sockets alive and
// awayAfter for notify.away_after_s.
func NewHub(seen func(sessionID int64), awayAfter func(ws int64) time.Duration) *Hub {
	return &Hub{
		users:     map[int64]map[*conn]struct{}{},
		watchers:  map[int64]map[*conn]struct{}{},
		status:    map[int64]string{},
		views:     map[viewKey]map[*conn]struct{}{},
		seen:      seen,
		awayAfter: awayAfter,
	}
}

// Serve is GET /api/ws, behind auth.Require. One socket per app carries every channel.
// Browsers must send an Origin equal to the Host. Apps log in with a bearer
// token, which a browser page cannot set on a socket, so their Origin (if any)
// is not checked: a proxy that changes the Host would break them.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	bearer := len(r.Header.Get("Authorization")) >= 7 && strings.EqualFold(r.Header.Get("Authorization")[:7], "Bearer ")
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: bearer})
	if err != nil {
		return // Accept wrote the error
	}
	ctx, cancel := context.WithCancel(context.Background())
	cn := &conn{ws: s.WorkspaceID, user: s.UserID, session: s.ID, send: make(chan []byte, sendBuffer), cancel: cancel,
		// an app connects in the foreground; a desktop counts as used until it says more
		device: device{mobile: s.Platform == "ios" || s.Platform == "android", act: activity{Foreground: true, at: time.Now()}},
	}
	// registered before hello goes out: a client that acts right after hello misses nothing
	h.add(cn)
	defer h.remove(cn)
	slog.Info("websocket opened", "socket", cn.opened, "user", cn.user, "platform", s.Platform)
	type failure struct {
		stage string
		err   error
	}
	failures := make(chan failure, 1)
	fail := func(stage string, err error) {
		select {
		case failures <- failure{stage, err}:
		default:
		}
		cancel()
	}
	defer func() {
		code, reason := cn.closedWith()
		stage := "server"
		if code == 0 {
			select {
			case f := <-failures:
				stage, code = f.stage, websocket.CloseStatus(f.err)
				switch {
				case code != -1:
					reason = "peer close"
				case errors.Is(f.err, context.DeadlineExceeded):
					reason = "timeout"
				case errors.Is(f.err, io.EOF), errors.Is(f.err, io.ErrUnexpectedEOF):
					reason = "eof"
				default:
					reason = "transport error"
				}
			default:
				reason = "canceled"
			}
		}
		slog.Info("websocket closed", "socket", cn.opened, "user", cn.user, "platform", s.Platform,
			"stage", stage, "code", int(code), "reason", reason)
	}()
	if h.Recheck != nil && !h.Recheck(r) {
		cn.close(closeEnded, "session ended")
		c.Close(closeEnded, "session ended")
		return
	}
	if err := h.write(ctx, c, map[string]any{"type": "hello", "user_id": strconv.FormatInt(s.UserID, 10)}); err != nil {
		fail("hello", err)
		c.CloseNow()
		return
	}
	h.seen(s.ID)

	// reads have their own ctx: a canceled one makes Read drop the socket at once,
	// and the server must get its close frame out first
	rctx, rcancel := context.WithCancel(context.Background())
	defer rcancel()
	go func() {
		defer cancel()
		// a panic on one client's frame closes that socket, not the server
		defer func() {
			if r := recover(); r != nil {
				slog.Error("socket read panicked", "socket", cn.opened, "user", cn.user)
			}
		}()
		for {
			// reading also handles pongs
			_, b, err := c.Read(rctx)
			if err != nil {
				if ctx.Err() == nil {
					fail("read", err)
				}
				return
			}
			if !cn.frames.take(time.Now()) {
				cn.close(websocket.StatusPolicyViolation, "too many frames")
				return
			}
			h.handle(ctx, cn, b)
		}
	}()
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			pctx, pcancel := context.WithTimeout(ctx, pongWithin)
			err := c.Ping(pctx)
			pcancel()
			if err != nil {
				if ctx.Err() == nil {
					fail("ping", err)
				}
				return
			}
			h.seen(s.ID)
			if !cn.device.mobile {
				h.refresh(cn.ws, cn.user, "heartbeat")
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			if code, reason := cn.closedWith(); code != 0 {
				c.Close(code, reason) // waits a little for the client's answer
			} else {
				c.CloseNow()
			}
			return
		case msg := <-cn.send:
			wctx, wcancel := context.WithTimeout(ctx, writeLimit)
			err := c.Write(wctx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				if ctx.Err() == nil {
					fail("write", err)
				}
				c.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) write(ctx context.Context, c *websocket.Conn, event any) error {
	b, _ := json.Marshal(event)
	wctx, cancel := context.WithTimeout(ctx, writeLimit)
	defer cancel()
	return c.Write(wctx, websocket.MessageText, b)
}

// handle reads one event from a client. Unknown or broken events are dropped.
func (h *Hub) handle(ctx context.Context, cn *conn, b []byte) {
	var e struct {
		Type      string     `json:"type"`
		UserIDs   []httpx.ID `json:"user_ids"`
		ChannelID httpx.ID   `json:"channel_id"`
		RootID    httpx.ID   `json:"root_id"`
		activity
	}
	if json.Unmarshal(b, &e) != nil {
		return
	}
	switch e.Type {
	case "activity":
		h.mu.Lock()
		if h.live(cn) {
			e.activity.at = time.Now()
			cn.device.act = e.activity
			h.refreshLocked(cn.ws, cn.user, "activity")
		}
		h.mu.Unlock()
	case "presence_sub":
		h.subscribe(cn, e.UserIDs)
	case "view":
		h.setView(ctx, cn, viewKey{int64(e.ChannelID), int64(e.RootID)})
	case "typing":
		if now := time.Now(); now.Sub(cn.lastTyping) >= typingEvery {
			cn.lastTyping = now
			h.typing(ctx, cn, viewKey{int64(e.ChannelID), int64(e.RootID)})
		}
	default:
		if h.Calls != nil && strings.HasPrefix(e.Type, "call_") {
			h.Calls.Frame(ctx, cn.socket(), e.Type, b)
		}
	}
}

func (h *Hub) add(cn *conn) {
	h.mu.Lock()
	if h.users[cn.user] == nil {
		h.users[cn.user] = map[*conn]struct{}{}
	}
	var oldest, oldestOfUser *conn
	n := 0
	for c := range h.users[cn.user] {
		if oldestOfUser == nil || c.opened < oldestOfUser.opened {
			oldestOfUser = c
		}
		if c.session == cn.session {
			n++
			if oldest == nil || c.opened < oldest.opened {
				oldest = c
			}
		}
	}
	// out of the lists now, so a burst of new sockets cannot pass the cap
	// before the old ones finish closing; its Serve's remove finds nothing left
	evict := func(c *conn, reason string) {
		delete(h.users[cn.user], c)
		h.unwatch(c)
		h.unview(c)
		c.close(closeReplaced, reason)
	}
	switch {
	case n >= maxPerSession:
		evict(oldest, "too many sockets for this session")
	case len(h.users[cn.user]) >= maxPerUser:
		evict(oldestOfUser, "too many sockets for this user")
	}
	h.opened++
	cn.opened = h.opened
	h.users[cn.user][cn] = struct{}{}
	h.refreshLocked(cn.ws, cn.user, "socket opened")
	h.mu.Unlock()
}

func (h *Hub) remove(cn *conn) {
	cn.cancel()
	h.mu.Lock()
	delete(h.users[cn.user], cn)
	if len(h.users[cn.user]) == 0 {
		delete(h.users, cn.user)
	}
	h.unwatch(cn)
	h.unview(cn)
	h.refreshLocked(cn.ws, cn.user, "socket closed")
	h.mu.Unlock()
	if h.Calls != nil {
		code, _ := cn.closedWith()
		h.Calls.SocketGone(cn.socket(), code == closeEnded)
	}
}

// ToSocket sends event to one socket of the user, if it is still there.
func (h *Hub) ToSocket(user int64, id uint64, event any) {
	b, err := json.Marshal(event)
	if err != nil {
		slog.Error("event does not marshal", "err", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for cn := range h.users[user] {
		if cn.opened == id {
			deliver(cn, b)
		}
	}
}

// ToUsers sends event to every socket of these users. It never blocks:
// a socket with a full buffer is closed instead.
func (h *Hub) ToUsers(users []int64, event any) {
	b, err := json.Marshal(event)
	if err != nil {
		slog.Error("event does not marshal", "err", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range users {
		for cn := range h.users[u] {
			deliver(cn, b)
		}
	}
}

// Publish is ToUsers with a notify field: true only on the socket of the
// session in notify[user], false everywhere else. Only that socket shows an OS
// notification. Web tabs share a session, so each of them gets true.
func (h *Hub) Publish(users []int64, event map[string]any, notify map[int64]int64) {
	event["notify"] = false
	quiet, err := json.Marshal(event)
	if err != nil {
		slog.Error("event does not marshal", "err", err)
		return
	}
	event["notify"] = true
	loud, _ := json.Marshal(event)
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, u := range users {
		session, ok := notify[u]
		for cn := range h.users[u] {
			if ok && cn.session == session {
				deliver(cn, loud)
			} else {
				deliver(cn, quiet)
			}
		}
	}
}

// ToWorkspace sends event to every socket in the workspace.
func (h *Hub) ToWorkspace(ws int64, event any) {
	b, err := json.Marshal(event)
	if err != nil {
		slog.Error("event does not marshal", "err", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, conns := range h.users {
		for cn := range conns {
			if cn.ws == ws {
				deliver(cn, b)
			}
		}
	}
}

func deliver(cn *conn, b []byte) {
	select {
	case cn.send <- b:
	default:
		cn.close(closeBehind, "too far behind, sync")
	}
}

// live says if the socket is still registered; a frame read after remove must
// not put it back in a list. The caller holds h.mu.
func (h *Hub) live(cn *conn) bool {
	_, ok := h.users[cn.user][cn]
	return ok
}

// Kick closes the sockets of a user, all but keepSession (0 keeps none).
// Logout, deactivate and password reset use it, so a dead session hears nothing more.
func (h *Hub) Kick(userID, keepSession int64) {
	h.end(userID, func(cn *conn) bool { return cn.session != keepSession })
}

// KickSession closes the sockets of one session.
func (h *Hub) KickSession(userID, sessionID int64) {
	h.end(userID, func(cn *conn) bool { return cn.session == sessionID })
}

// end closes the user's sockets that match. Their call ends at once: the close
// handshake can take seconds, and remove tells Calls only after it.
func (h *Hub) end(userID int64, match func(*conn) bool) {
	var gone []Socket
	h.mu.RLock()
	for cn := range h.users[userID] {
		if match(cn) {
			cn.close(closeEnded, "session ended")
			gone = append(gone, cn.socket())
		}
	}
	h.mu.RUnlock()
	if h.Calls != nil {
		for _, s := range gone {
			h.Calls.SocketGone(s, true)
		}
	}
}

// CloseAll ends every socket; the server calls it on shutdown.
func (h *Hub) CloseAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, conns := range h.users {
		for cn := range conns {
			cn.close(websocket.StatusGoingAway, "server is stopping")
		}
	}
}

// bucket is a token bucket for the frames of one socket.
type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) take(now time.Time) bool {
	if b.last.IsZero() {
		b.tokens = frameBurst
	} else {
		b.tokens = min(frameBurst, b.tokens+now.Sub(b.last).Seconds()*frameRate)
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
