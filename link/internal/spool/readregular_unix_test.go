//go:build unix

package spool

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadRegularRejectsFIFOAndSymlinkWithoutBlocking(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	real := filepath.Join(dir, "real")
	_ = os.WriteFile(real, []byte("x"), 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { _, err := readRegular(fifo, 100); done <- err }()
	go func() { _, err := readRegular(link, 100); done <- err }()
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if !errors.Is(err, errNotRegular) {
				t.Fatalf("want errNotRegular, got %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("readRegular blocked")
		}
	}
	if _, err := readRegular(real, 100); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(real, 0); !errors.Is(err, errTooLarge) {
		t.Fatalf("want errTooLarge, got %v", err)
	}
}
