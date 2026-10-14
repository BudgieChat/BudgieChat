package user

import (
	"net/http"
	"strings"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

// PutPushToken is PUT /api/me/push-token {"token": "..."} from a mobile app;
// null removes it. A token is one device, so it belongs to one session of the
// workspace: a phone that changes hands stops getting the old owner's pushes,
// and a phone that logs in again gets no push twice.
func (h *Handler) PutPushToken(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		Token *string `json:"token"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	if s.Platform != "ios" && s.Platform != "android" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "only ios and android sessions get pushes")
		return
	}
	if req.Token != nil {
		*req.Token = strings.TrimSpace(*req.Token)
		if *req.Token == "" || len(*req.Token) > 4096 {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "token must be 1 to 4096 bytes")
			return
		}
	}
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) error {
		if req.Token != nil {
			if err := tx.Sessions().ClearPushToken(ctx, s.WorkspaceID, *req.Token, s.ID); err != nil {
				return err
			}
		}
		return tx.Sessions().SetPushToken(ctx, s.ID, req.Token)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
