package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func sample() Manifest {
	return Manifest{Version: "1.2.3", SHA256: strings.Repeat("ab", 32), Seq: 7, Created: 1700000000, File: "synus-agent-1.2.3.tar.gz"}
}

func TestCanonicalForm(t *testing.T) {
	got := string(sample().Canonical())
	want := `{"created":1700000000,"file":"synus-agent-1.2.3.tar.gz","seq":7,"sha256":"` + strings.Repeat("ab", 32) + `","version":"1.2.3"}`
	if got != want {
		t.Fatalf("canonical\n got %s\nwant %s", got, want)
	}
}

func TestSignVerifyAccept(t *testing.T) {
	pub, priv := testKey(t)
	raw, sig, err := Sign(priv, sample())
	if err != nil {
		t.Fatal(err)
	}
	m, err := Verify(pub, raw, sig)
	if err != nil || m != sample() {
		t.Fatalf("verify: %v %+v", err, m)
	}
	// Round trip through the header encoding the hub uses.
	r2, s2, err := DecodeHeaders(base64.StdEncoding.EncodeToString(raw), base64.StdEncoding.EncodeToString(sig))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(pub, r2, s2); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRejects(t *testing.T) {
	pub, priv := testKey(t)
	otherPub, _ := testKey(t)
	raw, sig, _ := Sign(priv, sample())

	if _, err := Verify(otherPub, raw, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong key: %v", err)
	}
	tampered := []byte(strings.Replace(string(raw), `"seq":7`, `"seq":9`, 1))
	if _, err := Verify(pub, tampered, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered: %v", err)
	}
	if _, err := Verify(pub, raw, nil); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("unsigned: %v", err)
	}
	if _, _, err := DecodeHeaders("", ""); !errors.Is(err, ErrUnsigned) {
		t.Fatalf("missing headers: %v", err)
	}
	if _, err := Verify(nil, raw, sig); !errors.Is(err, ErrNoPinnedKey) {
		t.Fatalf("no key: %v", err)
	}
	// Validly signed but not canonical (whitespace) must be refused.
	nonCanon := []byte(strings.Replace(string(raw), `,"file"`, `, "file"`, 1))
	if _, err := Verify(pub, nonCanon, ed25519.Sign(priv, nonCanon)); err == nil {
		t.Fatal("non-canonical manifest accepted")
	}
	// Duplicate keys (a classic parser-differential trick) are not canonical either.
	dup := []byte(strings.Replace(string(raw), `{"created"`, `{"seq":99,"created"`, 1))
	if _, err := Verify(pub, dup, ed25519.Sign(priv, dup)); err == nil {
		t.Fatal("duplicate-key manifest accepted")
	}
}

func TestCheckSeqRejectsDowngrade(t *testing.T) {
	m := sample() // seq 7, version 1.2.3
	if err := CheckSeq(m, 6, "1.2.2"); err != nil {
		t.Fatal(err)
	}
	if err := CheckSeq(m, 7, "1.2.3"); err != nil {
		t.Fatalf("same release reinstall should be ok: %v", err)
	}
	if err := CheckSeq(m, 7, "1.2.2"); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("equal seq other version: %v", err)
	}
	if err := CheckSeq(m, 8, "9.9.9"); !errors.Is(err, ErrDowngrade) {
		t.Fatalf("older seq: %v", err)
	}
}

func TestPinnedKeyPrecedenceAndPEM(t *testing.T) {
	pub, priv := testKey(t)
	dir := t.TempDir()
	f := filepath.Join(dir, "release.pub")
	if _, err := PinnedKey(filepath.Join(dir, "missing")); !errors.Is(err, ErrNoPinnedKey) {
		t.Fatalf("missing: %v", err)
	}
	_ = os.WriteFile(f, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0o644)
	k, err := PinnedKey(f)
	if err != nil || !k.Equal(pub) {
		t.Fatalf("file key: %v", err)
	}
	other, _ := testKey(t)
	old := PublicKeyB64
	PublicKeyB64 = base64.StdEncoding.EncodeToString(other)
	defer func() { PublicKeyB64 = old }()
	if k, _ := PinnedKey(f); !k.Equal(other) {
		t.Fatal("compiled-in key must win over the file")
	}
	pemB, _ := MarshalPublicKeyPEM(pub)
	if k, err := ParsePublicKey(string(pemB)); err != nil || !k.Equal(pub) {
		t.Fatalf("pem: %v", err)
	}
	privPEM, _ := MarshalPrivateKeyPEM(priv)
	if p2, err := ParsePrivateKeyPEM(privPEM); err != nil || !p2.Equal(priv) {
		t.Fatalf("priv pem: %v", err)
	}
}
