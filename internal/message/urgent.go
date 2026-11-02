package message

import (
	"sync"
	"time"
)

// urgentEvery is how often one sender can "notify anyway" in one dm.
const urgentEvery = 5 * time.Minute

// urgentLimit remembers the last urgent message per sender and dm.
// ponytail: in memory, a restart forgets it; fine for one instance
type urgentLimit struct {
	mu   sync.Mutex
	last map[[2]int64]time.Time
}

// take books an urgent message of sender in channel at now and returns 0, or
// returns how long to wait. Booking first keeps two at the same time from both going.
func (u *urgentLimit) take(sender, channel int64, now time.Time) time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	k := [2]int64{sender, channel}
	if wait := u.last[k].Add(urgentEvery).Sub(now); wait > 0 {
		return wait
	}
	if u.last == nil {
		u.last = map[[2]int64]time.Time{}
	}
	for k, t := range u.last {
		if now.Sub(t) >= urgentEvery {
			delete(u.last, k)
		}
	}
	u.last[k] = now
	return 0
}

// undo gives back the booking made at at; the message was not written.
func (u *urgentLimit) undo(sender, channel int64, at time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if k := [2]int64{sender, channel}; u.last[k].Equal(at) {
		delete(u.last, k)
	}
}
