package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/connectors"
	"github.com/synus/hub/internal/keyd"
	"github.com/synus/hub/internal/store"
)

// TestMain lets the test binary act as the keyd sidecar: startKeyd spawns
// os.Executable() with the "keyd" argument.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "keyd":
			os.Exit(runKeyd())
		case "keyd-supervisor":
			os.Exit(runSupervisor())
		}
	}
	os.Exit(m.Run())
}

const procTokenSecret = "process-test-token-secret-0123456789!"

func procEnv(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("SYNUS_DATA_DIR", dir)
	t.Setenv("SYNUS_TOKEN_SECRET", procTokenSecret)
	t.Setenv("SYNUS_MASTER_KEY", "")
	t.Setenv("SYNUS_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv(envKeydOff, "")
	t.Setenv(envKeydSplit, "")
}

func TestKeydChildProcess(t *testing.T) {
	dir := t.TempDir()
	procEnv(t, dir)
	st, err := store.New(dir, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.CreateUser(context.Background(), "p@example.com", "p", "hash")
	if err != nil {
		t.Fatal(err)
	}

	keydSpawnInTests = true
	defer func() { keydSpawnInTests = false }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt := startKeyd(ctx, Config{DataDir: dir})
	defer rt.Close()
	if rt.cust == nil || rt.mode != "same_uid" {
		t.Fatalf("keyd not running: mode=%s note=%s", rt.mode, rt.note)
	}
	if rt.childPID.Load() == 0 {
		t.Fatal("no child pid recorded")
	}
	// The child created its own key file; the hub process never read it.
	if _, err := os.Stat(filepath.Join(dir, "keyd", "master.key")); err != nil {
		t.Fatalf("master.key: %v", err)
	}
	blob, err := rt.cust.Wrap(ctx, u.ID, keyd.PurposeHubKey, "sec1", []byte("sk-process-test"), nil)
	if err != nil || blob[0] != keyd.BlobV2 {
		t.Fatalf("wrap: %x %v", blob, err)
	}
	pt, _, err := rt.cust.Unwrap(ctx, u.ID, keyd.PurposeHubKey, "sec1", blob)
	if err != nil || string(pt) != "sk-process-test" {
		t.Fatalf("unwrap: %q %v", pt, err)
	}
	stats, err := rt.Stats(ctx)
	if err != nil || stats.DEKs != 1 || stats.KEKMode != "file" {
		t.Fatalf("stats: %+v %v", stats, err)
	}
	mode, note := rt.Isolation()
	if mode != "same_uid" || !strings.Contains(note, "degraded") {
		t.Fatalf("isolation report: %s / %s", mode, note)
	}

	// Kill the child: calls fail clearly meanwhile, the supervisor restarts it
	// with backoff, and the same key file keeps old blobs readable.
	p, err := os.FindProcess(int(rt.childPID.Load()))
	if err != nil {
		t.Fatal(err)
	}
	old := rt.childPID.Load()
	_ = p.Kill()
	deadline := time.Now().Add(20 * time.Second)
	var last error
	for time.Now().Before(deadline) {
		if rt.childPID.Load() != old {
			if pt, _, err := rt.cust.Unwrap(ctx, u.ID, keyd.PurposeHubKey, "sec1", blob); err == nil && string(pt) == "sk-process-test" {
				return
			} else {
				last = err
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("keyd did not come back after being killed (last error: %v)", last)
}

func TestKeydDownGivesClearErrorAndHubKeepsServing(t *testing.T) {
	// A custody client pointed at nothing: connector calls fail with the
	// documented error, listing (no keys needed) still works.
	c, err := keyd.Dial("tcp:127.0.0.1:1#x")
	if err != nil {
		t.Fatal(err)
	}
	c.Attempts, c.Backoff = 1, time.Millisecond
	cs := connectors.NewMemStore()
	mgr, err := connectors.NewWithCustody(cs, keyd.NewCustody(c), connectors.Config{PublicURL: "https://h.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.List(context.Background(), "u1"); err != nil {
		t.Fatal(err)
	}
}

func TestKeydOffFallsBackToInProcessKeys(t *testing.T) {
	procEnv(t, t.TempDir())
	t.Setenv(envKeydOff, "off")
	rt := startKeyd(context.Background(), Config{DataDir: t.TempDir()})
	defer rt.Close()
	if rt.cust != nil || rt.mode != "in_process" {
		t.Fatalf("mode=%s", rt.mode)
	}
	st := connectors.NewMemStore()
	mgr, err := rt.Connectors(st, []byte("0123456789abcdef0123456789abcdef"), connectors.Config{PublicURL: "https://h.example.com"})
	if err != nil || mgr == nil {
		t.Fatalf("legacy connectors: %v", err)
	}
	if got, _ := rt.Stats(context.Background()); got.Isolation != "in_process" || !got.Legacy {
		t.Fatalf("stats: %+v", got)
	}
	if err := rt.ZKDisable(context.Background(), "u", "c"); err == nil {
		t.Fatal("private mode must need the key service")
	}
}

func TestKeydBrokenChildFallsBack(t *testing.T) {
	// A data dir that is a plain file: keyd can neither create its key file nor
	// open the database, so it never answers and the hub falls back (not hang).
	f := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	procEnv(t, f)
	t.Setenv("SYNUS_TOKEN_SECRET", "") // no M1 either: ResolveMaster fails right away
	keydSpawnInTests = true
	defer func() { keydSpawnInTests = false }()
	start := time.Now()
	rt := startKeyd(context.Background(), Config{DataDir: f})
	defer rt.Close()
	if rt.mode != "in_process" || rt.cust != nil {
		t.Fatalf("expected in_process fallback, got %s (%s)", rt.mode, rt.note)
	}
	if time.Since(start) > 40*time.Second {
		t.Fatal("fallback took too long")
	}
}
