//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestPrepareKeydDirRefusals(t *testing.T) {
	me := os.Geteuid()
	// Symlink planted in place of /data/keyd.
	data := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(data, "keyd")); err != nil {
		t.Fatal(err)
	}
	if err := prepareKeydDir(filepath.Join(data, "keyd"), keydUID, hubGID, false); err == nil {
		t.Fatal("symlink accepted")
	}
	// Regular file in place of the directory.
	data2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(data2, "keyd"), nil, 0o600)
	if err := prepareKeydDir(filepath.Join(data2, "keyd"), keydUID, hubGID, false); err == nil {
		t.Fatal("file accepted")
	}
	// Directory owned by a third uid (here: the test user, who is neither root
	// nor keydUID): refused without chowning, even for adopt when it is not the
	// hub uid.
	if me != 0 && me != keydUID {
		d := filepath.Join(t.TempDir(), "keyd")
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		err := prepareKeydDir(d, keydUID, hubGID, false)
		if err == nil || !strings.Contains(err.Error(), "neither root nor") {
			t.Fatalf("hub-owned dir accepted: %v", err)
		}
		if me != hubUID {
			if err := prepareKeydDir(d, keydUID, hubGID, true); err == nil {
				t.Fatal("adopt accepted a non-hub owner")
			}
		}
		fi, _ := os.Stat(d)
		if fi.Sys().(*syscall.Stat_t).Uid != uint32(me) {
			t.Fatal("directory was chowned despite refusal")
		}
	}
}

func TestPrepareKeydDirFirstCreationAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	data := t.TempDir()
	d := filepath.Join(data, "keyd")
	if err := prepareKeydDir(d, keydUID, hubGID, false); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(d)
	if st := fi.Sys().(*syscall.Stat_t); int(st.Uid) != keydUID || fi.Mode().Perm() != 0o710 {
		t.Fatalf("owner=%d mode=%v", st.Uid, fi.Mode())
	}
	// Second run (already keyd-owned) is a no-op success.
	if err := prepareKeydDir(d, keydUID, hubGID, false); err != nil {
		t.Fatal(err)
	}
	// Hub-owned directory is refused, then adopted with the override.
	h := filepath.Join(data, "hub")
	_ = os.Mkdir(h, 0o700)
	_ = os.Chown(h, hubUID, hubGID)
	if err := prepareKeydDir(h, keydUID, hubGID, false); err == nil {
		t.Fatal("hub-owned accepted")
	}
	if err := prepareKeydDir(h, keydUID, hubGID, true); err != nil {
		t.Fatal(err)
	}
}
