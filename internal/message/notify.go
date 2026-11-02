package message

import (
	"context"
	"time"

	"github.com/budgiechat/budgiechat/internal/notify"
	"github.com/budgiechat/budgiechat/internal/settings"
	"github.com/budgiechat/budgiechat/store"
)

// planNotify runs eligibility and routing for a written message inside its
// transaction, upserts the push jobs, and returns the session that shows the
// notification for each user. only limits it to some users (new mentions of an edit).
// urgent goes through dnd; only a dm can be urgent.
func (h *Handler) planNotify(ctx context.Context, tx store.Store, ws int64, m Message, only []int64, urgent bool) (map[int64]int64, error) {
	var root int64
	if m.ParentID != nil {
		root = *m.ParentID
	}
	recipients, dm, err := tx.Notify().Recipients(ctx, m.ChannelID, m.ID, root, only)
	if err != nil {
		return nil, err
	}
	if urgent && !dm {
		return nil, errUrgentNotDM
	}
	if dm && root != 0 {
		// a dm notifies everyone of every reply, so everyone follows its threads:
		// the push job, the read cursor and thread_unread all need a follow row
		var ids []int64
		for _, r := range recipients {
			if !r.Follows && r.UserID != m.UserID {
				ids = append(ids, r.UserID)
			}
		}
		if len(ids) > 0 {
			if err := tx.Messages().Follow(ctx, root, m.ID, ids); err != nil {
				return nil, err
			}
		}
	}
	sec := func(key string) time.Duration {
		return time.Duration(settings.Get[int](h.settings, ws, key)) * time.Second
	}
	routeIdle, escalate, debounce := sec("notify.route_idle_s"), sec("notify.escalate_after_s"), sec("notify.debounce_s")

	now := time.Now()
	msg := notify.Message{SenderID: m.UserID, DM: dm, Reply: root != 0, Urgent: urgent}
	focus := notify.Focus(h.license.Focus(ws))
	to := map[int64]int64{}
	var jobs []notify.Job
	for _, r := range recipients {
		if !notify.Eligible(msg, r) {
			continue
		}
		quiet, breakAt := notify.QuietAt(r.DND, now, focus)
		if urgent {
			quiet = notify.Loud
		}
		if quiet == notify.Mute {
			continue
		}
		if quiet == notify.Hush {
			// nothing shows now; the job waits for the break's digest
			jobs = append(jobs, notify.Job{UserID: r.UserID, ChannelID: m.ChannelID, RootID: root, MessageID: m.ID,
				RunAt: breakAt, Held: true})
			continue
		}
		var devices []notify.Device
		for _, d := range h.hub.Devices(r.UserID) {
			devices = append(devices, notify.Device{Session: d.Session, Mobile: d.Mobile, Locked: d.Locked, Foreground: d.Foreground, Idle: d.Idle})
		}
		session, active := notify.Route(devices, routeIdle)
		if session != 0 {
			to[r.UserID] = session
		}
		jobs = append(jobs, notify.Job{UserID: r.UserID, ChannelID: m.ChannelID, RootID: root, MessageID: m.ID,
			RunAt: notify.RunAt(now, active, escalate, debounce), Urgent: urgent})
	}
	return to, tx.Notify().UpsertJobs(ctx, jobs)
}
