package user

import (
	"context"
	"hash/maphash"
	"sync"
	"time"
)

const limitWindow = 15 * time.Minute

// one ip may fail this many times the per email limit, over every email
const ipLimitFactor = 5

// loginBuckets is how many counts a limiter keeps, about 12 MB however many
// keys come. A key falls into a bucket by a hash with a secret seed, so nobody
// can pick a key that lands on a victim's. Nothing is evicted: two keys in one
// bucket both count toward its limit, so a flood of keys makes the limiter
// stricter, never forgetful. The first key of a window owns the bucket; a reset
// clears only the owner's count.
const loginBuckets = 1 << 19

// limiter counts failed logins per key in fixed 15 minute windows.
// ponytail: memory only, so a restart clears it; fine for one instance
type limiter struct {
	mu    sync.Mutex
	seed  maphash.Seed
	fails []window
}

type window struct {
	tag        uint64 // the owner's hash
	start      int64  // unix seconds
	own, other int32  // fails of the owner, and of keys that share the bucket
}

func newLimiter(size int) *limiter {
	return &limiter{seed: maphash.MakeSeed(), fails: make([]window, size)}
}

// at is the key's bucket, started anew when its window is over, and the key's hash.
func (l *limiter) at(key string, now time.Time) (*window, uint64) {
	h := maphash.String(l.seed, key)
	w := &l.fails[h%uint64(len(l.fails))]
	if now.Unix()-w.start >= int64(limitWindow/time.Second) {
		*w = window{tag: h, start: now.Unix()}
	}
	return w, h
}

// take counts an attempt before it runs, in one step with the check, so many
// attempts sent at once cannot all pass a limit that only counts afterwards.
// false, uncounted, when the key is at max already.
func (l *limiter) take(key string, max int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, h := l.at(key, now)
	if int(w.own)+int(w.other) >= max {
		return false
	}
	if w.tag == h {
		w.own++
	} else {
		w.other++
	}
	return true
}

// refund takes back one attempt of the key that take counted and that turned
// out right; others' attempts stay.
func (l *limiter) refund(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w, h := l.at(key, now); w.tag == h && w.own > 0 {
		w.own--
	} else if w.tag != h && w.other > 0 {
		w.other--
	}
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if w, h := l.at(key, time.Now()); w.tag == h {
		w.own = 0
	}
}

// sem caps how many of a heavy job run at once.
type sem chan struct{}

func newSem(n int) sem { return make(sem, max(1, n)) }

func (s sem) acquire(ctx context.Context) bool {
	select {
	case s <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s sem) release() { <-s }
