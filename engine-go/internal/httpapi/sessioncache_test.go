package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/httpapi/accountstore"
)

// fakeAcct is a minimal in-memory accountstore.Store counting LookupSession.
type fakeAcct struct {
	accountstore.Store // nil: any unimplemented method panics
	mu                 sync.Mutex
	sessions           map[string]accountstore.Session
	flags              map[string]accountstore.Flags
	lookups            int
}

func newFakeAcct() *fakeAcct {
	return &fakeAcct{sessions: map[string]accountstore.Session{}, flags: map[string]accountstore.Flags{}}
}

func (f *fakeAcct) add(id, user string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions[id] = accountstore.Session{ID: id, UserID: user, CreatedAt: time.Now(), LastSeen: time.Now()}
}

func (f *fakeAcct) lookupCount() int { f.mu.Lock(); defer f.mu.Unlock(); return f.lookups }

func (f *fakeAcct) LookupSession(_ context.Context, id string) (accountstore.Session, accountstore.Flags, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	s, ok := f.sessions[id]
	if !ok {
		return accountstore.Session{}, accountstore.Flags{}, accountstore.ErrNotFound
	}
	return s, f.flags[s.UserID], nil
}
func (f *fakeAcct) TouchSession(context.Context, string, time.Time) error { return nil }
func (f *fakeAcct) DeleteSession(_ context.Context, _, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, id)
	return nil
}
func (f *fakeAcct) DeleteUserSessions(_ context.Context, user, except string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for id, s := range f.sessions {
		if s.UserID == user && id != except {
			delete(f.sessions, id)
			n++
		}
	}
	return n, nil
}
func (f *fakeAcct) SetPasswordHash(context.Context, string, string) error { return nil }
func (f *fakeAcct) DeleteUserData(_ context.Context, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for id, s := range f.sessions {
		if s.UserID == user {
			delete(f.sessions, id)
		}
	}
	return nil
}
func (f *fakeAcct) SetSuspended(_ context.Context, user string, v bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl := f.flags[user]
	fl.Suspended = v
	f.flags[user] = fl
	return nil
}

const sidA = "aaaaaaaaaaaaaaaaaaaa"
const sidB = "bbbbbbbbbbbbbbbbbbbb"

func TestSessionCacheHitAvoidsStore(t *testing.T) {
	f := newFakeAcct()
	f.add(sidA, "u1")
	c := newCachedAccounts(f)
	for i := 0; i < 5; i++ {
		if _, _, err := c.LookupSession(context.Background(), sidA); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.lookupCount(); n != 1 {
		t.Fatalf("store lookups = %d, want 1", n)
	}
	// Misses are not cached.
	for i := 0; i < 2; i++ {
		if _, _, err := c.LookupSession(context.Background(), "nope"); err == nil {
			t.Fatal("want ErrNotFound")
		}
	}
	if n := f.lookupCount(); n != 3 {
		t.Fatalf("store lookups = %d, want 3", n)
	}
}

func TestSessionCacheInvalidation(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(c *cachedAccounts){
		"delete session":   func(c *cachedAccounts) { _ = c.DeleteSession(ctx, "u1", sidA) },
		"delete user sess": func(c *cachedAccounts) { _, _ = c.DeleteUserSessions(ctx, "u1", "") },
		"password change": func(c *cachedAccounts) {
			_ = c.SetPasswordHash(ctx, "u1", "h")
			_, _ = c.DeleteUserSessions(ctx, "u1", sidB)
		},
		"account delete": func(c *cachedAccounts) { _ = c.DeleteUserData(ctx, "u1") },
		"suspend":        func(c *cachedAccounts) { _ = c.SetSuspended(ctx, "u1", true) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeAcct()
			f.add(sidA, "u1")
			f.add(sidB, "u1")
			c := newCachedAccounts(f)
			_, _, _ = c.LookupSession(ctx, sidA)
			_, _, _ = c.LookupSession(ctx, sidB)
			before := f.lookupCount()
			mutate(c)
			_, flags, err := c.LookupSession(ctx, sidA)
			if f.lookupCount() != before+1 {
				t.Fatal("entry was not invalidated (no store lookup after mutation)")
			}
			if name == "suspend" && (err != nil || !flags.Suspended) {
				t.Fatalf("want suspended flag, got %+v err=%v", flags, err)
			}
			if name != "suspend" && name != "password change" && err == nil {
				t.Fatal("revoked session still resolves")
			}
		})
	}
	// Password change keeps the current session (sidB) valid but refetched.
	f := newFakeAcct()
	f.add(sidB, "u1")
	c := newCachedAccounts(f)
	_, _, _ = c.LookupSession(ctx, sidB)
	_ = c.SetPasswordHash(ctx, "u1", "h")
	if _, _, err := c.LookupSession(ctx, sidB); err != nil {
		t.Fatalf("current session must survive: %v", err)
	}
}

