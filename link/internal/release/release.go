// Package release verifies (and, for the offline release tool, creates) signed
// release manifests: docs/SYNUS-API.md, "Signed releases".
//
// A manifest is {version, sha256, seq, created, file}. It is signed with an offline
// Ed25519 release key; the signature covers the exact manifest bytes, which must be
// the canonical encoding (keys sorted, no whitespace, no trailing newline). Requiring
// the canonical form rules out duplicate-key and whitespace games between parsers.
// The hub relays both as base64 headers (X-Synus-Manifest, X-Synus-Signature) and never
// holds the private key.
package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/synus/link/internal/fingerprint"
)

// PublicKeyB64 is the pinned release public key (std base64 of the raw 32 bytes),
// compiled in with
//
//	-ldflags "-X github.com/synus/link/internal/release.PublicKeyB64=<base64>"
//
// When empty, the key is read from PubKeyFile, which install.sh writes (root:root 0644).
var PublicKeyB64 = ""

// PubKeyFile is the on-disk pin used when no key is compiled in.
const PubKeyFile = "/etc/synus/release.pub"

// Headers carrying a manifest and its signature.
const (
	HeaderManifest  = "X-Synus-Manifest"
	HeaderSignature = "X-Synus-Signature"
)

// Manifest describes one signed artifact.
type Manifest struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Seq     uint64 `json:"seq"`
	Created int64  `json:"created"`
	File    string `json:"file"`
}

// canonical has the fields in sorted key order; encoding/json keeps struct order.
type canonical struct {
	Created int64  `json:"created"`
	File    string `json:"file"`
	Seq     uint64 `json:"seq"`
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
}

// Canonical returns the exact bytes that are signed.
func (m Manifest) Canonical() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(canonical{Created: m.Created, File: m.File, Seq: m.Seq, SHA256: m.SHA256, Version: m.Version})
	return bytes.TrimRight(buf.Bytes(), "\n")
}

var (
	versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
	shaRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	fileRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,127}$`)
)

// Validate checks field syntax.
func (m Manifest) Validate() error {
	switch {
	case !versionRe.MatchString(m.Version) || strings.Contains(m.Version, ".."):
		return errors.New("manifest: invalid version")
	case !shaRe.MatchString(m.SHA256):
		return errors.New("manifest: sha256 must be 64 lowercase hex chars")
	case m.Seq == 0:
		return errors.New("manifest: seq must be >= 1")
	case !fileRe.MatchString(m.File) || strings.Contains(m.File, ".."):
		return errors.New("manifest: invalid file name")
	}
	return nil
}

// Errors callers may want to tell apart.
var (
	ErrUnsigned     = errors.New("artifact is not signed")
	ErrBadSignature = errors.New("release signature is invalid")
	ErrNoPinnedKey  = errors.New("no release public key is pinned on this node")
)

// ParsePublicKey accepts std base64 of the raw 32-byte key or a PEM "PUBLIC KEY" (SPKI).
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "-----BEGIN") {
		blk, _ := pem.Decode([]byte(s))
		if blk == nil {
			return nil, errors.New("release key: bad PEM")
		}
		k, err := x509.ParsePKIXPublicKey(blk.Bytes)
		if err != nil {
			return nil, fmt.Errorf("release key: %w", err)
		}
		pk, ok := k.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("release key is not Ed25519")
		}
		return pk, nil
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("release key must be base64 of a 32-byte Ed25519 public key")
	}
	return ed25519.PublicKey(b), nil
}

// PinnedKey returns the compiled-in key, else the key in path (PubKeyFile when empty).
// The compiled-in key always wins so a writable file cannot override it.
func PinnedKey(path string) (ed25519.PublicKey, error) {
	if strings.TrimSpace(PublicKeyB64) != "" {
		return ParsePublicKey(PublicKeyB64)
	}
	if path == "" {
		path = PubKeyFile
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoPinnedKey
	}
	if err != nil {
		return nil, fmt.Errorf("read release key: %w", err)
	}
	return ParsePublicKey(string(b))
}

// Fingerprint of a release key, same format as node key fingerprints.
func Fingerprint(pk ed25519.PublicKey) string { return fingerprint.Of(pk) }

// DecodeHeaders base64-decodes the manifest and signature header values.
func DecodeHeaders(manifestB64, sigB64 string) (manifest, sig []byte, err error) {
	manifestB64, sigB64 = strings.TrimSpace(manifestB64), strings.TrimSpace(sigB64)
	if manifestB64 == "" || sigB64 == "" {
		return nil, nil, ErrUnsigned
	}
	if manifest, err = base64.StdEncoding.DecodeString(manifestB64); err != nil || len(manifest) > 16<<10 {
		return nil, nil, errors.New("manifest header is not valid base64")
	}
	if sig, err = base64.StdEncoding.DecodeString(sigB64); err != nil {
		return nil, nil, errors.New("signature header is not valid base64")
	}
	return manifest, sig, nil
}

// Verify checks sig over raw with key and returns the parsed manifest.
func Verify(key ed25519.PublicKey, raw, sig []byte) (Manifest, error) {
	var m Manifest
	if len(key) != ed25519.PublicKeySize {
		return m, ErrNoPinnedKey
	}
	if len(raw) == 0 || len(sig) == 0 {
		return m, ErrUnsigned
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, raw, sig) {
		return m, ErrBadSignature
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, fmt.Errorf("manifest: %w", err)
	}
	if !bytes.Equal(raw, m.Canonical()) {
		return m, errors.New("manifest is not in canonical form")
	}
	return m, m.Validate()
}

// Sign returns the canonical manifest bytes and their signature (used by synus-release).
func Sign(priv ed25519.PrivateKey, m Manifest) (raw, sig []byte, err error) {
	if err := m.Validate(); err != nil {
		return nil, nil, err
	}
	raw = m.Canonical()
	return raw, ed25519.Sign(priv, raw), nil
}

// ParsePrivateKeyPEM reads a PKCS#8 "PRIVATE KEY" PEM holding an Ed25519 key.
func ParsePrivateKeyPEM(b []byte) (ed25519.PrivateKey, error) {
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "PRIVATE KEY" {
		return nil, errors.New("release private key: want a PKCS#8 PEM \"PRIVATE KEY\"")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, fmt.Errorf("release private key: %w", err)
	}
	pk, ok := k.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("release private key is not Ed25519")
	}
	return pk, nil
}

// MarshalPrivateKeyPEM encodes an Ed25519 key as PKCS#8 PEM (OpenSSL compatible).
func MarshalPrivateKeyPEM(k ed25519.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// MarshalPublicKeyPEM encodes an Ed25519 public key as SPKI PEM (for `openssl pkeyutl -verify`).
func MarshalPublicKeyPEM(k ed25519.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// CheckSeq enforces monotonic release sequence numbers: a new artifact must have
// seq > last. Reinstalling exactly the active release (same seq, same version) is
// reported as ok so idempotent re-runs work.
func CheckSeq(m Manifest, lastSeq uint64, activeVersion string) error {
	if m.Seq > lastSeq {
		return nil
	}
	if m.Seq == lastSeq && m.Version == activeVersion {
		return nil
	}
	return fmt.Errorf("%w: release seq %d is not newer than installed seq %d", ErrDowngrade, m.Seq, lastSeq)
}

// ErrDowngrade is returned for seq <= last_installed_seq.
var ErrDowngrade = errors.New("downgrade refused")
