package message

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/store"
)

// Pin is PUT /api/messages/{id}/pin; pinning twice is fine.
func (h *Handler) Pin(w http.ResponseWriter, r *http.Request) {
	h.pin(w, r, true)
}

// Unpin is DELETE /api/messages/{id}/pin; unpinning twice is fine.
func (h *Handler) Unpin(w http.ResponseWriter, r *http.Request) {
	h.pin(w, r, false)
}

// pin works like a reaction: members who can write do it, and the message's
// pinned_by changes through message.updated and sync.
func (h *Handler) pin(w http.ResponseWriter, r *http.Request, add bool) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	m, err := h.load(ctx, s, id)
	if err == nil && m.Deleted {
		err = errNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	if _, err := writable(ctx, h.st, s, m.ChannelID, 0); err != nil {
		writeFailed(w, r, err)
		return
	}

	var rev int64
	h.locked(func() {
		err = h.st.Tx(ctx, func(tx store.Store) error {
			// again inside: a removal or a delete may have landed while this waited
			if _, err := writable(ctx, tx, s, m.ChannelID, 0); err != nil {
				return err
			}
			cur, err := tx.Messages().Get(ctx, id)
			if err != nil || cur.Deleted {
				return cmp.Or(err, errNotFound)
			}
			var done bool
			if add {
				done, err = tx.Messages().Pin(ctx, id, s.UserID)
			} else {
				done, err = tx.Messages().Unpin(ctx, id)
			}
			if err != nil || !done {
				return err
			}
			rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, id)
			return err
		})
		if err == nil && rev != 0 {
			h.publish(ctx, "message.updated", rev, id, nil)
		}
	})
	if errors.Is(err, store.ErrQuota) {
		httpx.Error(w, http.StatusConflict, "too_many_pins", fmt.Sprintf("a channel keeps %d pinned messages", store.MaxPins))
		return
	}
	if err != nil {
		writeFailed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Pinned is GET /api/channels/{id}/pins: {"messages": [...]}, the last pinned first.
func (h *Handler) Pinned(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	channelID, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	canRead, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, channelID, s.UserID)
	if err == nil && !canRead {
		err = errNotFound
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	msgs, err := h.st.Messages().Pinned(ctx, channelID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"messages": msgs})
}
