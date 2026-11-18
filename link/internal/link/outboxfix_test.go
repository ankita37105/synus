//go:build unix

package link

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A file moved into the task outbox keeps its own group and mode; FixOutboxGroup re-creates it so
// it takes the directory's group and is group-readable, without touching symlinks.
func TestFixOutboxGroup(t *testing.T) {
	root := t.TempDir()
	task := "task1"
	dir := filepath.Join(root, task)
	if err := os.MkdirAll(dir, 0o2770); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "secret.txt")
	_ = os.WriteFile(outside, []byte("x"), 0o600)
	_ = os.Symlink(outside, filepath.Join(dir, "link.txt"))

	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if di, err := os.Lstat(dir); err != nil || !ownedByCurrentUser(di) {
		t.Fatal("dir we own should pass the owner check")
	}

	done := make(chan error, 1)
	go func() { done <- FixOutboxGroup(root, task) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("FixOutboxGroup hung (FIFO not skipped)")
	}
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0o040 == 0 {
		t.Errorf("mode %v: not group-readable", fi.Mode().Perm())
	}
	di, _ := os.Stat(dir)
	if fi.Sys().(*syscall.Stat_t).Gid != di.Sys().(*syscall.Stat_t).Gid {
		t.Error("file did not take the directory's group")
	}
	if b, _ := os.ReadFile(p); string(b) != "hello" {
		t.Errorf("content changed: %q", b)
	}
	if li, err := os.Lstat(filepath.Join(dir, "link.txt")); err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink should be left alone")
	}
	if oi, _ := os.Stat(outside); oi.Mode().Perm() != 0o600 {
		t.Error("file outside the outbox was touched")
	}
	for _, bad := range []string{"../x", "a/b", ""} {
		if err := FixOutboxGroup(root, bad); err == nil {
			t.Errorf("task %q accepted", bad)
		}
	}
	if err := FixOutboxGroup("", task); err == nil {
		t.Error("empty root accepted")
	}
}
