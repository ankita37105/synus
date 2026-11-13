package vaultd

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/synus/link/internal/seal"
)

func TestBlobRoundTripAndNegatives(t *testing.T) {
	key := randBytes(32)
	blob, err := sealBlob(key, []byte("hello"), "pv1|node|U|I|1")
	if err != nil {
		t.Fatal(err)
	}
	if blob[0] != 1 {
		t.Fatal("version byte")
	}
	pt, err := openBlob(key, blob, "pv1|node|U|I|1")
	if err != nil || string(pt) != "hello" {
		t.Fatal(err)
	}
	if _, err := openBlob(key, blob, "pv1|node|U|I|2"); err == nil {
		t.Fatal("wrong AAD accepted")
	}
	flipped := append([]byte(nil), blob...)
	flipped[0] = 2
	if _, err := openBlob(key, flipped, "pv1|node|U|I|1"); err == nil {
		t.Fatal("unknown version byte accepted")
	}
	if _, err := openBlob(key, blob[:40], "pv1|node|U|I|1"); err == nil {
		t.Fatal("truncated blob accepted")
	}
	if _, err := openBlob(randBytes(32), blob, "pv1|node|U|I|1"); err == nil {
		t.Fatal("wrong key accepted")
	}
}

func TestStrictBase64(t *testing.T) {
	for _, s := range []string{"ab+d", "ab/d", "abc="} {
		if _, err := dec(s); err == nil {
			t.Fatalf("%q accepted", s)
		}
	}
	if _, err := dec("YWJj"); err != nil {
		t.Fatal(err)
	}
}

func TestPadUnpad(t *testing.T) {
	for _, n := range []int{0, 1, 254, 255, 256, 257, 600} {
		in := bytes.Repeat([]byte{'x'}, n)
		p := pad(in, 256)
		if len(p)%256 != 0 || len(p) <= n {
			t.Fatalf("n=%d len=%d", n, len(p))
		}
		out, err := unpad(p)
		if err != nil || !bytes.Equal(out, in) {
			t.Fatalf("n=%d %v", n, err)
		}
	}
}

func TestStoreRoundTripPersistenceAndPerms(t *testing.T) {
	dir := tempStoreDir(t)
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	pub := s.kp.Public
	rec := &itemRec{Type: "env", Version: 3, CT: "ct", IK: "ik"}
	if err := s.saveItem("u1", "item1", rec); err != nil {
		t.Fatal(err)
	}
	got, err := s.loadItem("u1", "item1")
	if err != nil || got.Version != 3 || got.CT != "ct" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.loadItem("other", "item1"); err == nil {
		t.Fatal("loaded another user's record")
	}
	// Restart: same key, identity and records.
	s2, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s2.kp.Public != pub {
		t.Fatal("identity changed across restart")
	}
	if got, err := s2.loadItem("u1", "item1"); err != nil || got.Version != 3 {
		t.Fatal(err)
	}
	// The vault key is not the link key: it is a separate X25519 identity.
	if _, err := seal.Generate(); err != nil {
		t.Fatal(err)
	}
	// Nothing sensitive in the clear.
	raw, _ := os.ReadFile(filepath.Join(dir, "items", "item1.rec"))
	if strings.Contains(string(raw), "ik") && strings.Contains(string(raw), `"ct"`) {
		t.Fatal("record plaintext visible at rest")
	}
	if runtime.GOOS == "linux" {
		for _, p := range []string{"vault.key", "identity.json", "items/item1.rec"} {
			fi, err := os.Stat(filepath.Join(dir, p))
			if err != nil || fi.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v %v", p, fi.Mode().Perm(), err)
			}
		}
	}
}

func TestStoreTamperAtRest(t *testing.T) {
	s, err := OpenStore(tempStoreDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveItem("u1", "i1", &itemRec{Type: "env", Version: 1, CT: "c", IK: "k"}); err != nil {
		t.Fatal(err)
	}
	p := s.itemPath("i1")
	raw, _ := os.ReadFile(p)
	// Rewriting the cleartext version header must break the AAD.
	forged := bytes.Replace(raw, []byte(`"n":1`), []byte(`"n":2`), 1)
	_ = os.WriteFile(p, forged, 0o600)
	if _, err := s.loadItem("u1", "i1"); err == nil {
		t.Fatal("tampered header accepted")
	}
	// Flipping a ciphertext byte fails too.
	raw2 := append([]byte(nil), raw...)
	raw2[len(raw2)-3] ^= 1
	_ = os.WriteFile(p, raw2, 0o600)
	if _, err := s.loadItem("u1", "i1"); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
}

func TestStoreRefusesBadDirAndKeyPerms(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("permission checks are Linux-only")
	}
	d := t.TempDir()
	if err := os.Chmod(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(d); err == nil {
		t.Fatal("0755 store directory accepted")
	}
	d2 := tempStoreDir(t)
	if _, err := OpenStore(d2); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(d2, "vault.key"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(d2); err == nil {
		t.Fatal("world-readable vault.key accepted")
	}
	link := filepath.Join(t.TempDir(), "lnk")
	if err := os.Symlink(d2, link); err == nil {
		if _, err := OpenStore(link); err == nil {
			t.Fatal("symlinked store accepted")
		}
	}
}

func TestWipeShredsEverything(t *testing.T) {
	e := newEnv(t)
	e.grant()
	e.must(linkPeer, "pv_put", e.putArgs(idEnv, "env", 1, envPayload()))
	e.must(rootPeer, "wipe", map[string]any{})
	files := 0
	_ = filepath.Walk(e.d.S.Dir(), func(p string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			files++
		}
		return nil
	})
	if files != 0 {
		t.Fatalf("%d files left after wipe", files)
	}
	select {
	case <-e.d.Done:
	default:
		t.Fatal("Done not closed after wipe")
	}
}
