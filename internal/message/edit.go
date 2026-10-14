package message

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/store"
)

var errNotFound = store.ErrNotFound

// load finds a message the user can read. Anything else is errNotFound.
func (h *Handler) load(ctx context.Context, s auth.Session, id int64) (Message, error) {
	m, err := h.st.Messages().Get(ctx, id)
	if err != nil {
		return m, err
	}
	ok, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
	if err == nil && !ok {
		err = errNotFound
	}
	return m, err
}

// fail writes 404 for errNotFound and 500 for the rest.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errNotFound) {
		httpx.NotFound(w)
		return
	}
	httpx.Internal(w, r, err)
}

// Edit is for the writer only. Mentions are written again from the new body.
func (h *Handler) Edit(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if !httpx.Decode(w, r, &req) || !h.checkBody(w, s.WorkspaceID, req.Body, false) {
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
	if m.UserID != s.UserID {
		httpx.Error(w, http.StatusForbidden, "forbidden", "you can only edit your own messages")
		return
	}
	users, everyone, here := markdown.Mentions(markdown.Parse(req.Body))
	if here && !everyone {
		members, err := h.st.Channels().MemberIDs(ctx, m.ChannelID)
		if err != nil {
			httpx.Internal(w, r, err)
			return
		}
		users = append(users, h.hub.Online(members)...)
	}

	var rev int64
	var to map[int64]int64
	err = h.st.Tx(ctx, func(tx store.Store) error {
		var err error
		if m, err = tx.Messages().Edit(ctx, id, req.Body); err != nil {
			return err // ErrNotFound: deleted in the meantime
		}
		before, err := tx.Messages().ClearMentions(ctx, id)
		if err != nil {
			return err
		}
		if err := tx.Messages().AddMentions(ctx, m, users, everyone); err != nil {
			return err
		}
		if m.ParentID != nil {
			if err := tx.Messages().Follow(ctx, *m.ParentID, m.ID, nil); err != nil {
				return err
			}
		}
		// only people the edit newly mentions get a notification
		now, err := tx.Messages().Mentioned(ctx, id)
		if err != nil {
			return err
		}
		added := slices.DeleteFunc(now, func(u int64) bool { return slices.Contains(before, u) })
		if len(added) > 0 {
			if to, err = h.planNotify(ctx, tx, s.WorkspaceID, m, added); err != nil {
				return err
			}
		}
		rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, id)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, to)
	msgs := []Message{m}
	h.render(s.WorkspaceID, msgs)
	httpx.JSON(w, http.StatusOK, msgs[0])
}

// Delete is for the writer and admins. The row stays with an empty body, so
// threads and the seq order stay whole; mentions, reactions and pushes go.
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	ctx := r.Context()
	m, err := h.load(ctx, s, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	if m.UserID != s.UserID && s.Role != "admin" {
		httpx.Error(w, http.StatusForbidden, "forbidden", "you can only delete your own messages")
		return
	}

	var rev int64
	var files []int64
	err = h.st.Tx(ctx, func(tx store.Store) error {
		done, err := tx.Messages().Delete(ctx, id)
		if err != nil || !done {
			return err // already deleted is fine
		}
		if files, err = tx.Files().FreeForMessage(ctx, id); err != nil {
			return err
		}
		rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, id)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	h.disk.Remove(files...) // after commit, so a rollback never loses bytes
	if rev != 0 {
		h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

// React is PUT /api/messages/{id}/reactions/{emoji}; adding twice is fine.
func (h *Handler) React(w http.ResponseWriter, r *http.Request) {
	h.reaction(w, r, true)
}

// Unreact is DELETE /api/messages/{id}/reactions/{emoji}; removing twice is fine.
func (h *Handler) Unreact(w http.ResponseWriter, r *http.Request) {
	h.reaction(w, r, false)
}

// reaction adds or removes one and logs a change only when a row really changed.
// It never touches the messages row.
func (h *Handler) reaction(w http.ResponseWriter, r *http.Request, add bool) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	emoji := r.PathValue("emoji")
	if emoji == "" || len(emoji) > 64 || !utf8.ValidString(emoji) || strings.ContainsAny(emoji, " \t\n") {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "emoji must be 1 to 64 bytes without spaces")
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
	member, err := h.st.Channels().CanWrite(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if !member {
		httpx.Error(w, http.StatusForbidden, "not_a_member", "join the channel first")
		return
	}

	var rev int64
	err = h.st.Tx(ctx, func(tx store.Store) error {
		var done bool
		var err error
		if add {
			done, err = tx.Messages().React(ctx, id, s.UserID, emoji)
		} else {
			done, err = tx.Messages().Unreact(ctx, id, s.UserID, emoji)
		}
		if err != nil || !done {
			return err
		}
		rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, id)
		return err
	})
	if err != nil {
		httpx.Internal(w, r, err)
		return
	}
	if rev != 0 {
		h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}
