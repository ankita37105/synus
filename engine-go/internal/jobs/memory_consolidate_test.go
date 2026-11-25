package jobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

type fakeNightlyStore struct {
	mu      sync.Mutex
	users   []string
	failFor string
	got     []string
	pruned  time.Time
	pruneN  int
	calls   chan struct{}
}

func (f *fakeNightlyStore) MemoryUsers(context.Context) ([]string, error) {
	return append([]string(nil), f.users...), nil
}

func (f *fakeNightlyStore) ConsolidateMemories(_ context.Context, u string, _ contracts.ConsolidateOpts) (contracts.ConsolidateReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, u)
	if u == f.failFor {
		return contracts.ConsolidateReport{}, errors.New("boom")
	}
	return contracts.ConsolidateReport{Merged: 1, Retired: 2, Decayed: 3}, nil
}

func (f *fakeNightlyStore) TouchMemories(context.Context, string, []string, int64) error { return nil }

func (f *fakeNightlyStore) PruneReviews(_ context.Context, cutoff time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = cutoff
	if f.calls != nil {
		select {
		case f.calls <- struct{}{}:
		default:
		}
	}
	return f.pruneN, nil
}

// nightlyStore satisfies BotRuleStore by embedding the (nil) interface; only
// PruneReviews is ever called by the job.
type nightlyStore struct {
	*fakeNightlyStore
	contracts.BotRuleStore
}

func (n nightlyStore) PruneReviews(ctx context.Context, c time.Time) (int, error) {
	return n.fakeNightlyStore.PruneReviews(ctx, c)
}

func quiet(string, ...any) {}

func TestMemoryNightly_RunOnce(t *testing.T) {
	f := &fakeNightlyStore{users: []string{"u3", "u1", "u2"}, failFor: "u2", pruneN: 7}
	now := time.Date(2026, 11, 24, 3, 0, 0, 0, time.UTC)
	j := NewMemoryNightly(nightlyStore{fakeNightlyStore: f}, MemoryNightlyOptions{Now: func() time.Time { return now }, Logf: quiet})
	rep := j.RunOnce(context.Background())
	if rep.Users != 2 || rep.Failed != 1 || rep.Merged != 2 || rep.Retired != 4 || rep.Decayed != 6 || rep.Reviews != 7 || rep.Partial {
		t.Fatalf("report = %+v", rep)
	}
	if want := now.Add(-90 * 24 * time.Hour); !f.pruned.Equal(want) {
		t.Fatalf("prune cutoff = %v, want %v", f.pruned, want)
	}
}

func TestMemoryNightly_BoundedAndResumes(t *testing.T) {
	f := &fakeNightlyStore{users: []string{"a", "b", "c", "d", "e"}}
	j := NewMemoryNightly(nightlyStore{fakeNightlyStore: f}, MemoryNightlyOptions{MaxUsers: 2, Logf: quiet})
	r1 := j.RunOnce(context.Background())
	r2 := j.RunOnce(context.Background())
	r3 := j.RunOnce(context.Background())
	if !r1.Partial || !r2.Partial || r3.Partial || r3.Users != 1 {
		t.Fatalf("reports: %+v %+v %+v", r1, r2, r3)
	}
	want := []string{"a", "b", "c", "d", "e"}
	if len(f.got) != len(want) {
		t.Fatalf("got %v", f.got)
	}
	for i, u := range want {
		if f.got[i] != u {
			t.Fatalf("order %v, want %v", f.got, want)
		}
	}
}

func TestMemoryNightly_TimeBudget(t *testing.T) {
	f := &fakeNightlyStore{users: []string{"a", "b", "c"}}
	clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	j := NewMemoryNightly(nightlyStore{fakeNightlyStore: f}, MemoryNightlyOptions{Budget: time.Minute, Logf: quiet,
		Now: func() time.Time { clock = clock.Add(40 * time.Second); return clock }})
	if rep := j.RunOnce(context.Background()); !rep.Partial || rep.Users == 3 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestMemoryNightly_StartRunsAndStops(t *testing.T) {
	f := &fakeNightlyStore{users: []string{"a"}, calls: make(chan struct{}, 4)}
	j := NewMemoryNightly(nightlyStore{fakeNightlyStore: f}, MemoryNightlyOptions{FirstDelay: time.Millisecond, FirstJitter: time.Millisecond,
		Every: time.Hour, Logf: quiet})
	stop := j.Start(context.Background())
	select {
	case <-f.calls:
	case <-time.After(3 * time.Second):
		t.Fatal("job never ran")
	}
	stop()
}

func TestNewMemoryNightly_NilWithoutCapabilities(t *testing.T) {
	if NewMemoryNightly(struct{}{}, MemoryNightlyOptions{}) != nil {
		t.Fatal("want nil")
	}
}
