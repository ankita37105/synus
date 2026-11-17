package keyd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSharedRequiresMasterKey(t *testing.T) {
	_, err := ResolveMaster(t.TempDir(), MasterEnv{Shared: true, TokenSecret: strings.Repeat("t", 40)})
	if err == nil || !strings.Contains(err.Error(), "SYNUS_MASTER_KEY") {
		t.Fatalf("want refusal, got %v", err)
	}
	if _, err := ResolveMaster(t.TempDir(), MasterEnv{Shared: true, MasterKey: "master-key-master-key-master-key!"}); err != nil {
		t.Fatalf("shared with master key: %v", err)
	}
	// Non-shared behaviour unchanged: token secret alone still works.
	if _, err := ResolveMaster(t.TempDir(), MasterEnv{TokenSecret: strings.Repeat("t", 40)}); err != nil {
		t.Fatalf("non-shared: %v", err)
	}
}

func TestKeyFileRejectsSymlinkAndBadType(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keyd")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "evil.key")
	if err := os.WriteFile(target, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "master.key")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := loadOrCreateKeyFile(dir); err == nil {
		t.Fatal("symlinked master.key accepted")
	}
	// master.key as a directory is refused too.
	dir2 := filepath.Join(t.TempDir(), "keyd")
	if err := os.MkdirAll(filepath.Join(dir2, "master.key"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOrCreateKeyFile(dir2); err == nil {
		t.Fatal("directory master.key accepted")
	}
	// A symlinked keyd dir is refused.
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "keyd")
	if err := os.Symlink(real, link); err == nil {
		if _, err := loadOrCreateKeyFile(link); err == nil {
			t.Fatal("symlinked keyd dir accepted")
		}
	}
}
