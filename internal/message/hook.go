package message

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"unicode/utf8"

	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// ErrHookClosed: the webhook's channel takes no more posts, or never could.
var ErrHookClosed = errors.New("the webhook's channel is archived, encrypted or a dm")

// WriteHook posts a webhook's message as its bot user, which is no member of the
// channel. Mentions in it are plain text. A body over message.max_chars is cut
// and ends in …: the sender cannot fix it, so dropping it would lose it.
func (h *Handler) WriteHook(ctx context.Context, ws, channel, user int64, body string) error {
	if max := settings.Get[int](h.settings, ws, "message.max_chars"); utf8.RuneCountInString(body) > max {
		cut, n := 0, 0
		for i := range body {
			if n == max-1 {
				cut = i
				break
			}
			n++
		}
		body = body[:cut] + "…"
	}
	id := make([]byte, 16)
	rand.Read(id)
	var err error
	h.locked(func() {
		var m Message
		var rev int64
		var to map[int64]int64
		err = h.st.Tx(ctx, func(tx store.Store) error {
			a, err := tx.Channels().Access(ctx, ws, channel, user)
			if err != nil {
				return err
			}
			if a.Kind == "dm" || a.Encrypted || a.Archived {
				return ErrHookClosed
			}
			if m, err = tx.Messages().InsertTop(ctx, ws, channel, user, hex.EncodeToString(id), body); err != nil {
				return err
			}
			if to, err = h.planNotify(ctx, tx, ws, m, nil, false); err != nil {
				return err
			}
			rev, err = tx.Messages().RecordChange(ctx, ws, channel, m.ID)
			return err
		})
		if err == nil {
			h.publish(ctx, "message.new", rev, m.ID, to)
		}
	})
	return err
}
