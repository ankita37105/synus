package update

// Optional ed25519 release signing (docs/RELEASE-SIGNING.md).
//
// When a release public key is configured on the node (baked into the binary with
// -ldflags "-X github.com/synus/link/internal/update.ReleasePublicKey=<base64>", or
// listed in /etc/synus/release.pub), every update is checked against the release
// manifest the hub serves, before anything is downloaded:
//
//   - the manifest's detached signature must verify with one of the configured keys,
//   - the manifest must name the announced version, and
//   - the manifest's sha256 for that version (and, for synus-link, this OS/arch) must
//     equal the sha256 in the `update` frame, which the download is then checked against.
//
// Unsigned manifests, bad signatures and mismatches are rejected. With no key
// configured nothing changes: the hub is trusted over HTTPS and the sha256 it
// announces (see the package doc).

import (
	"context"
	"crypto/ed25519"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/synus/link/internal/httpx"
)

// ReleasePublicKey is a release-signing public key baked in at build time (base64 of the
// 32-byte ed25519 key; several may be separated by commas or spaces for key rotation).
// Empty: none baked in.
var ReleasePublicKey = ""

// DefaultReleaseKeyFile lists further release public keys, one per line ('#' comments).
const DefaultReleaseKeyFile = "/etc/synus/release.pub"

// ManifestSignatureHeader carries the base64 detached signature of the manifest body.
const ManifestSignatureHeader = "X-Synus-Manifest-Signature"

// maxManifestBytes caps the manifest download.
const maxManifestBytes = 1 << 20

// Error codes of signature checks (sent to the hub as "update failed: <code>").
const (
	// CodeManifestUnavailable: the signed manifest could not be fetched or was unsigned.
	// Not remembered as a failed version: the hub may serve it later.
	CodeManifestUnavailable = "manifest_unavailable"
	// CodeSignatureInvalid: bad signature, or the signed manifest does not match the update.
	CodeSignatureInvalid = "signature_invalid"
	// CodeSigningKeyInvalid: a configured public key could not be parsed. Updates are
	// refused (fail closed) until it is fixed.
	CodeSigningKeyInvalid = "signing_key_invalid"
)

// ReleaseVerifier checks updates against the signed release manifest.
type ReleaseVerifier struct {
	// Keys overrides key loading (tests). nil: ReleasePublicKey + KeyFile.
	Keys []ed25519.PublicKey
	// KeyFile is read when Keys is nil ("" = DefaultReleaseKeyFile). A missing file is fine.
	KeyFile string
	// Fetch returns the manifest bytes and the base64 signature ("" when unsigned) of the
	// release that contains component@version. nil: verification fails closed when keys exist.
	Fetch func(ctx context.Context, component, version string) (manifest []byte, sig string, err error)
	// GOOS/GOARCH select the synus-link build (default: this binary's).
	GOOS, GOARCH string
}

// NewReleaseVerifier fetches manifests from the hub (GET /api/node/release-manifest).
func NewReleaseVerifier(hubURL, nodeToken string, hc *http.Client) *ReleaseVerifier {
	return &ReleaseVerifier{Fetch: func(ctx context.Context, component, version string) ([]byte, string, error) {
		return FetchManifest(ctx, hc, hubURL, nodeToken, component, version)
	}}
}

// ManifestURL is /api/node/release-manifest?component=&version=.
func ManifestURL(hubURL, component, version string) string {
	return strings.TrimRight(hubURL, "/") + "/api/node/release-manifest?component=" +
		url.QueryEscape(component) + "&version=" + url.QueryEscape(version)
}

// FetchManifest GETs the raw manifest of the release containing component@version and
// its detached signature (response header ManifestSignatureHeader).
func FetchManifest(ctx context.Context, hc *http.Client, hubURL, nodeToken, component, version string) ([]byte, string, error) {
	if hc == nil {
		hc = httpx.Client(0, false)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ManifestURL(hubURL, component, version), nil)
	if err != nil {
		return nil, "", err
	}
	if nodeToken != "" {
		req.Header.Set("Authorization", "Bearer "+nodeToken)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("release manifest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, "", fmt.Errorf("release manifest: hub returned %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("release manifest: %w", err)
	}
	if len(b) > maxManifestBytes {
		return nil, "", errors.New("release manifest: too large")
	}
	return b, strings.TrimSpace(resp.Header.Get(ManifestSignatureHeader)), nil
}

// ParsePublicKeys parses base64 ed25519 public keys separated by whitespace, commas or
// newlines; lines starting with '#' are comments. A line may carry a label before the
// key ("synus-release-ed25519 <base64>"): the last field is the key.
func ParsePublicKeys(s string) ([]ed25519.PublicKey, error) {
	var keys []ed25519.PublicKey
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\r' })
		for i, f := range fields {
			// "label key": skip a leading non-key label.
			if i == 0 && len(fields) > 1 && !looksLikeKey(f) {
				continue
			}
			k, err := decodeB64(f)
			if err != nil || len(k) != ed25519.PublicKeySize {
				return nil, fmt.Errorf("invalid ed25519 public key %q", clipKey(f))
			}
			keys = append(keys, ed25519.PublicKey(k))
		}
	}
	return keys, nil
}

