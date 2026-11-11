// Command synus-release manages the offline Ed25519 release key and signs release
// artifacts (agent bundles, synus-link binaries). Run it on an offline machine that
// holds the private key; the hub only ever receives the public outputs.
//
//	synus-release keygen --out DIR
//	synus-release sign --key DIR/release.key --version V --seq N [--name NAME] [--created UNIX] FILE
//	synus-release verify --pub DIR/release.pub FILE
//	synus-release stamp-installer --pub DIR/release.pub IN OUT
//	synus-release fingerprint --pub DIR/release.pub
//
// sign writes FILE.manifest.json (the exact signed bytes) and FILE.sig (base64 signature)
// next to FILE; the hub serves them as X-Synus-Manifest / X-Synus-Signature.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/synus/link/internal/release"
)

// installerPlaceholder is replaced in deploy/node/install.sh by stamp-installer.
const installerPlaceholder = "__SYNUS_RELEASE_PUBKEY__"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	var err error
	switch args[0] {
	case "keygen":
		err = cmdKeygen(args[1:], stdout)
	case "sign":
		err = cmdSign(args[1:], stdout)
	case "verify":
		err = cmdVerify(args[1:], stdout)
	case "stamp-installer":
		err = cmdStamp(args[1:], stdout)
	case "fingerprint":
		err = cmdFingerprint(args[1:], stdout)
	case "-h", "--help", "help":
		usage(stdout)
		return 0
	default:
		usage(stderr)
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "synus-release:", err)
		return 1
	}
	return 0
}

func usage(w io.Writer) {
	fmt.Fprintln(w, `usage:
  synus-release keygen --out DIR
  synus-release sign --key DIR/release.key --version V --seq N [--name NAME] [--created UNIX] FILE
  synus-release verify --pub DIR/release.pub FILE
  synus-release stamp-installer --pub DIR/release.pub IN OUT
  synus-release fingerprint --pub DIR/release.pub

Keep release.key offline (never on the hub). Seq must strictly increase per artifact
kind (agent bundle, synus-link binary); nodes refuse seq <= last installed.`)
}

// parse lets flags appear before or after the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

func cmdKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	dir := fs.String("out", "", "output directory")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	if *dir == "" {
		return errors.New("--out is required")
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		return err
	}
	keyPath := filepath.Join(*dir, "release.key")
	for _, p := range []string{keyPath, filepath.Join(*dir, "release.pub"), filepath.Join(*dir, "release.pub.pem")} {
		if _, err := os.Lstat(p); err == nil {
			return fmt.Errorf("%s already exists; refusing to overwrite a release key", p)
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privPEM, err := release.MarshalPrivateKeyPEM(priv)
	if err != nil {
		return err
	}
	pubPEM, err := release.MarshalPublicKeyPEM(pub)
	if err != nil {
		return err
	}
	if err := writeNew(keyPath, privPEM, 0o600); err != nil {
		return err
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	if err := writeNew(filepath.Join(*dir, "release.pub"), []byte(pubB64+"\n"), 0o644); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(*dir, "release.pub.pem"), pubPEM, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "release key written to %s (keep it OFFLINE)\npublic key: %s\nfingerprint: %s\n",
		keyPath, pubB64, release.Fingerprint(pub))
	fmt.Fprintf(out, "build synus-link with:\n  -ldflags \"-X github.com/synus/link/internal/release.PublicKeyB64=%s\"\n", pubB64)
	return nil
}

func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func cmdSign(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	keyPath := fs.String("key", "", "release private key (PKCS#8 PEM)")
	version := fs.String("version", "", "artifact version")
	seq := fs.Uint64("seq", 0, "release sequence number (strictly increasing)")
	name := fs.String("name", "", "file name recorded in the manifest (default: base name of FILE)")
	created := fs.Int64("created", 0, "creation time, unix seconds (default: now)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || *keyPath == "" || *version == "" || *seq == 0 {
		return errors.New("usage: sign --key K --version V --seq N FILE")
	}
	file := pos[0]
	kb, err := os.ReadFile(*keyPath)
	if err != nil {
		return err
	}
	priv, err := release.ParsePrivateKeyPEM(kb)
	if err != nil {
		return err
	}
	sum, err := hashFile(file)
	if err != nil {
		return err
	}
	m := release.Manifest{Version: *version, SHA256: sum, Seq: *seq, Created: *created, File: *name}
	if m.File == "" {
		m.File = filepath.Base(file)
	}
	if m.Created == 0 {
		m.Created = time.Now().Unix()
	}
	raw, sig, err := release.Sign(priv, m)
	if err != nil {
		return err
	}
	// Self-check before publishing anything.
	if _, err := release.Verify(priv.Public().(ed25519.PublicKey), raw, sig); err != nil {
		return fmt.Errorf("self-verify failed: %w", err)
	}
	if err := os.WriteFile(file+".manifest.json", raw, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(file+".sig", []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "signed %s\n  manifest: %s\n  %s.manifest.json\n  %s.sig\n", file, raw, file, file)
	return nil
}

func loadPub(path string) (ed25519.PublicKey, error) {
	if path == "" {
		return nil, errors.New("--pub is required")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return release.ParsePublicKey(string(b))
}

func cmdVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	pubPath := fs.String("pub", "", "release public key")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return errors.New("usage: verify --pub P FILE")
	}
	pub, err := loadPub(*pubPath)
	if err != nil {
		return err
	}
	file := pos[0]
	raw, err := os.ReadFile(file + ".manifest.json")
	if err != nil {
		return err
	}
	sigB64, err := os.ReadFile(file + ".sig")
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sigB64)))
	if err != nil {
		return errors.New("signature file is not base64")
	}
	m, err := release.Verify(pub, raw, sig)
	if err != nil {
		return err
	}
	sum, err := hashFile(file)
	if err != nil {
		return err
	}
	if sum != m.SHA256 {
		return fmt.Errorf("sha256 mismatch: file %s, manifest %s", sum, m.SHA256)
	}
	fmt.Fprintf(out, "OK %s version=%s seq=%d sha256=%s\n", m.File, m.Version, m.Seq, m.SHA256)
	return nil
}

func cmdStamp(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("stamp-installer", flag.ContinueOnError)
	pubPath := fs.String("pub", "", "release public key")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 2 {
		return errors.New("usage: stamp-installer --pub P IN OUT")
	}
	pub, err := loadPub(*pubPath)
	if err != nil {
		return err
	}
	in, err := os.ReadFile(pos[0])
	if err != nil {
		return err
	}
	if !strings.Contains(string(in), installerPlaceholder) {
		return fmt.Errorf("%s has no %s placeholder", pos[0], installerPlaceholder)
	}
	s := strings.ReplaceAll(string(in), installerPlaceholder, base64.StdEncoding.EncodeToString(pub))
	if err := os.WriteFile(pos[1], []byte(s), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(out, "stamped %s with release key %s\n", pos[1], release.Fingerprint(pub))
	return nil
}

func cmdFingerprint(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("fingerprint", flag.ContinueOnError)
	pubPath := fs.String("pub", "", "release public key")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	pub, err := loadPub(*pubPath)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, release.Fingerprint(pub))
	return nil
}
