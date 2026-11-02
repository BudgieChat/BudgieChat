package message

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/license"
	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/model"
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

// writeFailed is fail plus 403 for a channel the user is not in, for edits and reactions.
func writeFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errCannotWrite) {
		httpx.Error(w, http.StatusForbidden, "not_a_member", "join the channel first")
		return
	}
	fail(w, r, err)
}

// Edit is for the writer only. Mentions are written again from the new body.
func (h *Handler) Edit(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	var req struct {
		Body string          `json:"body"`
		E2E  json.RawMessage `json:"e2e"` // an encrypted dm message; the body is then ""
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	env := envelope(req.E2E)
	if !h.checkBody(w, s.WorkspaceID, req.Body, env != nil) || !h.checkEnvelope(w, s.WorkspaceID, req.Body, env) {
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
	if callLineFailed(w, m) {
		return
	}
	if m.UserID != s.UserID {
		httpx.Error(w, http.StatusForbidden, "forbidden", "you can only edit your own messages")
		return
	}
	// like send: after leaving a channel an edit cannot mention people there again
	if _, err := writable(ctx, h.st, s, m.ChannelID, 0); err != nil {
		writeFailed(w, r, err)
		return
	}
	tree := markdown.Parse(req.Body)
	users, everyone, here := markdown.Mentions(tree)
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
	h.locked(func() {
		err = h.st.Tx(ctx, func(tx store.Store) error {
			if _, err := writable(ctx, tx, s, m.ChannelID, 0); err != nil {
				return err
			}
			if err := h.mayWrite(ctx, tx, s.WorkspaceID, m.ChannelID, s.UserID, env, httpx.HTTPS(r)); err != nil {
				return err
			}
			// plain text over an encrypted message, which stays shut while Pro is off
			if cur, err := tx.Messages().Get(ctx, id); err != nil || (env == nil && cur.E2E != nil) {
				return cmp.Or(err, errLicense)
			}
			var err error
			if m, err = tx.Messages().Edit(ctx, id, req.Body); err != nil {
				return err // ErrNotFound: deleted in the meantime
			}
			if env != nil {
				if m, err = h.seal(ctx, tx, s.UserID, m, env); err != nil {
					return err
				}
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
				if to, err = h.planNotify(ctx, tx, s.WorkspaceID, m, added, false); err != nil {
					return err
				}
			}
			rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, id)
			return err
		})
		if err == nil {
			h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, to)
		}
	})
	if sealFailed(w, err) {
		return
	}
	if err != nil {
		writeFailed(w, r, err)
		return
	}
	h.hide(s.WorkspaceID, &m)
	httpx.JSON(w, http.StatusOK, m)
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
	if callLineFailed(w, m) {
		return
	}
	if m.UserID != s.UserID && s.Role != "admin" {
		httpx.Error(w, http.StatusForbidden, "forbidden", "you can only delete your own messages")
		return
	}

	var rev int64
	var files []model.StoredFile
	h.locked(func() {
		err = h.st.Tx(ctx, func(tx store.Store) error {
			done, err := tx.Messages().Delete(ctx, id)
			if err != nil || !done {
				return err // already deleted is fine
			}
			if files, err = tx.Files().FreeForMessage(ctx, id); err != nil {
				return err
			}
			ids := []int64{id}
			if m.ParentID != nil {
				ids = append(ids, *m.ParentID) // its reply count changed
			}
			rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, m.ChannelID, ids...)
			return err
		})
		if err == nil && rev != 0 {
			h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, nil)
			if m.ParentID != nil {
				h.publish(ctx, s.WorkspaceID, "message.updated", rev, *m.ParentID, nil)
			}
		}
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	h.files.Remove(ctx, files...) // after commit, so a rollback never loses bytes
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
	if emoji == "" || len(emoji) > 64 || !utf8.ValidString(emoji) || strings.ContainsAny(emoji, " \t\n") || strings.ContainsFunc(emoji, httpx.Hidden) {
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
	if callLineFailed(w, m) {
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
			// an encrypted message stays shut while Pro is off, for reactions too
			if cur.E2E != nil && !h.license.On(s.WorkspaceID, license.EncryptedDMs) {
				return errLicense
			}
			var done bool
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
		if err == nil && rev != 0 {
			h.publish(ctx, s.WorkspaceID, "message.updated", rev, id, nil)
		}
	})
	if errors.Is(err, store.ErrQuota) {
		httpx.Error(w, http.StatusConflict, "too_many_reactions",
			fmt.Sprintf("a message takes %d different emoji, and %d from one person", store.MaxEmojis, store.MaxOwnReactions))
		return
	}
	if err != nil && !sealFailed(w, err) {
		writeFailed(w, r, err)
		return
	}
	if err == nil {
		w.WriteHeader(http.StatusNoContent)
	}
}
