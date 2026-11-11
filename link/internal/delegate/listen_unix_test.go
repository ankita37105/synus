//go:build unix

package delegate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeBroker struct{}

func (fakeBroker) Delegate(_ context.Context, task, goal, target, slug string) (string, string, error) {
	return "child-" + task, "node-x", nil
}
func (fakeBroker) Wait(context.Context, string) (string, string, error) { return "done", "ok", nil }

func TestListenPermissionsAndPeer(t *testing.T) {
	dir, err := os.MkdirTemp("", "sd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "run", "link.sock")
	l, err := Listen(ListenOptions{Path: sock})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Errorf("socket mode %v, want srw-------", fi.Mode())
	}
	if di, _ := os.Stat(filepath.Dir(sock)); di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v, want 0700", di.Mode().Perm())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &Server{Broker: fakeBroker{}, Auth: l.Auth}
	go func() { _ = srv.Serve(ctx, l.Listener); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// The current uid is allowed (it runs "link").
	resp, err := Call(ctx, sock, Request{Op: OpDelegate, TaskID: "t1", Goal: "g"})
	if err != nil || !resp.OK || resp.ChildTaskID != "child-t1" {
		t.Fatalf("%+v %v", resp, err)
	}
	// A second link on the same socket is refused; a stale socket file is replaced.
	if _, err := Listen(ListenOptions{Path: sock}); err == nil || !strings.Contains(err.Error(), "already listening") {
		t.Errorf("second listener: %v", err)
	}
	cancel()
	<-done
	if l2, err := Listen(ListenOptions{Path: sock}); err != nil {
		t.Errorf("stale socket should be replaced: %v", err)
	} else {
		_ = l2.Listener.Close()
	}
	// Anything that is not a socket is never clobbered.
	plain := filepath.Join(dir, "plain")
	_ = os.WriteFile(plain, []byte("x"), 0o600)
	if _, err := Listen(ListenOptions{Path: plain}); err == nil {
		t.Error("must not replace a regular file")
	}
}
