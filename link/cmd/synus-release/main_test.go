package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/link/internal/release"
)

func mustRun(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := run(args, &out, &errb); code != 0 {
		t.Fatalf("%v exited %d: %s", args, code, errb.String())
	}
	return out.String()
}

func TestKeygenSignVerifyStamp(t *testing.T) {
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	mustRun(t, "keygen", "--out", keys)
	var errb bytes.Buffer
	if code := run([]string{"keygen", "--out", keys}, &bytes.Buffer{}, &errb); code == 0 {
		t.Fatal("keygen must refuse to overwrite an existing key")
	}

	art := filepath.Join(dir, "synus-agent-1.0.0.tar.gz")
	_ = os.WriteFile(art, []byte("bundle bytes"), 0o644)
	mustRun(t, "sign", "--key", filepath.Join(keys, "release.key"), "--version", "1.0.0", "--seq", "3", art)
	mustRun(t, "verify", "--pub", filepath.Join(keys, "release.pub"), art)

	raw, _ := os.ReadFile(art + ".manifest.json")
	sigB64, _ := os.ReadFile(art + ".sig")
	sig, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	pubB, _ := os.ReadFile(filepath.Join(keys, "release.pub"))
	pub, _ := release.ParsePublicKey(string(pubB))
	m, err := release.Verify(pub, raw, sig)
	if err != nil || m.Seq != 3 || m.File != "synus-agent-1.0.0.tar.gz" || m.Version != "1.0.0" {
		t.Fatalf("%v %+v", err, m)
	}

	// Changing the artifact after signing must fail verification.
	_ = os.WriteFile(art, []byte("tampered"), 0o644)
	if code := run([]string{"verify", "--pub", filepath.Join(keys, "release.pub"), art}, &bytes.Buffer{}, &bytes.Buffer{}); code == 0 {
		t.Fatal("tampered artifact verified")
	}

	in := filepath.Join(dir, "install.sh")
	outp := filepath.Join(dir, "install.stamped.sh")
	_ = os.WriteFile(in, []byte(`RELEASE_PUBKEY_B64="__SYNUS_RELEASE_PUBKEY__"`+"\n"), 0o644)
	mustRun(t, "stamp-installer", "--pub", filepath.Join(keys, "release.pub"), in, outp)
	b, _ := os.ReadFile(outp)
	if !strings.Contains(string(b), strings.TrimSpace(string(pubB))) {
		t.Fatalf("not stamped: %s", b)
	}
	if fp := mustRun(t, "fingerprint", "--pub", filepath.Join(keys, "release.pub")); strings.TrimSpace(fp) != release.Fingerprint(pub) {
		t.Fatal(fp)
	}
}
