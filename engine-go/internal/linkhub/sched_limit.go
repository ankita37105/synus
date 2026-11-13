package linkhub

import (
	"errors"
	"sync"
	"time"
)

// Per-node cap on new scheduled-run tasks: a node (or a stolen node token) cannot
// create unbounded task rows by sending schedule_run frames with fresh request ids.
const (
	scheduleRunsPerHour = 60
	scheduleLimitWindow = time.Hour
)

var errScheduleRateLimited = errors.New("too many scheduled runs from this node")

type scheduleCounter struct {
	start time.Time
	n     int
}

// scheduleLimiter is a fixed-window counter per node id, kept per Hub.
type scheduleLimiter struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*scheduleCounter
}

var scheduleLimiters sync.Map // *Hub -> *scheduleLimiter

func (h *Hub) schedLimiter() *scheduleLimiter {
	if v, ok := scheduleLimiters.Load(h); ok {
		return v.(*scheduleLimiter)
	}
	v, _ := scheduleLimiters.LoadOrStore(h, &scheduleLimiter{now: time.Now, m: map[string]*scheduleCounter{}})
	return v.(*scheduleLimiter)
}

// allow charges one new run to the node and reports whether it is within budget.
func (l *scheduleLimiter) allow(nodeID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	e := l.m[nodeID]
	if e == nil || now.Sub(e.start) >= scheduleLimitWindow {
		if e == nil && len(l.m) >= 4096 {
			for k, v := range l.m {
				if now.Sub(v.start) >= scheduleLimitWindow {
					delete(l.m, k)
				}
			}
			if len(l.m) >= 4096 {
				for k := range l.m {
					delete(l.m, k)
					break
				}
			}
		}
		e = &scheduleCounter{start: now}
		l.m[nodeID] = e
	}
	if e.n >= scheduleRunsPerHour {
		return false
	}
	e.n++
	return true
}
