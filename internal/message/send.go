package message

import (
	"context"
	"errors"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/file"
	"github.com/budgiechat/budgiechat/internal/markdown"
	"github.com/budgiechat/budgiechat/store"
)

var (
	errBadFiles    = file.ErrBadFiles
	errCannotWrite = errors.New("cannot write to this channel")
	errBadParent   = errors.New("parent_id must be a top level message of this channel")
)

// send writes a message and returns its rev, or 0 when nothing was written, and
// the session that shows the notification for each user.
// rootID 0 means a top level message, anything else a reply in that thread.
// A retry with the same client_id gets the first message back and writes nothing.
func (h *Handler) send(ctx context.Context, s auth.Session, channelID, rootID int64, clientID, body string, fileIDs []int64) (Message, int64, map[int64]int64, error) {
	m, err := h.st.Messages().ByClientID(ctx, s.UserID, clientID)
	if err == nil || !errors.Is(err, store.ErrNotFound) {
		return m, 0, nil, err
	}
	ok, err := h.st.Channels().CanWrite(ctx, s.WorkspaceID, channelID, s.UserID)
	if err == nil && !ok {
		err = errCannotWrite
	}
	if err != nil {
		return m, 0, nil, err
	}
	var root Message
	if rootID != 0 {
		root, err = h.st.Messages().Get(ctx, rootID)
		if errors.Is(err, store.ErrNotFound) || err == nil && (root.ChannelID != channelID || root.ParentID != nil || root.Deleted) {
			return m, 0, nil, errBadParent
		}
		if err != nil {
			return m, 0, nil, err
		}
	}
	// parse before the transaction; nothing slow inside it
	users, everyone, here := markdown.Mentions(markdown.Parse(body))
	if here && !everyone {
		// <!here> is the members online right now
		members, err := h.st.Channels().MemberIDs(ctx, channelID)
		if err != nil {
			return m, 0, nil, err
		}
		users = append(users, h.hub.Online(members)...)
	}

	var rev int64
	var to map[int64]int64
	err = h.st.Tx(ctx, func(tx store.Store) error {
		var err error
		if rootID == 0 {
			m, err = tx.Messages().InsertTop(ctx, s.WorkspaceID, channelID, s.UserID, clientID, body)
		} else {
			m, err = tx.Messages().InsertReply(ctx, s.WorkspaceID, channelID, rootID, s.UserID, clientID, body)
		}
		if err != nil {
			return err
		}
		if err := tx.Messages().AddMentions(ctx, m, users, everyone); err != nil {
			return err
		}
		if len(fileIDs) > 0 {
			if err := file.Attach(ctx, tx, s.UserID, m.ID, fileIDs); err != nil {
				return err
			}
			// read it again: the row from the insert has no files yet
			if m, err = tx.Messages().Get(ctx, m.ID); err != nil {
				return err
			}
		}
		if rootID != 0 {
			if err := tx.Messages().Follow(ctx, rootID, m.ID, []int64{root.UserID}); err != nil {
				return err
			}
			if err := tx.Messages().FollowAndRead(ctx, rootID, m.UserID, m.ID); err != nil {
				return err
			}
		}
		if to, err = h.planNotify(ctx, tx, s.WorkspaceID, m, nil); err != nil {
			return err
		}
		if rootID == 0 {
			rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, channelID, m.ID)
			return err
		}
		if err := tx.Messages().BumpThread(ctx, m); err != nil {
			return err
		}
		// the root changed too: its reply count
		rev, err = tx.Messages().RecordChange(ctx, s.WorkspaceID, channelID, m.ID, rootID)
		return err
	})
	if errors.Is(err, store.ErrConflict) {
		// a retry running at the same time won; our seq went back with our rollback
		m, err = h.st.Messages().ByClientID(ctx, s.UserID, clientID)
		return m, 0, nil, err
	}
	return m, rev, to, err
}
