package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/updates"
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

// ---- releases ----

// defaultBuiltinBundleDir is the release built into the hub image (agent
// tarball, synus-link binaries, install.sh, manifest.json). SYNUS_BUILTIN_BUNDLE_DIR
// overrides it.
const defaultBuiltinBundleDir = "/app/releases"

func builtinBundleDir() string {
	if v := os.Getenv("SYNUS_BUILTIN_BUNDLE_DIR"); v != "" {
		return v
	}
	return defaultBuiltinBundleDir
}

// loadRelease reads the manifest: /data/bundles/manifest.json (SYNUS_BUNDLE_DIR)
// when present, else the one in the image.
func (s *server) loadRelease() (updates.Release, error) {
	return s.releases.Load(s.deps.BundleDir, builtinBundleDir())
}

// writeReleaseErr maps release lookup errors to responses.
func writeReleaseErr(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, updates.ErrNoRelease):
		writeErrCode(w, http.StatusServiceUnavailable, "no_bundle", "no agent files are published on this hub")
	case errors.Is(err, updates.ErrUnknownVersion):
		writeErrCode(w, http.StatusNotFound, "unknown_version", "no such "+what+" version")
	case errors.Is(err, updates.ErrNoFile):
		writeErrCode(w, http.StatusNotFound, "not_found", "no "+what+" build for this platform")
	default:
		log.Printf("httpapi: release: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not read the release")
	}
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
	if version != "" && version != "latest" && !updates.VersionPattern.MatchString(version) {
		writeErrCode(w, http.StatusBadRequest, "invalid_version", "invalid version")
		return
	}
	rel, err := s.loadRelease()
	if err != nil {
		writeReleaseErr(w, err, "agent")
		return
	}
	art, err := rel.Agent(version)
	if err != nil {
		writeReleaseErr(w, err, "agent")
		return
	}
	serveArtifact(w, r, art, "application/gzip", "synus-agent.tar.gz")
}

func serveArtifact(w http.ResponseWriter, r *http.Request, art updates.Artifact, ctype, name string) {
	f, err := os.Open(art.Path)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the file")
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not read the file")
		return
	}
	w.Header().Set("X-Synus-SHA256", art.SHA256)
	w.Header().Set("X-Synus-Version", art.Version)
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

// handleLinkBinary serves the prebuilt synus-link for the installer and for
// link self-updates (public: the caller integrity-checks it with X-Synus-SHA256
// over the same TLS channel as the script itself, and the binary holds no secrets).
func (s *server) handleLinkBinary(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	osName, arch := q.Get("os"), q.Get("arch")
	if osName != "linux" || (arch != "amd64" && arch != "arm64") {
		writeErrCode(w, http.StatusBadRequest, "unsupported_platform", "os must be linux and arch amd64 or arm64")
		return
	}
	rel, err := s.loadRelease()
	if err != nil {
		writeReleaseErr(w, err, "synus-link")
		return
	}
	art, err := rel.Link(arch)
	if err != nil {
		writeReleaseErr(w, err, "synus-link")
		return
	}
	serveArtifact(w, r, art, "application/octet-stream", "synus-link")
}

// handleNodeRelease returns the manifest (node token or valid join token).
func (s *server) handleNodeRelease(w http.ResponseWriter, r *http.Request) {
	if !s.bundleAuth(w, r) {
		return
	}
	rel, err := s.loadRelease()
	if err != nil {
		writeReleaseErr(w, err, "release")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, rel.Manifest)
}

// ---- install.sh ----

const (
	// hubURLPlaceholder is the only placeholder the hub substitutes.
	hubURLPlaceholder = "__SYNUS_HUB_URL__"
	maxInstallerSize  = 1 << 20
)

var publicURLPattern = regexp.MustCompile(`^https?://[A-Za-z0-9.\-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)

// ValidPublicURL reports whether u is a safe SYNUS_PUBLIC_URL (it is templated
// into a shell script, so only a conservative URL charset is accepted).
func ValidPublicURL(u string) bool { return publicURLPattern.MatchString(u) }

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

// LoadInstallScript returns the node bootstrap script with only the hub URL
// substituted. Candidates, in order: path (SYNUS_INSTALL_SCRIPT, if set),
// install.sh of the pinned release (admin pin/rollback, see updates/history.go),
// <bundleDir>/install.sh, then install.sh of the release built into the image.
// provision.ErrNoScript when none exists.
func LoadInstallScript(path, bundleDir, publicURL string) ([]byte, error) {
	var cands []string
	if path != "" {
		cands = append(cands, path)
	}
	if dir := pinnedReleaseDir(bundleDir); dir != "" {
		cands = append(cands, filepath.Join(dir, "install.sh"))
	}
	if bundleDir != "" {
		cands = append(cands, filepath.Join(bundleDir, "install.sh"))
	}
	cands = append(cands, filepath.Join(builtinBundleDir(), "install.sh"))
	for _, p := range cands {
		if b, ok := readInstaller(p); ok {
			return substituteHubURL(b, publicURL), nil
		}
	}
	return nil, provision.ErrNoScript
}

// pinnedReleaseDir is the history directory of the release an admin pinned (or
// rolled back to), or "" when nothing is pinned. It reads the pin read-only, with
// the rules of updates.Source.resolve: a pin ends as soon as a newer release than
// the one it was made against is published, and pinning the latest is no pin.
func pinnedReleaseDir(bundleDir string) string {
	if bundleDir == "" {
		return ""
	}
	hd := filepath.Join(bundleDir, updates.HistoryDirName)
	var pin struct {
		ID     string `json:"id"`
		Latest string `json:"latest"`
	}
	b, err := os.ReadFile(filepath.Join(hd, "pinned.json"))
	if err != nil || len(b) > 64<<10 || json.Unmarshal(b, &pin) != nil || !updates.SafeName(pin.ID) {
		return ""
	}
	latestDir := updates.Dir(bundleDir, builtinBundleDir())
	if latestDir == "" {
		return ""
	}
	mb, err := os.ReadFile(filepath.Join(latestDir, "manifest.json"))
	var latest updates.Manifest
	if err != nil || len(mb) > maxInstallerSize || json.Unmarshal(mb, &latest) != nil {
		return ""
	}
	if lid := updates.ReleaseID(latest); pin.Latest != lid || pin.ID == lid {
		return ""
	}
	dir := filepath.Join(hd, pin.ID)
	if fi, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	return dir
}

func substituteHubURL(b []byte, publicURL string) []byte {
	return []byte(strings.ReplaceAll(string(b), hubURLPlaceholder, publicURL))
}

// writeInstallerErr maps LoadInstallScript failures to 503 responses.
func writeInstallerErr(w http.ResponseWriter, _ error) {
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
		Report: func(ctx context.Context, userID, nodeID string, r contracts.InstallReport) {
			n, err := st.SetInstallReport(ctx, userID, nodeID, r)
			if err != nil {
				log.Printf("httpapi: record install report: %v", err)
				return
			}
			phase := n.InstallPhase
			if r.Failed {
				phase = "error"
			}
			link.EmitNodeStatus(ctx, userID, nodeID, phase, r.Error)
		},
	}
	return provision.New(cfg, hooks, q)
}
