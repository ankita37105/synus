//go:build !windows

package vaultd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnvJSONRefusesSymlinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "env.json")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvJSON(link); err == nil {
		t.Fatal("readEnvJSON followed a symlink")
	}
	if err := removeEnvJSON(link); err == nil {
		t.Fatal("removeEnvJSON followed a symlink")
	}
	if b, _ := os.ReadFile(victim); string(b) != "keep me" {
		t.Fatalf("victim was modified: %q", b)
	}
}

func TestEnvJSONRefusesWritableParent(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "secrets")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sub, 0o777); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(sub, "env.json")
	if err := os.WriteFile(p, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvJSON(p); err == nil {
		t.Fatal("accepted an other-writable parent")
	}
	if err := os.Chmod(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := readEnvJSON(p); err != nil {
		t.Fatalf("good layout rejected: %v", err)
	}
	if err := removeEnvJSON(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("env.json not removed")
	}
}
