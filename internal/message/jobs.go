package message

import (
	"context"
	"fmt"

	"github.com/budgiechat/budgiechat/internal/channel"
)

// botDM is the workspace's budgie and the user's dm with it, made the first time.
func (h *Handler) botDM(ctx context.Context, ws, userID int64) (bot, dm int64, err error) {
	b, err := h.st.Users().Bot(ctx, ws)
	if err != nil {
		return 0, 0, err
	}
	key, ids, _ := channel.DMKey(b.ID, []int64{userID}, 2)
	dm, created, err := h.st.Channels().OpenDM(ctx, ws, key, b.ID, ids)
	if err == nil && created {
		// a client that was open before the bot existed does not know it
		h.hub.ToUsers([]int64{userID}, map[string]any{"type": "user.updated", "user": b})
		h.hub.ToUsers([]int64{userID}, map[string]any{"type": "channel.updated", "channel_id": fmt.Sprint(dm)})
	}
	return b.ID, dm, err
}
