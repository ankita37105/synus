package httpapi

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/hub/internal/httpapi/accountstore"
)

// Session cache
//
// Every authenticated request used to call Store.LookupSession, which hits the
// single control-DB connection. cachedAccounts decorates an accountstore.Store
// and memoizes successful LookupSession results for sessionCacheTTL.
//
// Correctness:
//   - Same replica: every mutation that can change a session's validity or its
//     owner's flags (DeleteSession, DeleteUserSessions, SetPasswordHash,
//     DeleteUserData, SetSuspended, BootstrapAdmin) goes through this decorator
//     and invalidates the affected entries before returning, so a revoked or
//     suspended session is rejected on the very next request.
//   - Multi-replica: other replicas do not see the invalidation (no shared bus
//     is used), so a revocation/suspension made on replica A can be honoured by
//     replica B for at most sessionCacheTTL (10 s). That bound is the accepted
//     staleness window.
//   - Only successes are cached; ErrNotFound and errors always go to the store.
//   - A lookup that races with an invalidation is not stored (generation check),
//     so an in-flight read cannot resurrect a just-revoked session.

const (
	sessionCacheTTL = 10 * time.Second
	sessionCacheMax = 50000
)

type sessionCacheEntry struct {
	sess    accountstore.Session
	flags   accountstore.Flags
	expires time.Time
}

// sessionCache is a bounded TTL map keyed by session id.
type sessionCache struct {
	mu  sync.RWMutex
	m   map[string]sessionCacheEntry
	ttl time.Duration
	max int
	now func() time.Time
	gen atomic.Uint64 // bumped by every invalidation
}

func newSessionCache(ttl time.Duration, max int) *sessionCache {
	return &sessionCache{m: make(map[string]sessionCacheEntry), ttl: ttl, max: max, now: time.Now}
}

func (c *sessionCache) get(id string) (accountstore.Session, accountstore.Flags, bool) {
	c.mu.RLock()
	e, ok := c.m[id]
	c.mu.RUnlock()
	if !ok || !c.now().Before(e.expires) {
		return accountstore.Session{}, accountstore.Flags{}, false
	}
	return e.sess, e.flags, true
}

// put stores an entry unless an invalidation happened since gen was read.
func (c *sessionCache) put(gen uint64, sess accountstore.Session, flags accountstore.Flags) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen.Load() != gen {
		return
	}
	if _, exists := c.m[sess.ID]; !exists && len(c.m) >= c.max {
		c.evictLocked()
	}
	c.m[sess.ID] = sessionCacheEntry{sess: sess, flags: flags, expires: c.now().Add(c.ttl)}
}

// evictLocked drops expired entries; if the map is still full, an arbitrary
// eighth of it (map iteration order) so eviction cost is amortized.
func (c *sessionCache) evictLocked() {
	now := c.now()
	for k, e := range c.m {
		if !now.Before(e.expires) {
			delete(c.m, k)
		}
	}
	drop := c.max / 8
	for k := range c.m {
		if len(c.m) < c.max-drop {
			return
		}
		delete(c.m, k)
	}
}

// Invalidate removes one session.
func (c *sessionCache) Invalidate(sessionID string) {
	c.mu.Lock()
	c.gen.Add(1)
	delete(c.m, sessionID)
	c.mu.Unlock()
}

// InvalidateUser removes every cached session of a user.
func (c *sessionCache) InvalidateUser(userID string) {
	c.mu.Lock()
	c.gen.Add(1)
	for k, e := range c.m {
		if e.sess.UserID == userID {
			delete(c.m, k)
		}
	}
	c.mu.Unlock()
}

// InvalidateAll empties the cache.
func (c *sessionCache) InvalidateAll() {
	c.mu.Lock()
	c.gen.Add(1)
	clear(c.m)
	c.mu.Unlock()
}

func (c *sessionCache) size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.m)
}

// cachedAccounts is an accountstore.Store whose LookupSession is cached and
// whose mutating methods invalidate the cache.
type cachedAccounts struct {
	accountstore.Store
	cache *sessionCache
}

func newCachedAccounts(inner accountstore.Store) *cachedAccounts {
	return &cachedAccounts{Store: inner, cache: newSessionCache(sessionCacheTTL, sessionCacheMax)}
}

func (a *cachedAccounts) LookupSession(ctx context.Context, id string) (accountstore.Session, accountstore.Flags, error) {
	if sess, flags, ok := a.cache.get(id); ok {
		return sess, flags, nil
	}
	gen := a.cache.gen.Load()
	sess, flags, err := a.Store.LookupSession(ctx, id)
	if err != nil {
		return sess, flags, err
	}
	a.cache.put(gen, sess, flags)
	return sess, flags, nil
}

// TouchSession keeps the cached LastSeen current so the throttled touch does
// not re-fire on every cache hit.
func (a *cachedAccounts) TouchSession(ctx context.Context, id string, at time.Time) error {
	err := a.Store.TouchSession(ctx, id, at)
	if err == nil {
		a.cache.mu.Lock()
		if e, ok := a.cache.m[id]; ok {
			e.sess.LastSeen = at
			a.cache.m[id] = e
		}
		a.cache.mu.Unlock()
	}
	return err
}

func (a *cachedAccounts) DeleteSession(ctx context.Context, userID, id string) error {
	err := a.Store.DeleteSession(ctx, userID, id)
	a.cache.Invalidate(id)
	return err
}

func (a *cachedAccounts) DeleteUserSessions(ctx context.Context, userID, exceptID string) (int, error) {
	n, err := a.Store.DeleteUserSessions(ctx, userID, exceptID)
	a.cache.InvalidateUser(userID) // also on error: the delete may have partly applied
	return n, err
}

func (a *cachedAccounts) SetPasswordHash(ctx context.Context, userID, hash string) error {
	err := a.Store.SetPasswordHash(ctx, userID, hash)
	// Sessions are revoked by the following DeleteUserSessions; dropping the
	// user's entries here as well closes the gap between the two calls.
	a.cache.InvalidateUser(userID)
	return err
}

func (a *cachedAccounts) DeleteUserData(ctx context.Context, userID string) error {
	err := a.Store.DeleteUserData(ctx, userID)
	a.cache.InvalidateUser(userID)
	return err
}

func (a *cachedAccounts) SetSuspended(ctx context.Context, userID string, suspended bool) error {
	err := a.Store.SetSuspended(ctx, userID, suspended)
	a.cache.InvalidateUser(userID)
	return err
}

func (a *cachedAccounts) BootstrapAdmin(ctx context.Context) (bool, error) {
	ok, err := a.Store.BootstrapAdmin(ctx)
	if ok {
		a.cache.InvalidateAll() // admin flag changed for an unknown user
	}
	return ok, err
}