func looksLikeKey(f string) bool {
	k, err := decodeB64(f)
	return err == nil && len(k) == ed25519.PublicKeySize
}

func decodeB64(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(strings.TrimRight(s, "="))
}

func clipKey(s string) string {
	if len(s) > 12 {
		return s[:12] + "..."
	}
	return s
}

// keys returns the configured public keys (none: signing is off).
func (v *ReleaseVerifier) keys() ([]ed25519.PublicKey, error) {
	if v.Keys != nil {
		return v.Keys, nil
	}
	keys, err := ParsePublicKeys(strings.ReplaceAll(ReleasePublicKey, ",", "\n"))
	if err != nil {
		return nil, fmt.Errorf("built-in release key: %w", err)
	}
	path := v.KeyFile
	if path == "" {
		path = DefaultReleaseKeyFile
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("read %s: %w", path, err)
	case len(b) > 64<<10:
		return nil, fmt.Errorf("%s is too large", path)
	default:
		fk, err := ParsePublicKeys(string(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		keys = append(keys, fk...)
	}
	return keys, nil
}

// Enabled reports whether a release key is configured (a broken key counts as enabled).
func (v *ReleaseVerifier) Enabled() bool {
	if v == nil {
		v = &ReleaseVerifier{}
	}
	k, err := v.keys()
	return err != nil || len(k) > 0
}

// VerifySignature reports whether sig (base64) is a valid signature of manifest by any key.
func VerifySignature(keys []ed25519.PublicKey, manifest []byte, sig string) bool {
	s, err := decodeB64(sig)
	if err != nil || len(s) != ed25519.SignatureSize {
		return false
	}
	for _, k := range keys {
		if ed25519.Verify(k, manifest, s) {
			return true
		}
	}
	return false
}

type signedFile struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type signedManifest struct {
	Agent struct {
		Version string `json:"version"`
		SHA256  string `json:"sha256"`
	} `json:"agent"`
	Link map[string]json.RawMessage `json:"link"`
}

// Check verifies that the signed manifest covers component@version with sha (lowercase
// hex). A nil verifier, or one without keys, accepts everything (signing is optional).
func (v *ReleaseVerifier) Check(ctx context.Context, component, version, sha string) error {
	if v == nil {
		v = &ReleaseVerifier{}
	}
	keys, err := v.keys()
	if err != nil {
		return fail(CodeSigningKeyInvalid, err)
	}
	if len(keys) == 0 {
		return nil
	}
	if v.Fetch == nil {
		return fail(CodeManifestUnavailable, errors.New("a release key is configured but no manifest source is"))
	}
	mb, sig, err := v.Fetch(ctx, component, version)
	if err != nil {
		return fail(CodeManifestUnavailable, err)
	}
	if sig == "" {
		return fail(CodeManifestUnavailable, errors.New("the hub served an unsigned release manifest"))
	}
	if !VerifySignature(keys, mb, sig) {
		return fail(CodeSignatureInvalid, errors.New("release manifest signature does not verify with the configured key"))
	}
	var m signedManifest
	if err := json.Unmarshal(mb, &m); err != nil {
		return fail(CodeSignatureInvalid, fmt.Errorf("signed manifest: %w", err))
	}
	var wantVersion, wantSHA string
	switch component {
	case ComponentAgent:
		wantVersion, wantSHA = m.Agent.Version, m.Agent.SHA256
	case ComponentLink:
		_ = json.Unmarshal(m.Link["version"], &wantVersion)
		goos, goarch := v.GOOS, v.GOARCH
		if goos == "" {
			goos = runtime.GOOS
		}
		if goarch == "" {
			goarch = runtime.GOARCH
		}
		var f signedFile
		if raw, ok := m.Link[goos+"-"+goarch]; ok {
			_ = json.Unmarshal(raw, &f)
		}
		wantSHA = f.SHA256
	default:
		return fail("invalid_request", errors.New("unknown component"))
	}
	if wantVersion != version {
		return fail(CodeSignatureInvalid, fmt.Errorf("signed manifest has %s version %q, update says %q", component, wantVersion, version))
	}
	if wantSHA == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(wantSHA)), []byte(sha)) != 1 {
		return fail(CodeSignatureInvalid, fmt.Errorf("signed manifest sha256 for %s %s differs from the update", component, version))
	}
	return nil
}
