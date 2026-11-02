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
	m.mu.Lock()
	all := make([]update, 0, len(m.rooms))
	workspaces := map[int64]int64{}
	for channel, room := range m.rooms {
		all = append(all, room.update())
		workspaces[channel] = room.ws
	}
	m.mu.Unlock()
	visible := slices.DeleteFunc(all, func(u update) bool {
		return workspaces[u.ChannelID] != s.WorkspaceID || !m.deps.Access(r.Context(), s.WorkspaceID, u.ChannelID, s.UserID, true)
	})
	httpx.JSON(w, http.StatusOK, map[string]any{"enabled": true, "calls": visible})
}
