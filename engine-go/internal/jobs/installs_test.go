package jobs

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
)

// A hub restart loses the in-memory install jobs; the first sweep after it turns
// the nodes stuck in installing / pending_host_confirm into errors.
func TestSweepFailsStuckInstallsAfterRestart(t *testing.T) {
	dir := t.TempDir()
	key := []byte("0123456789abcdef0123456789abcdef")
	st, err := store.New(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "a@example.com", "A", "h")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name, status string) contracts.Node {
		n, err := st.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: name, Port: 22, Status: status})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	stuck := mk("a", contracts.NodeStatusInstalling)
	pending := mk("b", contracts.NodeStatusPendingHostConfirm)
	online := mk("c", contracts.NodeStatusOnline)
	st.Close()

	st, err = store.New(dir, key) // "restart"
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var notified atomic.Int64
	later := time.Now().Add(time.Hour)
	rt := NewLocal(st.(Janitor), Options{StaleEvery: 10 * time.Millisecond, PurgeEvery: time.Hour,
		Now:             func() time.Time { return later },
		OnStaleInstalls: func(_ context.Context, ns []contracts.Node) { notified.Add(int64(len(ns))) }})
	defer rt.Close()

	deadline := time.Now().Add(3 * time.Second)
	for {
		a, _ := st.GetNode(ctx, u.ID, stuck.ID)
		b, _ := st.GetNode(ctx, u.ID, pending.ID)
		if a.Status == contracts.NodeStatusError && b.Status == contracts.NodeStatusError {
			if a.InstallError != StaleInstallCode {
				t.Fatalf("install_error = %q", a.InstallError)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stuck installs not failed: %q %q", a.Status, b.Status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if c, _ := st.GetNode(ctx, u.ID, online.ID); c.Status == contracts.NodeStatusError {
		t.Fatal("healthy node must not be touched")
	}
	if notified.Load() != 2 {
		t.Fatalf("OnStaleInstalls saw %d nodes", notified.Load())
	}
}

// The stuck-install threshold follows the SSH install timeout plus a margin, so a
// job still within its allowed time is never failed.
func TestStaleInstallThresholdFollowsInstallTimeout(t *testing.T) {
	if got := (Options{}).withDefaults().StaleInstallAfter; got != 55*time.Minute {
		t.Fatalf("default = %v, want 55m", got)
	}
	if got := (Options{InstallTimeout: 90 * time.Minute}).withDefaults().StaleInstallAfter; got != 100*time.Minute {
		t.Fatalf("90m timeout = %v, want 100m", got)
	}
	if got := (Options{InstallTimeout: time.Hour, StaleInstallAfter: 3 * time.Hour}).withDefaults().StaleInstallAfter; got != 3*time.Hour {
		t.Fatalf("explicit override lost: %v", got)
	}
}

func TestSweepSparesInstallWithinTimeout(t *testing.T) {
	st, err := store.New(t.TempDir(), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "a@example.com", "A", "h")
	n, err := st.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: "a", Port: 22, Status: contracts.NodeStatusInstalling})
	if err != nil {
		t.Fatal(err)
	}
	opt := Options{Now: func() time.Time { return time.Now().Add(40 * time.Minute) }}.withDefaults()
	if _, err := (sweeper{j: st.(Janitor), opt: opt}).staleNodes(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetNode(ctx, u.ID, n.ID); got.Status != contracts.NodeStatusInstalling {
		t.Fatalf("install 40m in was failed: %q", got.Status)
	}
	opt.Now = func() time.Time { return time.Now().Add(70 * time.Minute) }
	if _, err := (sweeper{j: st.(Janitor), opt: opt}).staleNodes(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetNode(ctx, u.ID, n.ID); got.Status != contracts.NodeStatusError {
		t.Fatalf("install 70m in not failed: %q", got.Status)
	}
}
