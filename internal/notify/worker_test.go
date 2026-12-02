package notify

import (
	"context"
	"testing"
	"time"

	"database/sql"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/budgiechat/budgiechat/internal/store/sqlite"
	"github.com/budgiechat/budgiechat/internal/testdb"
	"github.com/budgiechat/budgiechat/model"
)

// world is a channel with ada (the writer) and bob, one message in it, and a
// worker with a fake clock, fake devices and a fake push sender.
type world struct {
	t                  *testing.T
	db                 *sqlite.Store
	w                  *Worker
	now                time.Time
	bobDevices         []Device
	sent               []Push
	ws, bob, ch, msgID int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	db := testdb.New(t)
	ws, ada := testdb.Seed(t, db)
	x := &world{t: t, db: db, ws: ws, now: time.Now()}
	q := db.DB()
	// small fixed ids: generated ids are far above them
	err := q.QueryRowContext(ctx, `INSERT INTO users (id, workspace_id, email, display_name, password_hash, role)
		VALUES (1, ?, 'bob@x.co', 'Bob', 'x', 'member') RETURNING id`, ws).Scan(&x.bob)
	if err == nil {
		err = q.QueryRowContext(ctx, `INSERT INTO channels (id, workspace_id, kind, name, created_by, last_seq)
			VALUES (1, ?, 'public', 'general', ?, 1) RETURNING id`, ws, ada).Scan(&x.ch)
	}
	if err == nil {
		_, err = q.ExecContext(ctx, `INSERT INTO channel_members (channel_id, user_id, notify_level)
			VALUES (?1, ?2, 'all'), (?1, ?3, 'all')`, x.ch, ada, x.bob)
	}
	if err == nil {
		err = q.QueryRowContext(ctx, `INSERT INTO messages (id, workspace_id, channel_id, user_id, seq, client_id, body)
			VALUES (1, ?, ?, ?, 1, randomblob(16), 'lunch?') RETURNING id`, ws, x.ch, ada).Scan(&x.msgID)
	}
	if err == nil {
		_, err = q.ExecContext(ctx, `INSERT INTO sessions (id, user_id, token_hash, platform, push_token)
			VALUES (1, ?1, 'phone', 'ios', 'apns-token'), (2, ?1, 'mac', 'macos', NULL)`, x.bob)
	}
	if err != nil {
		t.Fatal(err)
	}
	defaults := map[string]int{"notify.route_idle_s": 120, "notify.recheck_s": 60, "notify.job_ttl_h": 24}
	x.w = NewWorker(db, func() time.Time { return x.now },
		func(user int64) []Device {
			if user == x.bob {
				return x.bobDevices
			}
			return nil
		},
		func(_ int64, key string) int { return defaults[key] },
		func(_ context.Context, p Push) { x.sent = append(x.sent, p) })
	return x
}

// job is what the message transaction writes for bob, due after wait.
func (x *world) job(wait time.Duration) {
	x.t.Helper()
	err := x.db.Notify().UpsertJobs(context.Background(), []Job{{UserID: x.bob, ChannelID: x.ch, MessageID: x.msgID, RunAt: x.now.Add(wait)}})
	if err != nil {
		x.t.Fatal(err)
	}
}

// at moves the clock and runs the worker once.
func (x *world) at(d time.Duration) int {
	x.t.Helper()
	x.now = x.now.Add(d)
	n, err := x.w.Once(context.Background())
	if err != nil {
		x.t.Fatal(err)
	}
	return n
}

func (x *world) state() string {
	var s string
	err := x.db.DB().QueryRow("SELECT state FROM notify_jobs WHERE user_id = ?", x.bob).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return "gone"
	}
	return s
}

var atDesk = []Device{{Session: 2, Idle: 5 * time.Second}}

func TestReadOnDesktopNoPush(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	x.bobDevices = atDesk
	x.job(2 * time.Minute)
	if x.at(time.Minute) != 0 {
		t.Fatal("job taken before run_at")
	}
	x.db.DB().Exec("UPDATE channel_members SET last_read_seq = 1 WHERE user_id = ?", x.bob)
	x.at(time.Minute + time.Second)
	if x.state() != "gone" || len(x.sent) != 0 {
		t.Fatalf("state %s, pushes %d", x.state(), len(x.sent))
	}
}

func TestAwayPushAfterDebounce(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	x.job(10 * time.Second)
	x.at(11 * time.Second)
	if x.state() != "pushed" || len(x.sent) != 1 {
		t.Fatalf("state %s, pushes %d", x.state(), len(x.sent))
	}
	p := x.sent[0]
	if p.MessageID != x.msgID ||
		len(p.Tokens) != 1 || p.Tokens[0].Value != "apns-token" || p.Tokens[0].Platform != "ios" {
		t.Fatalf("push: %+v", p)
	}
}

func TestAtDeskWaitsThenPushes(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	x.bobDevices = atDesk
	x.job(2 * time.Minute)
	x.at(2*time.Minute + time.Second) // still at the desk: try again after recheck
	if x.state() != "pending" || len(x.sent) != 0 {
		t.Fatalf("at the desk: state %s, pushes %d", x.state(), len(x.sent))
	}
	if x.at(30*time.Second) != 0 {
		t.Fatal("job taken before recheck")
	}
	x.bobDevices = nil // bob left the desk
	x.at(31 * time.Second)
	if x.state() != "pushed" || len(x.sent) != 1 {
		t.Fatalf("after leaving: state %s, pushes %d", x.state(), len(x.sent))
	}
}

