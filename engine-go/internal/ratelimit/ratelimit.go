// Package ratelimit provides a small fixed-window rate limiter with an
// in-memory implementation (single hub) and a Valkey implementation (shared by
// several hub replicas). cmd/synus-hub adapts it to httpapi.Limiter; see NewMemory and NewValkey.
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Result is the outcome of one Allow call.
type Result struct {
	Allowed    bool
	Remaining  int           // attempts left in the current window (0 when denied)
	RetryAfter time.Duration // time until the window resets; meaningful when !Allowed
}

// Limiter counts attempts per key (for example "login:<ip>") in a fixed window.
type Limiter interface {
	// Allow records one attempt for key and reports whether it is within the limit.
	Allow(ctx context.Context, key string) (Result, error)
	// Reset forgets key (for example after a successful login).
	Reset(ctx context.Context, key string) error
}

// Memory is an in-process Limiter. Safe for concurrent use.
type Memory struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	entries map[string]*entry
	sweepAt time.Time
}

type entry struct {
	count   int
	resetAt time.Time
}

// NewMemory allows limit attempts per key per window.
func NewMemory(limit int, window time.Duration) *Memory {
	return newMemory(limit, window, time.Now)
}

func newMemory(limit int, window time.Duration, now func() time.Time) *Memory {
	if limit < 1 {
		limit = 1
	}
	if window <= 0 {
		window = time.Minute
	}
	return &Memory{limit: limit, window: window, now: now, entries: map[string]*entry{}}
}

// Allow implements Limiter.
func (m *Memory) Allow(_ context.Context, key string) (Result, error) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweepLocked(now)
	e := m.entries[key]
	if e == nil || !now.Before(e.resetAt) {
		e = &entry{resetAt: now.Add(m.window)}
		m.entries[key] = e
	}
	e.count++
	return result(e.count, m.limit, e.resetAt.Sub(now)), nil
}

// Reset implements Limiter.
func (m *Memory) Reset(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.entries, key)
	m.mu.Unlock()
	return nil
}

// sweepLocked drops expired entries at most once per window so memory stays
// bounded by the number of keys active within a window.
func (m *Memory) sweepLocked(now time.Time) {
	if now.Before(m.sweepAt) {
		return
	}
	for k, e := range m.entries {
		if !now.Before(e.resetAt) {
			delete(m.entries, k)
		}
	}
	m.sweepAt = now.Add(m.window)
}

func result(count, limit int, ttl time.Duration) Result {
	if ttl < 0 {
		ttl = 0
	}
	if count > limit {
		return Result{Allowed: false, RetryAfter: ttl}
	}
	return Result{Allowed: true, Remaining: limit - count, RetryAfter: ttl}
}
