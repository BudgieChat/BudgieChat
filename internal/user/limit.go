package user

import (
	"sync"
	"time"
)

const limitWindow = 15 * time.Minute

// limiter counts failed logins per key in fixed 15 minute windows.
// ponytail: memory only, so a restart clears it; fine for one instance
type limiter struct {
	mu    sync.Mutex
	fails map[string]window
	swept time.Time
}

type window struct {
	start time.Time
	n     int
}

func newLimiter() *limiter { return &limiter{fails: map[string]window{}} }

func (l *limiter) blocked(key string, max int, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.fails[key]
	return now.Sub(w.start) < limitWindow && w.n >= max
}

func (l *limiter) fail(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.swept) > limitWindow {
		for k, w := range l.fails {
			if now.Sub(w.start) >= limitWindow {
				delete(l.fails, k)
			}
		}
		l.swept = now
	}
	w := l.fails[key]
	if now.Sub(w.start) >= limitWindow {
		w = window{start: now}
	}
	w.n++
	l.fails[key] = w
}

func (l *limiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, key)
}
