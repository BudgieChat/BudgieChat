package message

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/channel"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

const (
	maxAhead     = 366 * 24 * time.Hour // how far ahead a reminder can be
	keepClosed   = 30 * 24 * time.Hour  // sent and done reminders stay this long
	reminderPage = 50                   // due reminders per tick
)

var (
	errTooManyReminders = errors.New("too many reminders")
	errStale            = errors.New("reminder changed while it was sent")
)

// CreateReminder is POST /api/reminders {"message_id": "12", "remind_at": "2026-10-31T06:00:00Z"}.
// The client works out "tomorrow 9:00" in the user's time zone and sends utc.
func (h *Handler) CreateReminder(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	var req struct {
		MessageID httpx.ID  `json:"message_id"`
		RemindAt  time.Time `json:"remind_at"`
	}
	if !httpx.Decode(w, r, &req) {
		return
	}
	now := time.Now()
	if !req.RemindAt.After(now) || req.RemindAt.After(now.Add(maxAhead)) {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "remind_at must be in the future and at most a year ahead")
		return
	}
	ctx := r.Context()
	var rem model.Reminder
	err := h.st.Tx(ctx, func(tx store.Store) error {
		m, err := tx.Messages().Get(ctx, int64(req.MessageID))
		if err == nil && (m.Deleted || m.Call != nil) {
			err = errNotFound
		}
		if err != nil {
			return err
		}
		ok, err := tx.Channels().CanRead(ctx, s.WorkspaceID, m.ChannelID, s.UserID)
		if err == nil && !ok {
			err = errNotFound
		}
		if err != nil {
			return err
		}
		n, err := tx.Reminders().CountPending(ctx, s.UserID)
		if err != nil {
			return err
		}
		if n >= settings.Get[int](h.settings, s.WorkspaceID, "reminder.max_pending") {
			return errTooManyReminders
		}
		rem, err = tx.Reminders().Create(ctx, s.UserID, m.ID, req.RemindAt.UTC())
		return err
	})
	if errors.Is(err, errTooManyReminders) {
		httpx.Error(w, http.StatusConflict, "too_many_reminders", "you have too many pending reminders")
		return
	}
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, rem)
}

// ListReminders is GET /api/reminders?state=open|done.
func (h *Handler) ListReminders(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	state := r.URL.Query().Get("state")
	if state != "" && state != "open" && state != "done" {
		httpx.Error(w, http.StatusBadRequest, "invalid_input", "state must be open or done")
		return
	}
	list, err := h.st.Reminders().List(r.Context(), s.UserID, state == "done")
	if err != nil {
		fail(w, r, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"reminders": list})
}

// DoneReminder is POST /api/reminders/{id}/done; a pending one never fires then.
func (h *Handler) DoneReminder(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	if err := h.st.Reminders().Done(r.Context(), s.UserID, id, time.Now()); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteReminder is DELETE /api/reminders/{id}.
func (h *Handler) DeleteReminder(w http.ResponseWriter, r *http.Request) {
	s := auth.FromContext(r.Context())
	id, ok := httpx.PathID(w, r, "id")
	if !ok {
		return
	}
	if err := h.st.Reminders().Delete(r.Context(), s.UserID, id); err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// FireDue posts the reminders whose time came into each user's budgie dm.
// The client_id comes from the reminder id: after a crash between the post and
// MarkSent the next tick finds the message and does not post it again.
func (h *Handler) FireDue(ctx context.Context) error {
	now := time.Now()
	due, err := h.st.Reminders().Due(ctx, now, reminderPage)
	if err != nil {
		return err
	}
	for _, r := range due {
		// ponytail: one that keeps failing is tried every tick; add an attempt count if it shows up in logs
		if err := h.fire(ctx, r, now); err != nil {
			slog.Warn("reminder not sent", "id", r.ID, "err", err)
		}
	}
	return nil
}

// DropOldReminders deletes sent and done reminders older than a month.
func (h *Handler) DropOldReminders(ctx context.Context) error {
	return h.st.Reminders().DropOld(ctx, time.Now().Add(-keepClosed))
}

func (h *Handler) fire(ctx context.Context, r model.DueReminder, now time.Time) error {
	if r.Deactivated {
		return h.st.Reminders().Drop(ctx, r.ID)
	}
	body, ref, err := reminderText(ctx, h.st, r)
	if err != nil {
		return err
	}
	bot, err := h.st.Users().Bot(ctx, r.WS)
	if err != nil {
		return err
	}
	key, ids, _ := channel.DMKey(bot.ID, []int64{r.UserID}, 2)
	dm, created, err := h.st.Channels().OpenDM(ctx, r.WS, key, bot.ID, ids)
	if err != nil {
		return err
	}
	if created {
		// a client that was open before the bot existed does not know it
		h.hub.ToUsers([]int64{r.UserID}, map[string]any{"type": "user.updated", "user": bot})
		h.hub.ToUsers([]int64{r.UserID}, map[string]any{"type": "channel.updated", "channel_id": fmt.Sprint(dm)})
	}
	// in the same transaction as the post: still pending, the user still active,
	// and the text still true. Otherwise nothing is posted and the next tick looks again.
	guard := func(tx store.Store) error {
		u, err := tx.Users().Get(ctx, r.UserID)
		if err != nil {
			return err
		}
		again, ref2, err := reminderText(ctx, tx, r)
		if err != nil {
			return err
		}
		if u.Deactivated || again != body || ref2 != ref {
			return errStale
		}
		if err := tx.Reminders().MarkSent(ctx, r.ID, now); errors.Is(err, store.ErrNotFound) {
			return errStale // closed or cancelled meanwhile
		} else if err != nil {
			return err
		}
		return nil
	}
	s := auth.Session{UserID: bot.ID, WorkspaceID: r.WS, Role: "member"}
	_, rev, _, err := h.sendRef(ctx, s, dm, 0, reminderClientID(r.ID), body, nil, nil, false, false, ref, guard)
	if errors.Is(err, errStale) {
		return nil
	}
	if err != nil {
		return err
	}
	if rev == 0 {
		// the message was already there (a database put back from before the
		// mark): nothing was written, so mark it now
		if err := h.st.Reminders().MarkSent(ctx, r.ID, now); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	return nil
}

// reminderText says where the message is, never what it says: an encrypted
// one has no text here, and the client shows it from ref.
func reminderText(ctx context.Context, st store.Store, r model.DueReminder) (string, int64, error) {
	m, err := st.Messages().Get(ctx, r.MessageID)
	if errors.Is(err, store.ErrNotFound) || err == nil && m.Deleted {
		return "Reminder: the message was deleted.", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	a, err := st.Channels().Access(ctx, r.WS, m.ChannelID, r.UserID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", 0, err
	}
	if err != nil || a.Kind != "public" && !a.Member {
		return "Reminder: you no longer have access to that message.", 0, nil
	}
	from := "you"
	if m.UserID != r.UserID {
		names, err := st.Users().Names(ctx, r.WS, []int64{m.UserID})
		if err != nil {
			return "", 0, err
		}
		from = names[m.UserID]
	}
	where := "a direct message"
	if a.Kind != "dm" {
		where = "#" + a.Name
	}
	if m.ParentID != nil {
		where = "a thread in " + where
	}
	return fmt.Sprintf("Reminder: a message from %s in %s", from, where), m.ID, nil
}

// reminderClientID is a uuid made from the reminder id, the same every time.
// The id's top 16 bits go in the second group, the low 48 in the last one.
func reminderClientID(id int64) string {
	return fmt.Sprintf("00000000-%04x-4000-8000-%012x", uint64(id)>>48, uint64(id)&(1<<48-1))
}
