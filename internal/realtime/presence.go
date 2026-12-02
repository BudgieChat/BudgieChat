package realtime

import (
	"encoding/json"
	"log/slog"
	"slices"
	"strconv"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
)

// activity is what an app reports about itself, every 30 seconds and on change.
type activity struct {
	IdleS      int  `json:"idle_s"` // seconds since the last input on desktop
	Locked     bool `json:"locked"`
	Foreground bool `json:"foreground"` // mobile apps
	at         time.Time
}

// device is one open socket as presence sees it.
type device struct {
	mobile bool
	act    activity
}

// active: a desktop that is unlocked and used in the last awayAfter,
// or a mobile app in the foreground.
func (d device) active(now time.Time, awayAfter time.Duration) bool {
	if d.mobile {
		return d.act.Foreground
	}
	idle := time.Duration(d.act.IdleS)*time.Second + now.Sub(d.act.at)
	return !d.act.Locked && idle < awayAfter
}

// status is online if any device is active, away if devices are open but none
// is active, offline with no devices.
func status(devices []device, now time.Time, awayAfter time.Duration) string {
	if len(devices) == 0 {
		return "offline"
	}
	for _, d := range devices {
		if d.active(now, awayAfter) {
			return "online"
		}
	}
	return "away"
}

// most users one socket can watch; a client sends the people on its screen
const maxWatches = 1000

type presenceEvent struct {
	Type   string `json:"type"`
	UserID int64  `json:"user_id,string"`
	Status string `json:"status"`
}

// refresh works out the status of a user again and tells the watchers if it changed.
func (h *Hub) refresh(ws, user int64, cause string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refreshLocked(ws, user, cause)
}

func (h *Hub) refreshLocked(ws, user int64, cause string) {
	var devices []device
	for cn := range h.users[user] {
		devices = append(devices, cn.device)
	}
	st := status(devices, time.Now(), h.awayAfter(ws))
	old := h.statusOf(user)
	if st == old {
		return
	}
	if st == "offline" {
		delete(h.status, user)
	} else {
		h.status[user] = st
	}
	slog.Info("presence changed", "user", user, "from", old, "to", st, "sockets", len(devices), "cause", cause)
	b, _ := json.Marshal(presenceEvent{Type: "presence", UserID: user, Status: st})
	for cn := range h.watchers[user] {
		if cn.ws == ws { // user ids are global; never tell another workspace
			deliver(cn, b)
		}
	}
}

// wsOf is the workspace of a connected user, 0 when offline. The caller holds h.mu.
func (h *Hub) wsOf(user int64) int64 {
	for cn := range h.users[user] {
		return cn.ws
	}
	return 0
}

func (h *Hub) statusOf(user int64) string {
	if st, ok := h.status[user]; ok {
		return st
	}
	return "offline"
}

// subscribe replaces what a socket watches. The current statuses go in one
// presence_list event, offline users left out, so a long list cannot fill the buffer.
func (h *Hub) subscribe(cn *conn, ids []httpx.ID) {
	if len(ids) > maxWatches {
		ids = ids[:maxWatches]
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.live(cn) {
		return
	}
	h.unwatch(cn)
	cn.watches = map[int64]struct{}{}
	statuses := map[string]string{}
	for _, id := range ids {
		u := int64(id)
		cn.watches[u] = struct{}{}
		if h.watchers[u] == nil {
			h.watchers[u] = map[*conn]struct{}{}
		}
		h.watchers[u][cn] = struct{}{}
		if st, ok := h.status[u]; ok && h.wsOf(u) == cn.ws {
			statuses[strconv.FormatInt(u, 10)] = st
		}
	}
	b, _ := json.Marshal(map[string]any{"type": "presence_list", "statuses": statuses})
	deliver(cn, b)
}

// unwatch drops a socket from every watcher list. The caller holds h.mu.
func (h *Hub) unwatch(cn *conn) {
	for u := range cn.watches {
		delete(h.watchers[u], cn)
		if len(h.watchers[u]) == 0 {
			delete(h.watchers, u)
		}
	}
	cn.watches = nil
}

// Online keeps the users that are online now; <!here> mentions only them.
func (h *Hub) Online(users []int64) []int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.DeleteFunc(slices.Clone(users), func(u int64) bool { return h.status[u] != "online" })
}

// DeviceState is an open socket as notification routing needs it.
type DeviceState struct {
	Session                    int64
	Mobile, Locked, Foreground bool
	Idle                       time.Duration // since the last input, now
}

// Devices returns the open sockets of a user.
func (h *Hub) Devices(user int64) []DeviceState {
	now := time.Now()
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []DeviceState
	for cn := range h.users[user] {
		d := cn.device
		idle := time.Duration(d.act.IdleS)*time.Second + now.Sub(d.act.at)
		out = append(out, DeviceState{Session: cn.session, Mobile: d.mobile, Locked: d.act.Locked, Foreground: d.act.Foreground, Idle: idle})
	}
	return out
}
