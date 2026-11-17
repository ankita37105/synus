//go:build linux

package keyd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestKeyFileModeEnforced(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keyd")
	k1, err := loadOrCreateKeyFile(dir)
	if err != nil || len(k1) != 32 {
		t.Fatalf("create: %v", err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "master.key")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if _, err := loadOrCreateKeyFile(dir); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, "master.key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeyFile(dir); err == nil {
		t.Fatal("world-readable master.key accepted")
	}
}
