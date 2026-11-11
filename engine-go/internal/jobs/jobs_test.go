package jobs

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/synus/hub/internal/provision"
)

type fakeJob struct {
	name string
	run  func(ctx context.Context) error
}

func (f fakeJob) Name() string                  { return f.name }
func (f fakeJob) Run(ctx context.Context) error { return f.run(ctx) }

type fakeJanitor struct {
	stale, purge       atomic.Int64
	lastStale, lastDel atomic.Int64 // unix seconds of the cutoffs
}

func (f *fakeJanitor) MarkStaleNodesOffline(_ context.Context, before time.Time) (int64, error) {
	f.stale.Add(1)
	f.lastStale.Store(before.Unix())
	return 1, nil
}

func (f *fakeJanitor) PurgeExpiredJoinTokens(_ context.Context, before time.Time) (int64, error) {
	f.purge.Add(1)
	f.lastDel.Store(before.Unix())
	return 0, nil
}

func TestLocalRuntimeRunsJobsAndSweeps(t *testing.T) {
	now := time.Unix(10_000, 0)
	j := &fakeJanitor{}
	rt := NewLocal(j, Options{StaleEvery: 10 * time.Millisecond, PurgeEvery: 10 * time.Millisecond,
		StaleAfter: 5 * time.Minute, TokenGrace: time.Hour, Now: func() time.Time { return now }})
	defer rt.Close()
	if rt.Mode != "local" {
		t.Fatalf("mode = %q", rt.Mode)
	}
	if _, ok := rt.Queue.(*provision.GoQueue); !ok {
		t.Fatalf("local runtime must use GoQueue, got %T", rt.Queue)
	}

	done := make(chan struct{})
	if err := rt.Queue.Enqueue(fakeJob{"a", func(context.Context) error { close(done); return nil }}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("job never ran")
	}

	deadline := time.Now().Add(2 * time.Second)
	for (j.stale.Load() < 2 || j.purge.Load() < 2) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if j.stale.Load() < 2 || j.purge.Load() < 2 {
		t.Fatalf("sweeps did not repeat: stale=%d purge=%d", j.stale.Load(), j.purge.Load())
	}
	if got, want := j.lastStale.Load(), now.Add(-5*time.Minute).Unix(); got != want {
		t.Fatalf("stale cutoff %d, want %d", got, want)
	}
	if got, want := j.lastDel.Load(), now.Add(-time.Hour).Unix(); got != want {
		t.Fatalf("purge cutoff %d, want %d", got, want)
	}
}

func TestLocalRuntimeQueueFull(t *testing.T) {
	rt := NewLocal(nil, Options{MaxConcurrent: 1})
	block := make(chan struct{})
	defer func() { close(block); rt.Close() }()
	if err := rt.Queue.Enqueue(fakeJob{"a", func(context.Context) error { <-block; return nil }}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Queue.Enqueue(fakeJob{"b", func(context.Context) error { return nil }}); !errors.Is(err, provision.ErrQueueFull) {
		t.Fatalf("want ErrQueueFull, got %v", err)
	}
}

func TestLocalRuntimeCloseTwice(t *testing.T) {
	rt := NewLocal(&fakeJanitor{}, Options{})
	rt.Close()
	rt.Close()
}

func TestOptionsDefaults(t *testing.T) {
	o := Options{}.withDefaults()
	if o.MaxConcurrent != 4 || o.JobTimeout != 20*time.Minute || o.StaleAfter != 5*time.Minute ||
		o.StaleEvery != time.Minute || o.PurgeEvery != time.Hour || o.TokenGrace != time.Hour || o.Now == nil {
		t.Fatalf("unexpected defaults: %+v", o)
	}
}

// ---- River queue logic, with the database insert faked ----

func TestRiverQueueRegistryAndRun(t *testing.T) {
	var inserted []string
	q := newRiverQueue("provision-x", 2, time.Minute, func(_ context.Context, ref, queue string) error {
		if queue != "provision-x" {
			t.Errorf("queue = %q", queue)
		}
		inserted = append(inserted, ref)
		return nil
	})
	ran := make(chan string, 2)
	mk := func(n string) provision.Job {
		return fakeJob{n, func(context.Context) error { ran <- n; return nil }}
	}
	if err := q.Enqueue(mk("a")); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(mk("b")); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(mk("c")); !errors.Is(err, provision.ErrQueueFull) {
		t.Fatalf("want ErrQueueFull, got %v", err)
	}
	if len(inserted) != 2 || q.pending() != 2 {
		t.Fatalf("inserted=%d pending=%d", len(inserted), q.pending())
	}
	// The ref is opaque: it must not leak the job (and so any credentials).
	for _, ref := range inserted {
		if len(ref) != 32 {
			t.Fatalf("ref %q is not a random 128-bit hex string", ref)
		}
	}
	if err := q.run(context.Background(), inserted[0]); err != nil {
		t.Fatal(err)
	}
	if got := <-ran; got != "a" {
		t.Fatalf("ran %q", got)
	}
	if q.pending() != 1 {
		t.Fatalf("slot not released after run: %d", q.pending())
	}
	// Running the same ref twice must not re-run the job (no retry).
	err := q.run(context.Background(), inserted[0])
	var cancelErr *rivertype.JobCancelError
	if !errors.As(err, &cancelErr) {
		t.Fatalf("unknown ref must cancel the River job, got %v", err)
	}
	if err := q.Enqueue(mk("d")); err != nil {
		t.Fatalf("freed slot must accept a new job: %v", err)
	}
}

func TestRiverQueueInsertFailureFreesSlot(t *testing.T) {
	boom := errors.New("db down")
	q := newRiverQueue("provision-x", 1, time.Minute, func(context.Context, string, string) error { return boom })
	j := fakeJob{"a", func(context.Context) error { return nil }}
	if err := q.Enqueue(j); !errors.Is(err, boom) {
		t.Fatalf("want wrapped insert error, got %v", err)
	}
	if q.pending() != 0 {
		t.Fatal("failed insert must not hold a slot")
	}
}

func TestRiverQueueJobErrorPropagates(t *testing.T) {
	q := newRiverQueue("provision-x", 1, time.Minute, func(context.Context, string, string) error { return nil })
	bad := errors.New("ssh failed")
	var ref string
	q.insert = func(_ context.Context, r, _ string) error { ref = r; return nil }
	if err := q.Enqueue(fakeJob{"a", func(context.Context) error { return bad }}); err != nil {
		t.Fatal(err)
	}
	if err := q.run(context.Background(), ref); !errors.Is(err, bad) {
		t.Fatalf("got %v", err)
	}
	if q.pending() != 0 {
		t.Fatal("slot must be released after a failed job")
	}
}

func TestInstallJobArgsAreMinimal(t *testing.T) {
	if (installArgs{}).Kind() != "provision_install" {
		t.Fatal("kind changed; existing rows would be orphaned")
	}
}
