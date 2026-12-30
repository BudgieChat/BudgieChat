package notify

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/model"
	"github.com/budgiechat/budgiechat/store"
)

// Push is one notification for the push senders.
type Push struct {
	WS, UserID, ChannelID, RootID, MessageID int64
	Badge                                    int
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

	// Reminders fire every second next to the pushes; nil for none. Set it before Run.
	Reminders Reminders
	// Jobs are longer jobs by name, each for its own goroutine; main runs them
	Jobs map[string]func(ctx context.Context)
	// DNDRule is the rule of a dnd's mode in the workspace, nil for plain dnd.
	// Publish and Digest tell the user how many notifications a quiet phase
	// kept back: on the socket, and on the phones when away. Set them before Run.
	DNDRule func(ws int64, d *model.DND) Rule
	Publish func(users []int64, event map[string]any, notify map[int64]int64)
	Digest  func(ctx context.Context, ws, userID int64, count int)
}

// Reminders fires due reminders and drops old ones.
type Reminders interface {
	FireDue(ctx context.Context) error
	DropOldReminders(ctx context.Context) error
}

func NewWorker(st store.Store, now func() time.Time, devices func(user int64) []Device,
	setting func(ws int64, key string) int, send func(ctx context.Context, p Push)) *Worker {
	return &Worker{st: st, now: now, devices: devices, setting: setting, send: send}
}

// Run looks for due jobs and reminders every second until ctx ends, and drops old ones every minute.
// Reminders tick on their own goroutine: a push send can hang for minutes when the relay is down.
// ponytail: no poke on insert; run_at is at least now + debounce, so the tick is soon enough
func (w *Worker) Run(ctx context.Context) {
	if w.Reminders != nil {
		done := make(chan struct{})
		go func() {
			defer close(done)
			every(ctx, func(n int) { w.reminders(ctx, n) })
		}()
		defer func() { <-done }()
	}
	every(ctx, func(n int) {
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
	})
}

// every calls f each second with a tick count until ctx ends.
func every(ctx context.Context, f func(n int)) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		f(n)
	}
}

// reminders fires due reminders and drops old ones every minute. A panic is
// logged and the next tick goes on: main's restart guard does not see this goroutine.
func (w *Worker) reminders(ctx context.Context, n int) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("reminders panicked", "err", r)
		}
	}()
	if err := w.Reminders.FireDue(ctx); err != nil {
		slog.Warn("reminders failed", "err", err)
	}
	if n%60 == 0 {
		if err := w.Reminders.DropOldReminders(ctx); err != nil {
			slog.Warn("dropping old reminders failed", "err", err)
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
	digest := map[int64]model.DueJob{} // per user, Count summed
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
			quiet, breakAt := QuietAt(j.DND, now, w.rule(j.WS, j.DND))
			state := JobState{Read: j.Read, Deleted: j.Deleted, Deactivated: j.Deactivated, Urgent: j.Urgent, Held: j.Held,
				Quiet: quiet, CreatedAt: j.CreatedAt}
			ttl := time.Duration(w.setting(j.WS, "notify.job_ttl_h")) * time.Hour
			switch Decide(state, active, now, ttl) {
			case Drop:
				err = tx.Notify().Drop(ctx, key)
			case Hold:
				err = tx.Notify().Hold(ctx, key, breakAt)
			case Digest:
				// ponytail: a user's held jobs split over two batches give two digests; rare under 100 jobs
				err = tx.Notify().Drop(ctx, key)
				d := digest[j.UserID]
				d.UserID, d.WS, d.Count = j.UserID, j.WS, d.Count+j.Count
				digest[j.UserID] = d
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
	w.sendAll(ctx, send)
	for _, d := range digest {
		session, active := Route(w.devices(d.UserID), w.sec(d.WS, "notify.route_idle_s"))
		if w.Publish != nil {
			w.Publish([]int64{d.UserID}, map[string]any{"type": "dnd.digest", "count": d.Count}, map[int64]int64{d.UserID: session})
		}
		if !active && w.Digest != nil {
			w.Digest(ctx, d.WS, d.UserID, d.Count)
		}
	}
	return taken, nil
}

// pushers is how many users get their pushes at once. A push waits on the relay
// and Apple or Google, so one at a time leaves the last of a busy channel tens of seconds behind.
const pushers = 32

// sendAll sends the pushes of a batch, users side by side. One user's pushes go one
// after another, in job order: each carries the badge, and an older one landing
// last would set the phone's count back.
func (w *Worker) sendAll(ctx context.Context, jobs []model.DueJob) {
	byUser := map[int64][]model.DueJob{}
	var users []int64
	for _, j := range jobs {
		if _, ok := byUser[j.UserID]; !ok {
			users = append(users, j.UserID)
		}
		byUser[j.UserID] = append(byUser[j.UserID], j)
	}
	slots := make(chan struct{}, pushers)
	var wg sync.WaitGroup
	for _, u := range users {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			// a panic here would take the process down: the caller's guard does not see this goroutine
			defer func() {
				if r := recover(); r != nil {
					slog.Error("push panicked", "user", u, "err", r)
				}
			}()
			for _, j := range byUser[u] {
				// tokens and badges are read after commit, from a reader: the badge sums
				// over every channel and held the writer 0.5-1.3 s for 100 jobs
				p, err := buildPush(ctx, w.st, j)
				if err != nil {
					slog.Warn("push not sent", "user", j.UserID, "err", err)
					continue
				}
				w.send(ctx, p)
			}
		})
	}
	wg.Wait()
}

func (w *Worker) rule(ws int64, d *model.DND) Rule {
	if w.DNDRule == nil {
		return nil
	}
	return w.DNDRule(ws, d)
}

// buildPush makes the push of a job with the tokens of the user's mobile sessions.
func buildPush(ctx context.Context, st store.Store, j model.DueJob) (Push, error) {
	tokens, err := st.Sessions().PushTokens(ctx, j.UserID)
	if err != nil {
		return Push{}, err
	}
	badge, err := st.Notify().Badge(ctx, j.UserID)
	return Push{WS: j.WS, UserID: j.UserID, ChannelID: j.ChannelID, RootID: j.RootID, MessageID: j.MessageID, Badge: badge,
		Tokens: tokens}, err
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
