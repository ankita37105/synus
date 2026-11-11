package ratelimit

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/valkey-io/valkey-go"
)

type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time { return f.t }

// exercise runs the same behavioural checks against any Limiter. advance moves
// time past the window.
func exercise(t *testing.T, l Limiter, advance func()) {
	t.Helper()
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		r, err := l.Allow(ctx, "ip1")
		if err != nil || !r.Allowed || r.Remaining != 3-i {
			t.Fatalf("attempt %d: %+v err=%v", i, r, err)
		}
	}
	r, err := l.Allow(ctx, "ip1")
	if err != nil || r.Allowed || r.RetryAfter <= 0 {
		t.Fatalf("4th attempt must be denied with RetryAfter: %+v err=%v", r, err)
	}
	if r, _ := l.Allow(ctx, "ip2"); !r.Allowed {
		t.Fatal("keys must be independent")
	}
	if err := l.Reset(ctx, "ip1"); err != nil {
		t.Fatal(err)
	}
	if r, _ := l.Allow(ctx, "ip1"); !r.Allowed || r.Remaining != 2 {
		t.Fatalf("after reset: %+v", r)
	}
	for i := 0; i < 5; i++ {
		_, _ = l.Allow(ctx, "ip1")
	}
	advance()
	if r, _ := l.Allow(ctx, "ip1"); !r.Allowed || r.Remaining != 2 {
		t.Fatalf("window must reset: %+v", r)
	}
}

func TestMemory(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1000, 0)}
	m := newMemory(3, time.Minute, clk.now)
	exercise(t, m, func() { clk.t = clk.t.Add(61 * time.Second) })
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) > 2 {
		t.Fatalf("expired entries not swept: %d", len(m.entries))
	}
}

func newClient(t *testing.T, addr string) valkey.Client {
	t.Helper()
	c, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}, DisableCache: true, AlwaysRESP2: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestValkey(t *testing.T) {
	mr := miniredis.RunT(t)
	l := NewValkey(newClient(t, mr.Addr()), 3, time.Minute)
	exercise(t, l, func() { mr.FastForward(61 * time.Second) })
}

func TestValkeySharedAcrossReplicas(t *testing.T) {
	mr := miniredis.RunT(t)
	a := NewValkey(newClient(t, mr.Addr()), 2, time.Minute)
	b := NewValkey(newClient(t, mr.Addr()), 2, time.Minute)
	ctx := context.Background()
	_, _ = a.Allow(ctx, "k")
	_, _ = b.Allow(ctx, "k")
	if r, _ := a.Allow(ctx, "k"); r.Allowed {
		t.Fatal("count must be shared between replicas")
	}
}

func TestValkeyFallbackAndError(t *testing.T) {
	mr := miniredis.RunT(t)
	c := newClient(t, mr.Addr())
	mr.Close() // valkey goes away
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if _, err := NewValkey(c, 2, time.Minute).Allow(ctx, "k"); err == nil {
		t.Fatal("want an error without a fallback")
	}
	l := NewValkey(c, 2, time.Minute, WithFallback(NewMemory(2, time.Minute)))
	for i := 0; i < 2; i++ {
		if r, err := l.Allow(ctx, "k"); err != nil || !r.Allowed {
			t.Fatalf("fallback attempt %d: %+v %v", i, r, err)
		}
	}
	if r, _ := l.Allow(ctx, "k"); r.Allowed {
		t.Fatal("fallback must still limit")
	}
}
