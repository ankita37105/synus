package spool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// runApplier emulates the systemd path unit: it drains the queue whenever jobs appear.
func runApplier(t *testing.T, dir string, handle func(Job) Result) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			_ = Process(dir, nil, handle)
			time.Sleep(20 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { cancel(); wg.Wait() })
}

func TestRoundTripOrderAndErrors(t *testing.T) {
	dir := t.TempDir()
	if err := Init(dir); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var ops []string
	runApplier(t, dir, func(j Job) Result {
		mu.Lock()
		ops = append(ops, j.Op+":"+j.SecretID)
		mu.Unlock()
		if j.Op == OpDeleteSecret && j.SecretID == "bad" {
			return Result{Error: "boom"}
		}
		return Result{OK: true}
	})
	c := &Client{Dir: dir, Poll: 10 * time.Millisecond}
	if err := c.Do(context.Background(), Job{Op: OpPutModel, SecretID: "a", APIKey: "sk"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := c.Do(context.Background(), Job{Op: OpDeleteSecret, SecretID: "bad"}, 5*time.Second); err == nil || err.Error() != "boom" {
		t.Fatalf("want boom, got %v", err)
	}
	mu.Lock()
	got := strings.Join(ops, ",")
	mu.Unlock()
	if got != "put_model:a,delete_secret:bad" {
		t.Fatal(got)
	}
	// Nothing left behind: secrets must not linger in the spool.
	for _, d := range []string{jobsDir(dir), resultsDir(dir)} {
		if ents, _ := os.ReadDir(d); len(ents) != 0 {
			t.Fatalf("%s not empty: %v", d, ents)
		}
	}
}

func TestTimeoutWithdrawsJob(t *testing.T) {
	dir := t.TempDir()
	_ = Init(dir)
	c := &Client{Dir: dir, Poll: 10 * time.Millisecond}
	err := c.Do(context.Background(), Job{Op: OpWipeAll}, 100*time.Millisecond)
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("want timeout, got %v", err)
	}
	if ents, _ := os.ReadDir(jobsDir(dir)); len(ents) != 0 {
		t.Fatal("timed out job was not withdrawn")
	}
}

func TestProcessRejectsJunkAndMismatchedIDs(t *testing.T) {
	dir := t.TempDir()
	_ = Init(dir)
	_ = os.WriteFile(filepath.Join(jobsDir(dir), "evil.sh"), []byte("x"), 0o600)
	name := "00000000000000000001-0123456789abcdef0123456789abcdef.json"
	_ = os.WriteFile(filepath.Join(jobsDir(dir), name), []byte(`{"id":"ffffffffffffffffffffffffffffffff","op":"wipe_all"}`), 0o600)
	called := false
	if err := Process(dir, nil, func(Job) Result { called = true; return Result{OK: true} }); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("job with mismatched id was executed")
	}
	b, err := os.ReadFile(filepath.Join(resultsDir(dir), "0123456789abcdef0123456789abcdef.json"))
	if err != nil || !strings.Contains(string(b), "malformed") {
		t.Fatalf("%v %s", err, b)
	}
	if _, err := os.Stat(filepath.Join(jobsDir(dir), "evil.sh")); err == nil {
		t.Fatal("junk file left in the queue")
	}
	if _, err := BlobPath(dir, "../x"); err == nil {
		t.Fatal("blob traversal accepted")
	}
}

func TestWithdrawLosesToClaim(t *testing.T) {
	dir := t.TempDir()
	_ = Init(dir)
	c := &Client{Dir: dir, Poll: 10 * time.Millisecond, ClaimGrace: 3 * time.Second}
	ran := make(chan struct{}, 1)
	// A slow applier: claims the job, then outlives Do's timeout before answering.
	go func() {
		for i := 0; i < 400; i++ {
			if ents, _ := os.ReadDir(jobsDir(dir)); len(ents) > 0 {
				_ = Process(dir, nil, func(Job) Result {
					time.Sleep(300 * time.Millisecond)
					ran <- struct{}{}
					return Result{OK: true}
				})
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	err := c.Do(context.Background(), Job{Op: OpPutModel, SecretID: "k"}, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("a claimed job's real result must win over the timeout, got %v", err)
	}
	select {
	case <-ran:
	default:
		t.Fatal("job did not run")
	}
}

func TestProcessSkipsWithdrawnJob(t *testing.T) {
	dir := t.TempDir()
	_ = Init(dir)
	c := &Client{Dir: dir}
	name := "00000000000000000001-0123456789abcdef0123456789abcdef.json"
	_ = os.WriteFile(filepath.Join(jobsDir(dir), name), []byte(`{"id":"0123456789abcdef0123456789abcdef","op":"wipe_all"}`), 0o600)
	if !c.withdraw(name) {
		t.Fatal("withdraw of an unclaimed job must succeed")
	}
	if c.withdraw(name) {
		t.Fatal("second withdraw must report false")
	}
	called := false
	if err := Process(dir, nil, func(Job) Result { called = true; return Result{OK: true} }); err != nil || called {
		t.Fatalf("withdrawn job ran: %v %v", err, called)
	}
	// And a claimed job cannot be withdrawn.
	_ = os.WriteFile(filepath.Join(jobsDir(dir), name), []byte(`x`), 0o600)
	_ = os.Rename(filepath.Join(jobsDir(dir), name), filepath.Join(processingDir(dir), name))
	if c.withdraw(name) {
		t.Fatal("withdraw of a claimed job must fail")
	}
}

func TestBlobPathAcceptsPlusInVersionNames(t *testing.T) {
	if _, err := BlobPath(t.TempDir(), "bundle-v0.23.1-synus.2+0000000b0b00.tar.gz"); err != nil {
		t.Fatalf("release-style bundle name rejected: %v", err)
	}
}
