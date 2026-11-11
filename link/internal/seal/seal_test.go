package seal

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/box"
)

func TestOpenSealedVector(t *testing.T) {
	kp, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	ct, err := box.SealAnonymous(nil, []byte("sk-test-123"), &kp.Public, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, enc := range map[string]*base64.Encoding{
		"std": base64.StdEncoding, "rawstd": base64.RawStdEncoding,
		"url": base64.URLEncoding, "rawurl": base64.RawURLEncoding,
	} {
		t.Run(name, func(t *testing.T) {
			pt, err := kp.OpenB64(enc.EncodeToString(ct))
			if err != nil || string(pt) != "sk-test-123" {
				t.Fatalf("got %q, %v", pt, err)
			}
		})
	}
}

func TestOpenWrongKeyAndTamper(t *testing.T) {
	a, _ := Generate()
	b, _ := Generate()
	ct, _ := box.SealAnonymous(nil, []byte("x"), &a.Public, rand.Reader)
	if _, err := b.Open(ct); err != ErrOpen {
		t.Fatalf("wrong key: %v", err)
	}
	ct[len(ct)-1] ^= 1
	if _, err := a.Open(ct); err != ErrOpen {
		t.Fatalf("tamper: %v", err)
	}
	if _, err := a.OpenB64("!!!"); err == nil {
		t.Fatal("expected base64 error")
	}
}

func TestLoadOrCreatePersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "link", "key")
	k1, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreate(path)
	if err != nil {
		t.Fatal(err)
	}
	if k1.Public != k2.Public || k1.Private != k2.Private {
		t.Fatal("key changed across loads")
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(path)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm %v", st.Mode().Perm())
		}
	}
	// Sealing to the reloaded public key must open.
	ct, _ := box.SealAnonymous(nil, []byte("hi"), &k2.Public, rand.Reader)
	if pt, err := k1.Open(ct); err != nil || string(pt) != "hi" {
		t.Fatalf("%q %v", pt, err)
	}
}

func TestCorruptKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(path, []byte("nothex"), 0o600)
	if _, err := LoadOrCreate(path); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadNeverCreates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if _, err := Load(path, nil); !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("Load created a key file")
	}
	k, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(path, 0o644)
	}
	var warned string
	k2, err := Load(path, func(s string) { warned = s })
	if err != nil || k2.Public != k.Public {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && !strings.Contains(warned, "0600") {
		t.Fatalf("expected a mode warning, got %q", warned)
	}
	if fp := k.Fingerprint(); len(fp) != 39 {
		t.Fatalf("fingerprint %q", fp)
	}
}
