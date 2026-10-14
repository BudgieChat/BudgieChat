package realtime

import (
	"context"
	"encoding/json"
)

// viewKey is a channel, or a thread when root is set.
type viewKey struct{ channel, root int64 }

// setView records what a socket shows. A channel the user may not read counts as nothing,
// so nobody can listen to the typing of a private channel.
func (h *Hub) setView(ctx context.Context, cn *conn, key viewKey) {
	if key.channel != 0 && !h.Access(ctx, cn.ws, key.channel, cn.user, false) {
		key = viewKey{}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.unview(cn)
	cn.view = key
	if key.channel == 0 {
		return
	}
	if h.views[key] == nil {
		h.views[key] = map[*conn]struct{}{}
	}
	h.views[key][cn] = struct{}{}
}

// unview drops a socket from the view lists. The caller holds h.mu.
func (h *Hub) unview(cn *conn) {
	delete(h.views[cn.view], cn)
	if len(h.views[cn.view]) == 0 {
		delete(h.views, cn.view)
	}
	cn.view = viewKey{}
}

type typingEvent struct {
	Type      string `json:"type"`
	ChannelID int64  `json:"channel_id,string"`
	RootID    int64  `json:"root_id,string,omitempty"`
	UserID    int64  `json:"user_id,string"`
}

// typing goes only to sockets that show the same channel or thread, never to the typer.
// Apps send it at most every 3 seconds; only members can send it.
func (h *Hub) typing(ctx context.Context, cn *conn, key viewKey) {
	if key.channel == 0 || !h.Access(ctx, cn.ws, key.channel, cn.user, true) {
		return
	}
	b, _ := json.Marshal(typingEvent{Type: "typing", ChannelID: key.channel, RootID: key.root, UserID: cn.user})
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.views[key] {
		if c.user != cn.user {
			deliver(c, b)
		}
	}
}
