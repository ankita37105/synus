package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/wire"
)

type nodeCtxKey int

const nodeKey nodeCtxKey = 0

func nodeFrom(ctx context.Context) contracts.Node {
	n, _ := ctx.Value(nodeKey).(contracts.Node)
	return n
}

// nodeAuth authenticates synus-link by its node token (hashed lookup).
func (s *server) nodeAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok || tok == "" || len(tok) > 256 {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing node token")
			return
		}
		n, err := s.deps.Store.NodeByTokenHash(r.Context(), hashToken(tok))
		if err != nil {
			writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid node token")
			return
		}
		if s.acct != nil {
			// A suspended owner's nodes may not link, so they get no new runs.
			flags, err := s.acct.UserFlags(r.Context(), n.UserID)
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "could not verify node owner")
				return
			}
			if flags.Suspended {
				writeErrCode(w, http.StatusForbidden, "account_suspended", "the owner of this server is suspended")
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), nodeKey, n)))
	})
}

// ---- POST /api/node/register ----

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)

func (s *server) handleNodeRegister(w http.ResponseWriter, r *http.Request) {
	if !s.registerLimiter.Allow("ip:" + clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many registration attempts; try again later")
		return
	}
	var in struct {
		JoinToken    string `json:"join_token"`
		PubKey       string `json:"pubkey"`
		PubKeyFP     string `json:"pubkey_fingerprint"`
		AgentVersion string `json:"agent_version"`
		Hostname     string `json:"hostname"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.JoinToken == "" || len(in.JoinToken) > 200 {
		writeErrCode(w, http.StatusBadRequest, "invalid_join_token", "join_token is required")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(in.PubKey)
	if err != nil || len(raw) != 32 {
		writeErrCode(w, http.StatusBadRequest, "invalid_pubkey", "pubkey must be a base64 X25519 public key (32 bytes)")
		return
	}
	// Recompute rather than trust: a mismatch means the daemon and the hub
	// disagree about which key this node has.
	want := wire.PubKeyFingerprint(base64.StdEncoding.EncodeToString(raw))
	if subtle.ConstantTimeCompare([]byte(strings.ToUpper(strings.TrimSpace(in.PubKeyFP))), []byte(want)) != 1 {
		writeErrCode(w, http.StatusBadRequest, "invalid_pubkey_fingerprint", "pubkey_fingerprint does not match pubkey")
		return
	}
	host := strings.TrimSpace(in.Hostname)
	if !hostnamePattern.MatchString(host) {
		host = ""
	}
	nodeToken := newToken("snt_")
	n, err := s.deps.Store.RedeemJoinToken(r.Context(), hashToken(in.JoinToken), time.Now(), contracts.NodeRegistration{
		NodeTokenHash: hashToken(nodeToken),
		PubKey:        base64.StdEncoding.EncodeToString(raw),
		AgentVersion:  clipText(in.AgentVersion, 64),
		Hostname:      host,
	})
	if errors.Is(err, contracts.ErrTokenInvalid) {
		writeErrCode(w, http.StatusUnauthorized, "invalid_join_token", "the join token is invalid, expired or already used")
		return
	}
	if err != nil {
		log.Printf("httpapi: register node: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not register node")
		return
	}
	if s.deps.Link != nil {
		s.deps.Link.EmitNodeStatus(r.Context(), n.UserID, n.ID, "starting", "Agent registered; waiting for it to connect")
	}
	writeJSON(w, http.StatusOK, map[string]any{"node_id": n.ID, "node_token": nodeToken})
}

// ---- GET /api/node/link ----

func (s *server) handleNodeLink(w http.ResponseWriter, r *http.Request) {
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "node link is not enabled on this hub")
		return
	}
	node := nodeFrom(r.Context())
	tw := &wsTrackingWriter{ResponseWriter: w}
	if err := s.deps.Link.ServeNode(tw, r, node); err != nil && !tw.wrote && !tw.hijacked {
		writeErr(w, http.StatusBadRequest, "websocket error")
	}
}

// ---- bundles ----

var (
	errNoBundles      = errors.New("no bundles")
	errUnknownVersion = errors.New("unknown version")
)

type manifestEntry struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Latest   string                   `json:"latest"`
	Versions map[string]manifestEntry `json:"versions"`
}

// bundleCache memoises sha256 sums of bundle files that the manifest lists
// without one (keyed by path, size and mtime).
type bundleCache struct {
	mu   sync.Mutex
	sums map[string]string
}

func (c *bundleCache) sum(path string, fi os.FileInfo) (string, error) {
	key := fmt.Sprintf("%s|%d|%d", path, fi.Size(), fi.ModTime().UnixNano())
	c.mu.Lock()
	if s, ok := c.sums[key]; ok {
		c.mu.Unlock()
		return s, nil
	}
	c.mu.Unlock()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	s := hex.EncodeToString(h.Sum(nil))
	c.mu.Lock()
	if c.sums == nil {
		c.sums = map[string]string{}
	}
	c.sums[key] = s
	c.mu.Unlock()
	return s, nil
}

// defaultBuiltinBundleDir is the signed release baked into the hub image (the
// Dockerfile copies releases/current here). SYNUS_BUILTIN_BUNDLE_DIR overrides it.
const defaultBuiltinBundleDir = "/app/releases"

func builtinBundleDir() string {
	if v := os.Getenv("SYNUS_BUILTIN_BUNDLE_DIR"); v != "" {
		return v
	}
	return defaultBuiltinBundleDir
}

func hasManifest(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Stat(filepath.Join(dir, "manifest.json"))
	return err == nil && fi.Mode().IsRegular()
}

// releaseDir picks the directory whose manifest.json serves the bundles: the
// bundle volume when it holds one (volume content always wins), else the release
// built into the image. With neither it returns dir unchanged.
func releaseDir(dir string) string {
	if hasManifest(dir) {
		return dir
	}
	if b := builtinBundleDir(); hasManifest(b) {
		return b
	}
	return dir
}

// artifactPath resolves a release file (such as synus-link-linux-amd64) to the
// first regular file found in the bundle volume, then in the built-in release.
func artifactPath(dir, name string) (string, bool) {
	for _, d := range []string{dir, builtinBundleDir()} {
		if d == "" {
			continue
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// lookup resolves version ("" = latest) to a file path, its sha256 and the
// concrete version. File names must be plain base names inside dir.
func (c *bundleCache) lookup(dir, version string) (path, ver, sum string, err error) {
	dir = releaseDir(dir)
	if dir == "" {
		return "", "", "", errNoBundles
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", "", "", errNoBundles
	}
	if err != nil {
		return "", "", "", err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return "", "", "", fmt.Errorf("manifest.json: %w", err)
	}
	ver = version
	if ver == "" {
		ver = m.Latest
	}
	if ver == "" {
		return "", "", "", errNoBundles
	}
	e, ok := m.Versions[ver]
	if !ok || e.File == "" {
		return "", "", "", errUnknownVersion
	}
	if e.File != filepath.Base(e.File) || strings.ContainsAny(e.File, `/\`) || strings.HasPrefix(e.File, ".") {
		return "", "", "", fmt.Errorf("manifest.json: unsafe file name for %s", ver)
	}
	path = filepath.Join(dir, e.File)
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return "", "", "", errUnknownVersion
	}
	sum = strings.ToLower(e.SHA256)
	if sum == "" {
		if sum, err = c.sum(path, fi); err != nil {
			return "", "", "", err
		}
	}
	return path, ver, sum, nil
}

func (c *bundleCache) resolve(dir, version string) (ver, sum string, err error) {
	_, ver, sum, err = c.lookup(dir, version)
	return
}

// bundleAuth accepts a node token, or (for the installer, which downloads the
// bundle right after registering or even before) a valid unexpired join token.
func (s *server) bundleAuth(w http.ResponseWriter, r *http.Request) bool {
	tok, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok || tok == "" || len(tok) > 256 {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing token")
		return false
	}
	if !s.bundleLimiter.Allow("ip:" + clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many downloads; try again later")
		return false
	}
	h := hashToken(tok)
	if _, err := s.deps.Store.NodeByTokenHash(r.Context(), h); err == nil {
		return true
	}
	if valid, err := s.deps.Store.JoinTokenValid(r.Context(), h, time.Now()); err == nil && valid {
		return true
	}
	writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid token")
	return false
}

func (s *server) handleNodeBundle(w http.ResponseWriter, r *http.Request) {
	if !s.bundleAuth(w, r) {
		return
	}
	version := r.URL.Query().Get("version")
	if version == "latest" {
		version = ""
	}
	if version != "" && !versionPattern.MatchString(version) {
		writeErrCode(w, http.StatusBadRequest, "invalid_version", "invalid version")
		return
	}
	path, ver, sum, err := s.bundles.lookup(s.deps.BundleDir, version)
	if err != nil {
		switch {
		case errors.Is(err, errNoBundles):
			writeErrCode(w, http.StatusServiceUnavailable, "no_bundle", "no agent bundles are published on this hub")
		case errors.Is(err, errUnknownVersion):
			writeErrCode(w, http.StatusNotFound, "unknown_version", "no such agent version")
		default:
			log.Printf("httpapi: bundle: %v", err)
			writeErr(w, http.StatusInternalServerError, "could not read bundle")
		}
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read bundle")
		return
	}
	defer f.Close()
	fi, _ := f.Stat()
	w.Header().Set("X-Synus-SHA256", sum)
	w.Header().Set("X-Synus-Version", ver)
	relaySignature(w, path)
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "synus-agent.tar.gz", fi.ModTime(), f)
}

// handleLinkBinary serves the prebuilt synus-link for the installer (public:
// the installer integrity-checks it with X-Synus-SHA256 over the same TLS
// channel as the script itself, and the binary holds no secrets).
func (s *server) handleLinkBinary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	osName, arch := q.Get("os"), q.Get("arch")
	if osName != "linux" || (arch != "amd64" && arch != "arm64") {
		writeErrCode(w, http.StatusBadRequest, "unsupported_platform", "os must be linux and arch amd64 or arm64")
		return
	}
	if s.deps.BundleDir == "" && !hasManifest(builtinBundleDir()) {
		writeErrCode(w, http.StatusServiceUnavailable, "no_bundle", "no agent files are published on this hub")
		return
	}
	path, ok := artifactPath(s.deps.BundleDir, "synus-link-"+osName+"-"+arch)
	if !ok {
		writeErrCode(w, http.StatusNotFound, "not_found", "no synus-link build for this platform")
		return
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		writeErrCode(w, http.StatusNotFound, "not_found", "no synus-link build for this platform")
		return
	}
	sum, err := s.bundles.sum(path, fi)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read synus-link")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read synus-link")
		return
	}
	defer f.Close()
	w.Header().Set("X-Synus-SHA256", sum)
	relaySignature(w, path)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "synus-link", fi.ModTime(), f)
}

// ---- install.sh ----

const (
	// hubURLPlaceholder is the only placeholder the hub substitutes.
	hubURLPlaceholder = "__SYNUS_HUB_URL__"
	// releaseKeyPlaceholder must be gone before the hub serves an installer. It is
	// replaced offline by `synus-release stamp-installer`; the hub never does it.
	releaseKeyPlaceholder = "__SYNUS_RELEASE_PUBKEY__"
	// allowUnstampedEnv opts a development hub into serving the repo's unstamped
	// deploy/node/install.sh. Never set it in production.
	allowUnstampedEnv = "SYNUS_ALLOW_UNSTAMPED_INSTALLER"
	maxInstallerSize  = 1 << 20
)

var (
	publicURLPattern = regexp.MustCompile(`^https?://[A-Za-z0-9.\-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)
	// stampedKeyLine matches the stamped assignment: std base64 of a 32-byte
	// Ed25519 key (44 characters, the last one "=").
	stampedKeyLine = regexp.MustCompile(`(?m)^RELEASE_PUBKEY_B64="[A-Za-z0-9+/]{43}="$`)
)

// ValidPublicURL reports whether u is a safe SYNUS_PUBLIC_URL (it is templated
// into a shell script, so only a conservative URL charset is accepted).
func ValidPublicURL(u string) bool { return publicURLPattern.MatchString(u) }

// ErrInstallerNotStamped: an installer candidate exists but carries no release key.
var ErrInstallerNotStamped = errors.New("httpapi: installer is not stamped with a release key")

// devInstallScriptPaths is the repo copy, used only with allowUnstampedEnv=1.
var devInstallScriptPaths = []string{"deploy/node/install.sh", "/app/deploy/node/install.sh"}

// installerStamped reports whether b carries a release key: no placeholder left
// and the RELEASE_PUBKEY_B64 assignment holds a base64 key.
func installerStamped(b []byte) bool {
	return !bytes.Contains(b, []byte(releaseKeyPlaceholder)) && stampedKeyLine.Match(b)
}

func readInstaller(p string) ([]byte, bool) {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxInstallerSize {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	return b, true
}

// LoadInstallScript returns the node bootstrap script with the hub URL substituted.
//
// Candidates, in order: path (SYNUS_INSTALL_SCRIPT, if set), then
// <bundleDir>/install.sh, then the built-in release's install.sh
// (SYNUS_BUILTIN_BUNDLE_DIR). The first stamped candidate is served. Unstamped
// candidates are skipped. Only when no candidate is stamped and
// SYNUS_ALLOW_UNSTAMPED_INSTALLER=1 an unstamped one is served, with a warning: the
// SYNUS_INSTALL_SCRIPT path if set, else the repo copy. It installs only with
// --release-pubkey. Errors: ErrInstallerNotStamped
// when a candidate exists but none is stamped; provision.ErrNoScript when none exists.
func LoadInstallScript(path, bundleDir, publicURL string) ([]byte, error) {
	var cands []string
	if path != "" {
		cands = append(cands, path)
	}
	if bundleDir != "" {
		cands = append(cands, filepath.Join(bundleDir, "install.sh"))
	}
	// The release built into the image is the last resort (volume copies win).
	cands = append(cands, filepath.Join(builtinBundleDir(), "install.sh"))
	sawUnstamped := false
	for _, p := range cands {
		b, ok := readInstaller(p)
		if !ok {
			continue
		}
		if !installerStamped(b) {
			sawUnstamped = true
			log.Printf("httpapi: installer %s is not stamped with the release key; skipping it", p)
			continue
		}
		return substituteHubURL(b, publicURL), nil
	}
	if os.Getenv(allowUnstampedEnv) == "1" {
		// The explicitly configured path (if any) is tried before the repo defaults.
		devCands := append([]string{}, devInstallScriptPaths...)
		if path != "" {
			devCands = append([]string{path}, devCands...)
		}
		for _, p := range devCands {
			if b, ok := readInstaller(p); ok {
				log.Printf("httpapi: WARNING: serving UNSTAMPED installer %s because %s=1. "+
					"Nodes can only install it with --release-pubkey. Never use this in production.", p, allowUnstampedEnv)
				return substituteHubURL(b, publicURL), nil
			}
		}
	}
	if sawUnstamped {
		return nil, ErrInstallerNotStamped
	}
	return nil, provision.ErrNoScript
}

func substituteHubURL(b []byte, publicURL string) []byte {
	return []byte(strings.ReplaceAll(string(b), hubURLPlaceholder, publicURL))
}

// writeInstallerErr maps LoadInstallScript failures to 503 responses.
func writeInstallerErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrInstallerNotStamped) {
		writeErrCode(w, http.StatusServiceUnavailable, "installer_not_stamped",
			"this hub's node installer has no release key stamped in; publish a signed release (docs/DEPLOY.md, Publishing a release)")
		return
	}
	writeErrCode(w, http.StatusServiceUnavailable, "install_script_unavailable", "the installer is not available on this hub")
}

