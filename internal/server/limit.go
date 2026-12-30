package server

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/budgiechat/budgiechat/internal/auth"
	"github.com/budgiechat/budgiechat/internal/httpx"
	"github.com/budgiechat/budgiechat/internal/settings"
)

// writeLimit gives each user a token bucket for writes: burst at once, then
// perMin a minute. It sits behind Require, so the session is known.
// ponytail: buckets live in memory per process; several servers would need a shared counter
type writeLimit struct {
	limits func(ws int64) (burst, perMin int)
	now    func() time.Time

	mu    sync.Mutex
	users map[int64]*writeBucket
}

type writeBucket struct {
	tokens float64
	last   time.Time
}

// newWriteLimit is the message bucket: write.burst, then write.per_min.
func newWriteLimit(st *settings.Store) *writeLimit {
	limits := func(ws int64) (int, int) {
		return settings.Get[int](st, ws, "write.burst"), settings.Get[int](st, ws, "write.per_min")
	}
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

// newReadLimit is the bucket for read cursors and channel prefs: clients send
// them often, so it is larger and apart from the message bucket.
func newReadLimit() *writeLimit {
	limits := func(int64) (int, int) { return 60, 600 }
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

// newAccountLimit is the bucket for what asks for the password again: deleting
// an account and exporting its data. Each one counts a user's messages first.
func newAccountLimit() *writeLimit {
	limits := func(int64) (int, int) { return 20, 10 }
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

// newReportLimit is the bucket for reports; each one messages every admin.
func newReportLimit() *writeLimit {
	limits := func(int64) (int, int) { return 10, 1 }
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

// newHookLimit is the bucket of each webhook, keyed by its id: webhook.per_s at
// once and a second after that.
// ponytail: buckets of deleted webhooks stay until restart; evict idle ones if many come and go
func newHookLimit(st *settings.Store) *writeLimit {
	limits := func(ws int64) (int, int) {
		n := settings.Get[int](st, ws, "webhook.per_s")
		return n, n * 60
	}
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

// newBadSigLimit counts bad signatures of a webhook and address: 30 at once (a
// sender's posts in flight hold one each), then 10 a minute.
func newBadSigLimit() *writeLimit {
	limits := func(int64) (int, int) { return 30, 10 }
	return &writeLimit{limits: limits, now: time.Now, users: map[int64]*writeBucket{}}
}

func (l *writeLimit) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := auth.FromContext(r.Context())
		if wait := l.take(s.WorkspaceID, s.UserID); wait > 0 {
			tooMany(w, wait)
			return
		}
		next(w, r)
	}
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	httpx.Error(w, http.StatusTooManyRequests, "too_many_writes", "too many writes, slow down")
}

// take uses one token of the user's bucket, or says how long until there is one.
func (l *writeLimit) take(ws, userID int64) time.Duration { return l.use(ws, userID, true) }

// wait is take that keeps the token: a request is turned away before its body is
// read, and only one that passes its checks pays.
func (l *writeLimit) wait(ws, userID int64) time.Duration { return l.use(ws, userID, false) }

// give returns a token that take spent.
func (l *writeLimit) give(ws, userID int64) {
	n, _ := l.limits(ws)
	l.mu.Lock()
	defer l.mu.Unlock()
	if b := l.users[userID]; b != nil {
		b.tokens = min(float64(n), b.tokens+1)
	}
}

func (l *writeLimit) use(ws, userID int64, spend bool) time.Duration {
	n, perMin := l.limits(ws)
	burst, rate := float64(n), float64(perMin)/60
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.users[userID]
	if b == nil {
		b = &writeBucket{tokens: burst, last: now}
		l.users[userID] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.last).Seconds()*rate)
	b.last = now
	if b.tokens < 1 {
		return time.Duration((1 - b.tokens) / rate * float64(time.Second))
	}
	if spend {
		b.tokens--
	}
	return 0
}
