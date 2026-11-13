package httpapi

import (
	"sync"
	"time"
)

// Per-node caps on POST /api/node/files, on top of the owner's storage quota: a
// compromised node cannot fill the owner's quota or the disk in one burst.
const (
	nodeFilesPerHour  = 120
	nodeFilesDayBytes = 200 << 20
	nodeFilesDay      = 24 * time.Hour
)

type nodeByteDay struct {
	start time.Time
	bytes int64
}

// nodeByteBudget is a per-node rolling-day byte counter (in memory, per server).
type nodeByteBudget struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*nodeByteDay
}

var (
	nodeFileLimiters sync.Map // *server -> Limiter
	nodeFileBudgets  sync.Map // *server -> *nodeByteBudget
)

func (s *server) nodeFileLimiter() Limiter {
	if l, ok := nodeFileLimiters.Load(s); ok {
		return l.(Limiter)
	}
	var l Limiter
	if s.deps.NewLimiter != nil {
		l = s.deps.NewLimiter("node_files", nodeFilesPerHour, time.Hour)
	}
	if l == nil {
		l = newRateLimiter(nodeFilesPerHour, time.Hour, loginMaxKeys)
	}
	act, _ := nodeFileLimiters.LoadOrStore(s, l)
	return act.(Limiter)
}

func (s *server) nodeBudget() *nodeByteBudget {
	if b, ok := nodeFileBudgets.Load(s); ok {
		return b.(*nodeByteBudget)
	}
	b, _ := nodeFileBudgets.LoadOrStore(s, &nodeByteBudget{now: time.Now, m: map[string]*nodeByteDay{}})
	return b.(*nodeByteBudget)
}

// fits reports whether n more bytes stay inside the node's daily budget.
func (b *nodeByteBudget) fits(nodeID string, n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.m[nodeID]
	if e == nil || b.now().Sub(e.start) >= nodeFilesDay {
		return n <= nodeFilesDayBytes
	}
	return e.bytes+n <= nodeFilesDayBytes
}

// charge records n stored bytes against the node.
func (b *nodeByteBudget) charge(nodeID string, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	e := b.m[nodeID]
	if e == nil || now.Sub(e.start) >= nodeFilesDay {
		if e == nil && len(b.m) >= 4096 {
			for k, v := range b.m {
				if now.Sub(v.start) >= nodeFilesDay {
					delete(b.m, k)
				}
			}
			if len(b.m) >= 4096 {
				for k := range b.m {
					delete(b.m, k)
					break
				}
			}
		}
		e = &nodeByteDay{start: now}
		b.m[nodeID] = e
	}
	e.bytes += n
}
