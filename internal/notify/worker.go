package notify

import (
	"context"
	"log/slog"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Push is one notification for the push senders.
type Push struct {
	WS, UserID, ChannelID, RootID, MessageID int64
	Count                                    int // messages in this round
	Badge                                    int
	DM                                       bool
	Encrypted                                bool // the server cannot read it; the push says "New message"
	ChannelName                              string // empty for dms
	SenderName                               string
	Body                                     string // raw markdown
	Tokens                                   []Token
}

// Token is the push token of one mobile session.
type Token = model.Token

const batch = 100

// Worker sends pushes for jobs nobody read in time.
type Worker struct {
	st      store.Store
	now     func() time.Time
	devices func(user int64) []Device
	setting func(ws int64, key string) int // a notify.* setting
	send    func(ctx context.Context, p Push)
}

func NewWorker(st store.Store, now func() time.Time, devices func(user int64) []Device,
	setting func(ws int64, key string) int, send func(ctx context.Context, p Push)) *Worker {
	return &Worker{st: st, now: now, devices: devices, setting: setting, send: send}
}

// Run looks for due jobs every second until ctx ends, and drops old pushed jobs every minute.
// ponytail: no poke on insert; run_at is at least now + debounce, so the tick is soon enough
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for {
			done, err := w.Once(ctx)
			if err != nil {
				slog.Warn("notify worker failed", "err", err)
			}
			if err != nil || done < batch {
				break
			}
		}
		if n%60 == 0 {
			if err := w.dropOld(ctx); err != nil {
				slog.Warn("dropping old jobs failed", "err", err)
			}
		}
	}
}

func (w *Worker) sec(ws int64, key string) time.Duration {
	return time.Duration(w.setting(ws, key)) * time.Second
}

// Once handles one batch of due jobs and returns how many it took. The batch
// is one write transaction, so no other worker takes the same jobs. Pushes go
// out after commit, so a push that fails is lost rather than sent twice.
func (w *Worker) Once(ctx context.Context) (int, error) {
	now := w.now()
	// a look before the transaction: most seconds nothing is due, and an empty
	// write transaction still takes the writer lock
	if due, err := w.st.Notify().Due(ctx, now, 1); err != nil || len(due) == 0 {
		return 0, err
	}
	var send []model.DueJob
	var taken int
	err := w.st.Tx(ctx, func(tx store.Store) error {
		// read: the cursor passed the last message; a missing member or follow row
		// means the user left, which also ends the job
		jobs, err := tx.Notify().Due(ctx, now, batch)
		if err != nil {
			return err
		}
		taken = len(jobs)
		for _, j := range jobs {
			key := model.JobKey{UserID: j.UserID, ChannelID: j.ChannelID, RootID: j.RootID}
			_, active := Route(w.devices(j.UserID), w.sec(j.WS, "notify.route_idle_s"))
			state := JobState{Read: j.Read, Deleted: j.Deleted, Deactivated: j.Deactivated, DNDUntil: j.DNDUntil, CreatedAt: j.CreatedAt}
			ttl := time.Duration(w.setting(j.WS, "notify.job_ttl_h")) * time.Hour
			switch Decide(state, active, now, ttl) {
			case Drop:
				err = tx.Notify().Drop(ctx, key)
			case Wait:
				err = tx.Notify().Delay(ctx, key, now.Add(w.sec(j.WS, "notify.recheck_s")))
			case Send:
				err = tx.Notify().Pushed(ctx, key, now)
				send = append(send, j)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	// tokens and badges are read after commit, from a reader: the badge sums
	// over every channel and held the writer 0.5-1.3 s for 100 jobs
	for _, j := range send {
		p, err := buildPush(ctx, w.st, j)
		if err != nil {
			slog.Warn("push not sent", "user", j.UserID, "err", err)
			continue
		}
		w.send(ctx, p)
	}
	return taken, nil
}

// buildPush makes the push of a job with the tokens of the user's mobile sessions.
func buildPush(ctx context.Context, st store.Store, j model.DueJob) (Push, error) {
	tokens, err := st.Sessions().PushTokens(ctx, j.UserID)
	if err != nil {
		return Push{}, err
	}
	badge, err := st.Notify().Badge(ctx, j.UserID)
	return Push{WS: j.WS, UserID: j.UserID, ChannelID: j.ChannelID, RootID: j.RootID, MessageID: j.MessageID, Count: j.Count, Badge: badge,
		DM: j.DM, Encrypted: j.Encrypted, ChannelName: j.ChannelName, SenderName: j.SenderName, Body: j.Body, Tokens: tokens}, err
}

// dropOld deletes pushed jobs older than notify.job_ttl_h; nobody read them.
func (w *Worker) dropOld(ctx context.Context) error {
	workspaces, err := w.st.Workspaces().IDs(ctx)
	if err != nil {
		return err
	}
	for _, ws := range workspaces {
		cutoff := w.now().Add(-time.Duration(w.setting(ws, "notify.job_ttl_h")) * time.Hour)
		if err := w.st.Notify().DropOld(ctx, ws, cutoff); err != nil {
			return err
		}
	}
	return nil
}
