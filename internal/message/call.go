package message

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// callLineWithin is how long writing a call's line may take once its turn has come.
// The wait for that turn is free: nobody waits for the line, and a busy server is
// when it would otherwise be lost.
var callLineWithin = 10 * time.Second

// DMSize says how many people a dm has, 0 for a channel.
func (h *Handler) DMSize(ctx context.Context, ws, channel, user int64) (int, error) {
	a, err := h.st.Channels().Access(ctx, ws, channel, user)
	if err != nil || a.Kind != "dm" {
		return 0, err
	}
	members, err := h.st.Channels().MemberIDs(ctx, channel)
	return len(members), err
}

// WriteCall writes a call's line. A started or missed line notifies like a message;
// an ended one drops the pushes still waiting on the call. No write rule of the
// channel applies: the call ran, and an encrypted dm gets no text from it.
func (h *Handler) WriteCall(ctx context.Context, ws, channel int64, line model.CallLine) error {
	raw, err := json.Marshal(line)
	if err != nil {
		return err
	}
	h.locked(func() {
		ctx, cancel := context.WithTimeout(ctx, callLineWithin)
		defer cancel()
		var m Message
		var rev int64
		var to map[int64]int64
		err = h.st.Tx(ctx, func(tx store.Store) error {
			var err error
			notifies := line.Missed || line.Event == "started"
			if m, err = tx.Messages().InsertCall(ctx, ws, channel, line.By, string(raw), notifies); err != nil {
				return err
			}
			if line.Event == "ended" {
				if err = tx.Notify().DropCallPending(ctx, channel); err != nil {
					return err
				}
			}
			if notifies {
				if to, err = h.planNotify(ctx, tx, ws, m, nil, false); err != nil {
					return err
				}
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

// callLineFailed writes the answer to a change of a call's line, which stays as the
// server wrote it; false for any other message.
func callLineFailed(w http.ResponseWriter, m Message) bool {
	if m.Call == nil {
		return false
	}
	httpx.Error(w, http.StatusBadRequest, "invalid_input", "a call line cannot change")
	return true
}
