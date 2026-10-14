// Package realtime keeps the websocket of every app and sends events to them.
// It does not know channels or messages: callers say who gets an event.
package realtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

const (
	pingEvery  = 25 * time.Second
	pongWithin = 45 * time.Second // with pingEvery, 70 seconds without a frame ends the connection
	writeLimit = 10 * time.Second
	sendBuffer = 64 // a client this far behind is closed; it reconnects and syncs
)

type conn struct {
	ws, user, session int64
	send              chan []byte
	cancel            context.CancelFunc

	// guarded by Hub.mu
	device  device
	watches map[int64]struct{} // users whose presence this socket gets
	view    viewKey            // the channel or thread on screen; zero for none
}

type Hub struct {
	mu       sync.RWMutex
	users    map[int64]map[*conn]struct{}
	watchers map[int64]map[*conn]struct{} // user -> sockets that get their presence
	status   map[int64]string             // last status sent per user; missing means offline
	views    map[viewKey]map[*conn]struct{}

	seen      func(sessionID int64)
	awayAfter func(ws int64) time.Duration

	// Access says if a user may read (or write) a channel. The hub does not know
	// channels, so the server sets it before serving.
	Access func(ctx context.Context, ws, channelID, userID int64, write bool) bool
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
// Browsers must send an Origin equal to the Host; apps send none.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return // Accept wrote the error
	}
	ctx, cancel := context.WithCancel(context.Background())
	cn := &conn{ws: s.WorkspaceID, user: s.UserID, session: s.ID, send: make(chan []byte, sendBuffer), cancel: cancel,
		// an app connects in the foreground; a desktop counts as used until it says more
		device: device{mobile: s.Platform == "ios" || s.Platform == "android", act: activity{Foreground: true, at: time.Now()}},
	}
	h.write(ctx, c, map[string]any{"type": "hello", "user_id": strconv.FormatInt(s.UserID, 10)})
	h.add(cn)
	defer h.remove(cn)
	h.seen(s.ID)

	go func() {
		defer cancel()
		for {
			// reading also handles pongs; a canceled ctx makes Read close the socket
			_, b, err := c.Read(ctx)
			if err != nil {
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
				cancel()
				return
			}
			h.seen(s.ID)
		}
	}()

	for {
		select {
		case <-ctx.Done():
			c.CloseNow()
			return
		case msg := <-cn.send:
			wctx, wcancel := context.WithTimeout(ctx, writeLimit)
			err := c.Write(wctx, websocket.MessageText, msg)
			wcancel()
			if err != nil {
				c.CloseNow()
				return
			}
		}
	}
}

func (h *Hub) write(ctx context.Context, c *websocket.Conn, event any) {
	b, _ := json.Marshal(event)
	wctx, cancel := context.WithTimeout(ctx, writeLimit)
	defer cancel()
	c.Write(wctx, websocket.MessageText, b)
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
		e.activity.at = time.Now()
		cn.device.act = e.activity
		h.mu.Unlock()
		h.refresh(cn.ws, cn.user)
	case "presence_sub":
		h.subscribe(cn, e.UserIDs)
	case "view":
		h.setView(ctx, cn, viewKey{int64(e.ChannelID), int64(e.RootID)})
	case "typing":
		h.typing(ctx, cn, viewKey{int64(e.ChannelID), int64(e.RootID)})
	}
}

func (h *Hub) add(cn *conn) {
	h.mu.Lock()
	if h.users[cn.user] == nil {
		h.users[cn.user] = map[*conn]struct{}{}
	}
	h.users[cn.user][cn] = struct{}{}
	h.mu.Unlock()
	h.refresh(cn.ws, cn.user)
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
	h.mu.Unlock()
	h.refresh(cn.ws, cn.user)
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
		cn.cancel()
	}
}

// Kick closes the sockets of a user, all but keepSession (0 keeps none).
// Logout, deactivate and password reset use it, so a dead session hears nothing more.
func (h *Hub) Kick(userID, keepSession int64) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for cn := range h.users[userID] {
		if cn.session != keepSession {
			cn.cancel()
		}
	}
}

// KickSession closes the sockets of one session.
func (h *Hub) KickSession(userID, sessionID int64) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for cn := range h.users[userID] {
		if cn.session == sessionID {
			cn.cancel()
		}
	}
}

// CloseAll ends every socket; the server calls it on shutdown.
func (h *Hub) CloseAll() {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, conns := range h.users {
		for cn := range conns {
			cn.cancel()
		}
	}
}
