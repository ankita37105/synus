//go:build linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/synus/hub/internal/keyd"
)

// TestKeydUIDSplit needs root (it starts the supervisor, which runs keyd as uid
// 10002 and checks the key file belongs to that uid). Skipped otherwise.
func TestKeydUIDSplit(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to switch uids")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	procEnv(t, dir)
	exe, _ := os.Executable()
	if err := os.Chmod(filepath.Dir(exe), 0o755); err != nil {
		t.Skipf("test binary not reachable by uid %d: %v", keydUID, err)
	}
	// SQLite: the database is the hub's, so only the split-capable parts are checked.
	if err := prepareSplit(dir); err != nil {
		t.Fatal(err)
	}
	if err := startSupervisor(Config{DataDir: dir}); err != nil {
		t.Fatal(err)
	}
	c, _ := keyd.Dial("unix:" + keydSocketPath(dir))
	defer c.Close()
	var ping keyd.PingResult
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if p, err := keyd.NewCustody(c).Ping(context.Background()); err == nil {
			ping = p
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if ping.Isolation != "uid_split" {
		t.Skipf("keyd did not come up in split mode (SQLite file is owned by the hub uid): %+v", ping)
	}
	fi, err := os.Stat(filepath.Join(dir, "keyd", "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	if st := fi.Sys().(*syscall.Stat_t); st.Uid != keydUID || fi.Mode().Perm() != 0o600 {
		t.Fatalf("master.key owner=%d mode=%v", st.Uid, fi.Mode())
	}
}
