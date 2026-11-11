//go:build linux

package delegate

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestPeerUIDIsOurs(t *testing.T) {
	dir, _ := os.MkdirTemp("", "sp")
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", ln.Addr().String())
		if err == nil {
			defer c.Close()
			buf := make([]byte, 1)
			_, _ = c.Read(buf)
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	uid, err := peerUID(c)
	if err != nil || uid != os.Getuid() {
		t.Fatalf("peerUID = %d, %v; want %d", uid, err, os.Getuid())
	}
	// And the auth function built on it rejects a set that lacks us.
	if err := AuthFor(map[int]bool{os.Getuid() + 1: true}, peerUID)(c); err == nil {
		t.Error("a uid outside the allowed set must be refused")
	}
	if err := AuthFor(map[int]bool{os.Getuid(): true}, peerUID)(c); err != nil {
		t.Error(err)
	}
}
