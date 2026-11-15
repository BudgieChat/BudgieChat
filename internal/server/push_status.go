package server

import (
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/push"
	"github.com/budgiechat/budgiechat/store"
)

// pushStatus is GET /api/admin/push: does this server push through the relay,
// is the workspace's key set, and how far is its month.
func pushStatus(db store.Store, st *settings.Store, sender push.Sender) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		relay, ok := sender.(*push.Relay)
		if !ok {
			httpx.JSON(w, http.StatusOK, map[string]any{"relay": false})
			return
		}
		ws := auth.FromContext(r.Context()).WorkspaceID
		key := settings.Get[string](st, ws, "push.relay_key")
		if key == "" {
			httpx.JSON(w, http.StatusOK, map[string]any{"relay": true, "key_set": false})
			return
		}
		workspace, err := db.Workspaces().Get(r.Context(), ws)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		usage, err := relay.Usage(r.Context(), key, workspace.RelaySecret)
		if err != nil {
			httpx.Error(w, http.StatusBadGateway, "relay_failed", err.Error())
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"relay": true, "key_set": true, "usage": usage})
	}
}
