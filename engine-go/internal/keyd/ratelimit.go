package keyd

import (
	"sync"
	"time"
)

// limiter is a fixed-window counter set (KEYD.md 4.3). The clock is injected
// so tests do not sleep.
type limiter struct {
	mu  sync.Mutex
	now func() time.Time
	w   map[string]*window
}

type window struct {
	start time.Time
	n     int
}

func newLimiter(now func() time.Time) *limiter {
	return &limiter{now: now, w: map[string]*window{}}
}

// allow counts one event for key; ok is false once limit events happened in
// the current window of length per, retry is then the time until it resets.
func (l *limiter) allow(key string, limit int, per time.Duration) (ok bool, retry time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.now()
	w := l.w[key]
	if w == nil || t.Sub(w.start) >= per {
		if len(l.w) > 20000 { // bounded: drop long-expired windows
			for k, v := range l.w {
				if t.Sub(v.start) >= time.Hour {
					delete(l.w, k)
				}
			}
		}
		w = &window{start: t}
		l.w[key] = w
	}
	if w.n >= limit {
		return false, w.start.Add(per).Sub(t)
	}
	w.n++
	return true, 0
}

// Operation ceilings (KEYD.md 4.3): per user, then across all users.
const (
	perUserOpsPerSec = 20
	globalOpsPerSec  = 200
)
