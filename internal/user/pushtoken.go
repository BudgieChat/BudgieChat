package user

import (
	"net/http"
	"strings"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// maxPushTokens is how many phones of one user get pushes; a new one pushes out the oldest.
const maxPushTokens = 10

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
		if !(model.Token{Platform: s.Platform, Value: *req.Token}).Valid() {
			httpx.Error(w, http.StatusBadRequest, "invalid_input", "token must be 1 to 4096 bytes of the platform's characters")
			return
		}
	}
	ctx := r.Context()
	err := h.st.Tx(ctx, func(tx store.Store) error {
		if req.Token == nil {
			return tx.Sessions().SetPushToken(ctx, s.ID, nil)
		}
		if err := tx.Sessions().ClearPushToken(ctx, s.WorkspaceID, *req.Token, s.ID); err != nil {
			return err
		}
		if err := tx.Sessions().SetPushToken(ctx, s.ID, req.Token); err != nil {
			return err
		}
		return tx.Sessions().TrimPushTokens(ctx, s.ID, maxPushTokens)
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
