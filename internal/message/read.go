package message

import (
	"context"
	"errors"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

// readEvent tells the other devices of a user how far they read.
type readEvent struct {
	Type        string `json:"type"`
	ChannelID   int64  `json:"channel_id,string,omitempty"`
	LastReadSeq *int64 `json:"last_read_seq,omitempty"`
	RootID      int64  `json:"root_id,string,omitempty"`
	LastReadID  int64  `json:"last_read_id,string,omitempty"`
}

// ReadChannel is POST /api/channels/{id}/read {"seq": 57}.
// The cursor never goes back (two devices can send out of order) and never
// passes last_seq (a server restored from a backup must not make unread negative).
func (h *Handler) ReadChannel(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	channelID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Seq int64 `json:"seq"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	seq, pushed, err := h.st.Messages().ReadChannel(ctx, channelID, s.UserID, req.Seq)
	if errors.Is(err, store.ErrNotFound) {
		httpx.NotFound(w)
		return
	}
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	// the user's other devices clear this channel
	h.hub.ToUsers([]int64{s.UserID}, readEvent{Type: "read", ChannelID: channelID, LastReadSeq: &seq})
	if pushed {
		go h.push.Clear(context.WithoutCancel(ctx), s.WorkspaceID, s.UserID, channelID, 0)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ReadThread is POST /api/threads/{root_id}/read {"message_id": "130"}, with the
// same rules as ReadChannel. Reading a thread you do not follow changes nothing.
func (h *Handler) ReadThread(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	rootID, ok := httpx.PathID(w, r, "root_id")
	if !ok {
		return
	}
	var req struct {
		MessageID httpx.ID `json:"message_id"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	last, pushed, err := h.st.Messages().ReadThread(ctx, rootID, s.UserID, int64(req.MessageID))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		httpx.Internal(w, r, err)
		return
	}
	if err == nil {
		h.hub.ToUsers([]int64{s.UserID}, readEvent{Type: "read", RootID: rootID, LastReadID: last})
		if pushed {
			go h.push.Clear(context.WithoutCancel(ctx), s.WorkspaceID, s.UserID, 0, rootID)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
