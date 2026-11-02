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
	errUrgentNotDM = errors.New("only a direct message can be urgent")
)

// send writes a message, tells the channel, and returns its rev, or 0 when
// nothing was written, and the session that shows the notification for each user.
// rootID 0 means a top level message, anything else a reply in that thread.
// A retry with the same client_id gets the first message back and writes nothing.
// env is the envelope of an encrypted dm message, nil for a plain one.
// urgent goes through the members' dnd, dms only.
func (h *Handler) send(ctx context.Context, s auth.Session, channelID, rootID int64, clientID, body string, fileIDs []int64, env []byte, https, urgent bool) (Message, int64, map[int64]int64, error) {
	return h.sendRef(ctx, s, channelID, rootID, clientID, body, fileIDs, env, https, urgent, 0, nil)
}

// sendRef is send with ref, the message a budgie reminder points at (0 for none),
// and guard, which runs inside the write transaction (nil for none).
func (h *Handler) sendRef(ctx context.Context, s auth.Session, channelID, rootID int64, clientID, body string, fileIDs []int64, env []byte, https, urgent bool, ref int64, guard func(tx store.Store) error) (Message, int64, map[int64]int64, error) {
	m, err := h.st.Messages().ByClientID(ctx, s.UserID, clientID)
	if err == nil {
		return h.retried(ctx, s, channelID, m)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return m, 0, nil, err
	}
	// checked here to turn a bad request away before the parse, and again in the transaction
	root, err := writable(ctx, h.st, s, channelID, rootID)
	if err != nil {
		return m, 0, nil, err
	}
	// parse before the transaction; nothing slow inside it or under the lock
	tree := markdown.Parse(body)
	users, everyone, here := markdown.Mentions(tree)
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
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	err = h.st.Tx(ctx, func(tx store.Store) error {
		// the writer queue can take seconds: a removal or a deleted root may have landed meanwhile
		if _, err := writable(ctx, tx, s, channelID, rootID); err != nil {
			return err
		}
		if guard != nil {
			if err := guard(tx); err != nil {
				return err
			}
		}
		if err := h.mayWrite(ctx, tx, s.WorkspaceID, channelID, s.UserID, env, https); err != nil {
			return err
		}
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
		if ref != 0 {
			if err := tx.Messages().SetRef(ctx, m.ID, ref); err != nil {
				return err
			}
			m.RefID = &ref
		}
		if env != nil {
			if m, err = h.seal(ctx, tx, s.UserID, m, env); err != nil {
				return err
			}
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
		if to, err = h.planNotify(ctx, tx, s.WorkspaceID, m, nil, urgent); err != nil {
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
		if m, err = h.st.Messages().ByClientID(ctx, s.UserID, clientID); err != nil {
			return m, 0, nil, err
		}
		return h.retried(ctx, s, channelID, m)
	}
	if err != nil {
		return m, 0, nil, err
	}
	h.publish(ctx, s.WorkspaceID, "message.new", rev, m.ID, to)
	if rootID != 0 {
		// the root changed too: its reply count
		h.publish(ctx, s.WorkspaceID, "message.updated", rev, rootID, nil)
	}
	return m, rev, to, nil
}

// retried gives a retry its first message only in the same channel and only
// while the user can still read it: someone removed must not see it change.
func (h *Handler) retried(ctx context.Context, s auth.Session, channelID int64, m Message) (Message, int64, map[int64]int64, error) {
	ok, err := h.st.Channels().CanRead(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
	if err == nil && (!ok || m.ChannelID != channelID) {
		err = errCannotWrite
	}
	if err != nil {
		return Message{}, 0, nil, err
	}
	return m, 0, nil, nil
}

// writable checks that the user may post in the channel and that rootID, when
// set, is a live top level message of it, which it returns.
func writable(ctx context.Context, st store.Store, s auth.Session, channelID, rootID int64) (Message, error) {
	var root Message
	ok, err := st.Channels().CanWrite(ctx, s.WorkspaceID, channelID, s.UserID)
	if err == nil && !ok {
		err = errCannotWrite
	}
	if err != nil || rootID == 0 {
		return root, err
	}
	root, err = st.Messages().Get(ctx, rootID)
	if errors.Is(err, store.ErrNotFound) || err == nil && (root.ChannelID != channelID || root.ParentID != nil || root.Deleted || root.Call != nil) {
		return root, errBadParent
	}
	return root, err
}