// requireInstaller refuses before any server row or join token is created when
// the installer cannot be served.
func (s *server) requireInstaller(w http.ResponseWriter) bool {
	if _, err := LoadInstallScript(s.deps.InstallScriptPath, s.deps.BundleDir, s.deps.PublicURL); err != nil {
		writeInstallerErr(w, err)
		return false
	}
	return true
}

func (s *server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	if s.deps.PublicURL == "" {
		writeErrCode(w, http.StatusServiceUnavailable, "public_url_not_configured", "SYNUS_PUBLIC_URL is not set on this hub")
		return
	}
	b, err := LoadInstallScript(s.deps.InstallScriptPath, s.deps.BundleDir, s.deps.PublicURL)
	if err != nil {
		writeInstallerErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}

// NewProvisioner wires the SSH provisioner to the store and link hub. Callers
// put the result in Deps.Prov; pass the same PublicURL/script settings used in Deps.
func NewProvisioner(st contracts.Store, link *linkhub.Hub, cfg provision.Config, scriptPath, bundleDir string, q provision.Queue) *provision.Provisioner {
	hooks := provision.Hooks{
		Emit: func(userID, nodeID, phase, line string) {
			link.EmitNodeStatus(context.Background(), userID, nodeID, phase, line)
		},
		SetStatus: func(ctx context.Context, userID, nodeID, status string) error {
			_, err := st.UpdateNode(ctx, userID, nodeID, contracts.NodePatch{Status: &status})
			if err == nil {
				link.EmitNodeStatus(ctx, userID, nodeID, "", "")
			}
			return err
		},
		IssueJoinToken: func(ctx context.Context, userID, nodeID string) (string, error) {
			return issueJoinToken(ctx, st, userID, nodeID)
		},
		Script: func() ([]byte, error) { return LoadInstallScript(scriptPath, bundleDir, cfg.PublicURL) },
		NodeOnline: func(_ context.Context, _, nodeID string) bool {
			return link.IsOnline(nodeID)
		},
	}
	return provision.New(cfg, hooks, q)
}