func TestSessionCacheExpiry(t *testing.T) {
	f := newFakeAcct()
	f.add(sidA, "u1")
	c := newCachedAccounts(f)
	now := time.Now()
	c.cache.now = func() time.Time { return now }
	_, _, _ = c.LookupSession(context.Background(), sidA)
	now = now.Add(sessionCacheTTL - time.Second)
	_, _, _ = c.LookupSession(context.Background(), sidA)
	if f.lookupCount() != 1 {
		t.Fatal("should still be cached before TTL")
	}
	now = now.Add(2 * time.Second)
	_, _, _ = c.LookupSession(context.Background(), sidA)
	if f.lookupCount() != 2 {
		t.Fatal("should re-fetch after TTL")
	}
}

func TestSessionCacheBounded(t *testing.T) {
	c := newSessionCache(time.Minute, 80)
	for i := 0; i < 1000; i++ {
		id := string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+i/676))
		c.put(c.gen.Load(), accountstore.Session{ID: id, UserID: "u"}, accountstore.Flags{})
		if c.size() > 80 {
			t.Fatalf("size %d exceeds max", c.size())
		}
	}
}

func TestSessionCacheRaceDoesNotResurrect(t *testing.T) {
	c := newSessionCache(time.Minute, 10)
	gen := c.gen.Load()
	c.Invalidate("x") // revocation lands while a lookup is in flight
	c.put(gen, accountstore.Session{ID: "x", UserID: "u"}, accountstore.Flags{})
	if c.size() != 0 {
		t.Fatal("stale in-flight lookup was cached")
	}
}

// TestAuthRejectsSuspendedWithinOneRequest drives the real auth middleware.
func TestAuthRejectsSuspendedWithinOneRequest(t *testing.T) {
	f := newFakeAcct()
	sid := newSessionID()
	f.add(sid, "u1")
	s := &server{acct: newCachedAccounts(f), signer: newTokenSigner(nil)}
	h := s.auth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }))
	tok := s.signer.issueSession("u1", sid)
	do := func() int {
		req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if c := do(); c != http.StatusOK {
		t.Fatalf("first = %d", c)
	}
	if c := do(); c != http.StatusOK || f.lookupCount() != 1 {
		t.Fatalf("second = %d lookups=%d (want cache hit)", c, f.lookupCount())
	}
	_ = s.acct.SetSuspended(context.Background(), "u1", true)
	if c := do(); c != http.StatusForbidden {
		t.Fatalf("after suspend = %d, want 403", c)
	}
	_ = s.acct.SetSuspended(context.Background(), "u1", false)
	_ = s.acct.DeleteSession(context.Background(), "u1", sid)
	if c := do(); c != http.StatusUnauthorized {
		t.Fatalf("after logout = %d, want 401", c)
	}
}

func TestBcryptSemaphoreCap(t *testing.T) {
	if cap(bcryptSem) < 1 {
		t.Fatal("semaphore capacity must be >= 1")
	}
	h, err := hashPassword("correct horse")
	if err != nil || !checkPassword(h, "correct horse") || checkPassword(h, "wrong") {
		t.Fatal("hash/check broken under semaphore")
	}
	if len(bcryptSem) != 0 {
		t.Fatal("semaphore slot leaked")
	}
}
