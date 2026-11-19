//go:build ignore

// sign_manifest.go - offline ed25519 release signing for Synus (docs/RELEASE-SIGNING.md).
// Standard library only; run it with `go run`:
//
//	go run scripts/release/sign_manifest.go keygen [-out DIR]
//	    Writes DIR/release.key (private, 0600: base64 32-byte seed) and
//	    DIR/release.pub (public: "synus-release-ed25519 <base64>"). Default DIR: current dir.
//	    Refuses to overwrite existing files.
//	go run scripts/release/sign_manifest.go sign MANIFEST
//	    Reads the private key from $SYNUS_RELEASE_SIGNING_KEY (the base64 seed / 64-byte
//	    private key, or a path to a file holding it) and writes MANIFEST.sig: the base64
//	    detached signature of MANIFEST's exact bytes, plus a newline.
//	go run scripts/release/sign_manifest.go verify MANIFEST PUBKEY
//	    PUBKEY is base64, or a path to a release.pub file. Exit 0 when MANIFEST.sig verifies.
//	go run scripts/release/sign_manifest.go pubkey
//	    Prints the public key of $SYNUS_RELEASE_SIGNING_KEY (for ldflags / release.pub).
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "sign_manifest: "+format+"\n", a...)
	os.Exit(1)
}

func decode(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

// valueOrFile returns the contents of v when it names an existing file, else v itself.
func valueOrFile(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, "\n") {
		return v
	}
	if b, err := os.ReadFile(v); err == nil {
		return strings.TrimSpace(string(b))
	}
	return v
}

func privateKey() ed25519.PrivateKey {
	raw := valueOrFile(os.Getenv("SYNUS_RELEASE_SIGNING_KEY"))
	if raw == "" {
		die("SYNUS_RELEASE_SIGNING_KEY is not set")
	}
	b, err := decode(lastField(raw))
	if err != nil {
		die("SYNUS_RELEASE_SIGNING_KEY is not base64")
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b)
	case ed25519.PrivateKeySize:
		k := ed25519.PrivateKey(b)
		if !k.Public().(ed25519.PublicKey).Equal(ed25519.NewKeyFromSeed(b[:32]).Public()) {
			die("SYNUS_RELEASE_SIGNING_KEY: inconsistent 64-byte private key")
		}
		return k
	default:
		die("SYNUS_RELEASE_SIGNING_KEY must be a 32-byte seed or 64-byte private key (got %d bytes)", len(b))
	}
	return nil
}

// lastField drops comment lines and a leading label ("synus-release-ed25519 <key>").
func lastField(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		return f[len(f)-1]
	}
	return ""
}

func publicKeys(arg string) []ed25519.PublicKey {
	var keys []ed25519.PublicKey
	for _, line := range strings.Split(valueOrFile(arg), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		b, err := decode(f[len(f)-1])
		if err != nil || len(b) != ed25519.PublicKeySize {
			die("invalid public key")
		}
		keys = append(keys, ed25519.PublicKey(b))
	}
	if len(keys) == 0 {
		die("no public key given")
	}
	return keys
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func main() {
	if len(os.Args) < 2 {
		die("usage: sign_manifest.go keygen [-out DIR] | sign MANIFEST | verify MANIFEST PUBKEY | pubkey")
	}
	enc := base64.StdEncoding.EncodeToString
	switch os.Args[1] {
	case "keygen":
		dir := "."
		if len(os.Args) == 4 && os.Args[2] == "-out" {
			dir = os.Args[3]
		} else if len(os.Args) != 2 {
			die("usage: sign_manifest.go keygen [-out DIR]")
		}
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			die("keygen: %v", err)
		}
		kp, pp := filepath.Join(dir, "release.key"), filepath.Join(dir, "release.pub")
		for _, p := range []string{kp, pp} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				die("%s already exists; refusing to overwrite", p)
			}
		}
		if err := writeNew(kp, []byte(enc(priv.Seed())+"\n"), 0o600); err != nil {
			die("write %s: %v", kp, err)
		}
		if err := writeNew(pp, []byte("synus-release-ed25519 "+enc(pub)+"\n"), 0o644); err != nil {
			die("write %s: %v", pp, err)
		}
		fmt.Printf("private key: %s (keep offline; pass its contents as SYNUS_RELEASE_SIGNING_KEY)\n", kp)
		fmt.Printf("public key:  %s\n", pp)
		fmt.Printf("ldflags:     -X github.com/synus/link/internal/update.ReleasePublicKey=%s\n", enc(pub))
	case "sign":
		if len(os.Args) != 3 {
			die("usage: sign_manifest.go sign MANIFEST")
		}
		priv := privateKey()
		m, err := os.ReadFile(os.Args[2])
		if err != nil {
			die("read manifest: %v", err)
		}
		sig := ed25519.Sign(priv, m)
		if !ed25519.Verify(priv.Public().(ed25519.PublicKey), m, sig) {
			die("signature self-check failed")
		}
		out := os.Args[2] + ".sig"
		tmp := out + ".tmp"
		if err := os.WriteFile(tmp, []byte(enc(sig)+"\n"), 0o644); err != nil {
			die("write %s: %v", tmp, err)
		}
		if err := os.Rename(tmp, out); err != nil {
			die("rename %s: %v", out, err)
		}
		fmt.Printf("signed %s -> %s (key %s)\n", os.Args[2], out, enc(priv.Public().(ed25519.PublicKey)))
	case "verify":
		if len(os.Args) != 4 {
			die("usage: sign_manifest.go verify MANIFEST PUBKEY")
		}
		m, err := os.ReadFile(os.Args[2])
		if err != nil {
			die("read manifest: %v", err)
		}
		sb, err := os.ReadFile(os.Args[2] + ".sig")
		if err != nil {
			die("read signature: %v", err)
		}
		sig, err := decode(string(sb))
		if err != nil || len(sig) != ed25519.SignatureSize {
			die("malformed signature file")
		}
		for _, k := range publicKeys(os.Args[3]) {
			if ed25519.Verify(k, m, sig) {
				fmt.Println("signature OK")
				return
			}
		}
		die("signature does NOT verify")
	case "pubkey":
		fmt.Println(enc(privateKey().Public().(ed25519.PublicKey)))
	default:
		die("unknown command %q", os.Args[1])
	}
}