// A dnd mode's break shows the digest on the device in use; the phone gets it only
// when the user is away.
func TestDigestPushOnlyWhenAway(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	var shown, pushed int
	x.w.Publish = func([]int64, map[string]any, map[int64]int64) { shown++ }
	x.w.Digest = func(context.Context, int64, int64, int) { pushed++ }
	held := func() {
		x.job(0)
		if _, err := x.db.DB().Exec("UPDATE notify_jobs SET held = 1 WHERE user_id = ?", x.bob); err != nil {
			t.Fatal(err)
		}
	}

	x.bobDevices = atDesk
	held()
	x.at(time.Second)
	if shown != 1 || pushed != 0 {
		t.Fatalf("at the desk: shown %d, pushed %d", shown, pushed)
	}
	x.bobDevices = nil
	held()
	x.at(time.Second)
	if shown != 2 || pushed != 1 {
		t.Fatalf("away: shown %d, pushed %d", shown, pushed)
	}
}

func TestWorkerDrops(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	x := newWorld(t)

	// bob leaves the channel: nothing to tell him
	x.job(0)
	x.db.DB().Exec("DELETE FROM channel_members WHERE user_id = ?", x.bob)
	x.at(time.Second)
	if x.state() != "gone" || len(x.sent) != 0 {
		t.Fatalf("after leaving: %s", x.state())
	}

	// a pushed job ends after the ttl
	x.db.DB().Exec("INSERT INTO channel_members (channel_id, user_id, notify_level) VALUES (?, ?, 'all')", x.ch, x.bob)
	x.job(0)
	x.at(time.Second)
	if x.state() != "pushed" {
		t.Fatalf("state %s", x.state())
	}
	x.now = x.now.Add(25 * time.Hour)
	if err := x.w.dropOld(ctx); err != nil || x.state() != "gone" {
		t.Fatalf("after ttl: %s %v", x.state(), err)
	}
}

func TestRunSendsDueJobs(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	x.w.now = time.Now // the real clock: the job is due now
	x.job(0)
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	x.w.Run(ctx) // one tick a second
	if x.state() != "pushed" || len(x.sent) != 1 {
		t.Fatalf("state %s, pushes %d", x.state(), len(x.sent))
	}
}

type fakeReminders struct{ fired, dropped atomic.Int32 }

func (f *fakeReminders) FireDue(context.Context) error {
	f.fired.Add(1)
	return errors.New("boom") // logged, the loop goes on
}

func (f *fakeReminders) DropOldReminders(context.Context) error {
	f.dropped.Add(1)
	return errors.New("boom")
}

func TestRunFiresReminders(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	r := &fakeReminders{}
	x.w.Reminders = r
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	x.w.Run(ctx)
	if r.fired.Load() != 2 || r.dropped.Load() != 1 {
		t.Fatalf("fired %d, dropped %d", r.fired.Load(), r.dropped.Load())
	}
}

// A push that hangs (relay down) does not hold reminders back.
func TestRemindersNotBehindPushes(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	x.w.now = time.Now
	x.w.send = func(ctx context.Context, _ Push) { <-ctx.Done() }
	r := &fakeReminders{}
	x.w.Reminders = r
	x.job(0)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { x.w.Run(ctx); close(done) }()
	time.Sleep(2500 * time.Millisecond)
	fired := r.fired.Load()
	cancel()
	<-done
	if fired < 1 {
		t.Fatalf("reminders fired %d times while a push hung", fired)
	}
}

// Users get their pushes side by side, at most pushers at once; one user's go
// one after another, in job order, so an older badge never lands last.
func TestSendAllParallelPerUserInOrder(t *testing.T) {
	t.Parallel()
	x := newWorld(t)
	var mu sync.Mutex
	got := map[int64][]int64{}
	var inFlight atomic.Int32
	// the first pushers sends wait until all of them are in: that only happens side by side
	full := make(chan struct{})
	var fill sync.Once
	x.w.send = func(_ context.Context, p Push) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		if n > pushers {
			t.Errorf("%d pushes at once, want at most %d", n, pushers)
		}
		if n == pushers {
			fill.Do(func() { close(full) })
		}
		mu.Lock()
		// a negative id is a push still going: two of one user at once breaks the order
		if l := got[p.UserID]; len(l) > 0 && l[len(l)-1] < 0 {
			t.Errorf("user %d got two pushes at once", p.UserID)
		}
		got[p.UserID] = append(got[p.UserID], -p.MessageID)
		mu.Unlock()
		select {
		case <-full:
		case <-time.After(5 * time.Second):
			t.Errorf("never %d pushes at once", pushers)
			fill.Do(func() { close(full) })
		}
		time.Sleep(time.Millisecond)
		mu.Lock()
		l := got[p.UserID]
		l[len(l)-1] = p.MessageID
		mu.Unlock()
	}
	var jobs []model.DueJob
	for m := int64(1); m <= 3; m++ {
		for u := int64(100); u < 140; u++ {
			jobs = append(jobs, model.DueJob{WS: x.ws, UserID: u, ChannelID: x.ch, MessageID: m})
		}
	}
	x.w.sendAll(context.Background(), jobs)
	if len(got) != 40 {
		t.Fatalf("%d users got pushes", len(got))
	}
	for u, ms := range got {
		if !slices.Equal(ms, []int64{1, 2, 3}) {
			t.Errorf("user %d got %v", u, ms)
		}
	}
}
