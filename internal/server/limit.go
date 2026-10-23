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

// writeLimit gives each user a token bucket for writes: write.burst at once,
// then write.per_min a minute. It sits behind Require, so the session is known.
// ponytail: buckets live in memory per process; several servers would need a shared counter
type writeLimit struct {
	st  *settings.Store
	now func() time.Time

	mu    sync.Mutex
	users map[int64]*writeBucket
}

type writeBucket struct {
	tokens float64
	last   time.Time
}

func newWriteLimit(st *settings.Store) *writeLimit {
	return &writeLimit{st: st, now: time.Now, users: map[int64]*writeBucket{}}
}

func (l *writeLimit) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s := auth.FromContext(r.Context())
		if wait := l.take(s.WorkspaceID, s.UserID); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			httpx.Error(w, http.StatusTooManyRequests, "too_many_writes", "too many writes, slow down")
			return
		}
		next(w, r)
	}
}

// take uses one token of the user's bucket, or says how long until there is one.
func (l *writeLimit) take(ws, userID int64) time.Duration {
	burst := float64(settings.Get[int](l.st, ws, "write.burst"))
	rate := float64(settings.Get[int](l.st, ws, "write.per_min")) / 60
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
	b.tokens--
	return 0
}
