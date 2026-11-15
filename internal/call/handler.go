package call

import (
	"net/http"
	"slices"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
)

// List is GET /api/calls: the running calls the user can join, for a client that
// just connected. Later changes reach the same people as call.updated. A nil manager
// means calls are off on this server.
func (m *Manager) List(w http.ResponseWriter, r *http.Request) {
	if m == nil {
		httpx.JSON(w, http.StatusOK, map[string]any{"enabled": false, "calls": []update{}})
		return
	}
	s := auth.FromContext(r.Context())
	var all []update
	workspaces := map[int64]int64{}
	func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		all = make([]update, 0, len(m.rooms))
		for channel, room := range m.rooms {
			all = append(all, room.update())
			workspaces[channel] = room.ws
		}
	}()
	var failed error
	visible := slices.DeleteFunc(all, func(u update) bool {
		if failed != nil || workspaces[u.ChannelID] != s.WorkspaceID {
			return true
		}
		ok, err := m.deps.Access(r.Context(), s.WorkspaceID, u.ChannelID, s.UserID, true)
		failed = err
		return !ok
	})
	if failed != nil {
		httpx.Internal(w, r, failed)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": true, "calls": visible})
}
