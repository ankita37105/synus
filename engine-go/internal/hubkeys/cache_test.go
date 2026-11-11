package hubkeys

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

func mkHubSecret(t *testing.T, svc Service, st contracts.Store, user, id, baseURL string) {
	t.Helper()
	meta, _ := json.Marshal(map[string]any{"storage": "hub", "provider": "custom", "api_style": "openai_chat", "base_url": baseURL})
	if _, err := st.CreateSecret(context.Background(), contracts.Secret{ID: id, UserID: user, Kind: "model", Label: id, Meta: meta}, nil); err != nil {
		t.Fatal(err)
	}
	if err := svc.Put(context.Background(), user, id, "sk-"+id+"-KEY"); err != nil {
		t.Fatal(err)
	}
}

// Finding: the models cache was keyed by secret id only and read before the
// ownership check.
func TestModelsCacheIsScopedToOwner(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"m1"}]}`)
	}))
	defer ts.Close()
	svc, st := newVault(t)
	ctx := context.Background()
	a, b := mkUser(t, st, "a@example.com"), mkUser(t, st, "b@example.com")
	mkHubSecret(t, svc, st, a, "k1", ts.URL+"/v1")
	if m, err := svc.Models(ctx, a, "k1"); err != nil || len(m) != 1 {
		t.Fatalf("%v %v", m, err)
	}
	if m, err := svc.Models(ctx, b, "k1"); !errors.Is(err, contracts.ErrNotFound) || m != nil {
		t.Fatalf("other user got the cached list: %v %v", m, err)
	}
}

// Finding: a ListModels started before Forget could store a stale list.
func TestModelsNotCachedAcrossForget(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	var calls int32
	started, release := make(chan struct{}), make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			close(started)
			<-release
			fmt.Fprint(w, `{"data":[{"id":"old"}]}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"new"}]}`)
	}))
	defer ts.Close()
	svc, st := newVault(t)
	ctx := context.Background()
	a := mkUser(t, st, "a@example.com")
	mkHubSecret(t, svc, st, a, "k1", ts.URL+"/v1")

	done := make(chan []string)
	go func() {
		m, _ := svc.Models(ctx, a, "k1")
		done <- m
	}()
	<-started
	svc.Forget("k1") // e.g. the key was replaced meanwhile
	close(release)
	if m := <-done; len(m) != 1 || m[0] != "old" {
		t.Fatalf("in-flight result %v", m)
	}
	m, err := svc.Models(ctx, a, "k1")
	if err != nil || len(m) != 1 || m[0] != "new" {
		t.Fatalf("stale list was cached after Forget: %v %v", m, err)
	}
}

// Finding: failures were not cached, so every page load re-queried a failing
// provider.
func TestModelsFailuresCachedBriefly(t *testing.T) {
	t.Setenv("SYNUS_ALLOW_PRIVATE_HOSTS", "1")
	var calls int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer ts.Close()
	svc, st := newVault(t)
	ctx := context.Background()
	a := mkUser(t, st, "a@example.com")
	mkHubSecret(t, svc, st, a, "k1", ts.URL+"/v1")
	for i := 0; i < 3; i++ {
		if _, err := svc.Models(ctx, a, "k1"); err == nil {
			t.Fatal("expected error")
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("provider called %d times (want 1: single attempt, failure cached)", n)
	}
	// The failure expires sooner than a success would.
	v := svc.(*vault)
	base := v.now()
	v.now = func() time.Time { return base.Add(modelsFailTTL + time.Second) }
	if _, err := svc.Models(ctx, a, "k1"); err == nil || atomic.LoadInt32(&calls) != 2 {
		t.Fatalf("failure not expired: calls=%d", calls)
	}
	// Forget (the /test endpoint, a key update) forces a live call.
	svc.Forget("k1")
	_, _ = svc.Models(ctx, a, "k1")
	if n := atomic.LoadInt32(&calls); n != 3 {
		t.Fatalf("Forget did not clear the failure: calls=%d", n)
	}
	// A cancelled caller is not cached as a key failure.
	svc.Forget("k1")
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = svc.Models(cctx, a, "k1")
	v.mu.Lock()
	_, cached := v.cache[cacheKey{a, "k1"}]
	v.mu.Unlock()
	if cached {
		t.Fatal("a cancelled request was cached")
	}
}
