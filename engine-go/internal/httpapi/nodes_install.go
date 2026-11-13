package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/wire"
)

// Install, retry and repair endpoints (docs/SYNUS-API.md "VPS runtime").
func (s *server) registerNodeInstall(mux *http.ServeMux) {
	// Installer progress/failure (wire.InstallReportData). Authenticated by the
	// join token or the node token in Authorization: Bearer; rate-limited.
	mux.HandleFunc("POST /api/node/install-report", s.handleInstallReport)
	// Retry or repair an install over SSH: {credentials..., install_opts?}.
	mux.Handle("POST /api/nodes/{id}/retry-install", s.auth(http.HandlerFunc(s.handleRetryInstall)))
	mux.Handle("POST /api/nodes/{id}/repair", s.auth(http.HandlerFunc(s.handleRepairNode)))
	// A fresh join token (and one-line command) for a node stuck before registering.
	mux.Handle("POST /api/nodes/{id}/join-token", s.auth(http.HandlerFunc(s.handleReissueJoinToken)))
	// The uninstall script (same pinning rules as /install.sh).
	mux.HandleFunc("GET /uninstall.sh", s.handleUninstallScript)
}

// ---- join tokens and the one-line command ----

// Join tokens carry the ids of the node they were minted for
// ("snj_" + 2 hex digits user id length + 2 hex digits node id length + user id +
// node id + random; only [A-Za-z0-9_-], like every other token). The ids are not
// trusted on their own: the token's hash must still be a live join token in the
// store, which only this hub can have created. This lets the installer report a
// failure before it ever registered (the store has no join-token -> node lookup).
var joinIDPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func newJoinToken(userID, nodeID string) string {
	if joinIDPattern.MatchString(userID) && joinIDPattern.MatchString(nodeID) {
		return "snj_" + fmt.Sprintf("%02x%02x", len(userID), len(nodeID)) + userID + nodeID + newToken("")
	}
	return newToken("snj_")
}

// parseJoinToken returns the ids embedded by newJoinToken.
func parseJoinToken(tok string) (userID, nodeID string, ok bool) {
	rest, found := strings.CutPrefix(tok, "snj_")
	if !found {
		return "", "", false
	}
	if len(rest) < 4 {
		return "", "", false
	}
	ul, err1 := strconv.ParseUint(rest[:2], 16, 8)
	nl, err2 := strconv.ParseUint(rest[2:4], 16, 8)
	rest = rest[4:]
	if err1 != nil || err2 != nil || ul == 0 || nl == 0 || int(ul+nl) >= len(rest) {
		return "", "", false
	}
	userID, nodeID = rest[:ul], rest[ul:ul+nl]
	if !joinIDPattern.MatchString(userID) || !joinIDPattern.MatchString(nodeID) {
		return "", "", false
	}
	return userID, nodeID, true
}

// installFlagString turns whitelisted options into fixed installer flags.
func installFlagString(o contracts.InstallOpts) string {
	var b strings.Builder
	if o.WithDocker {
		b.WriteString(" --with-docker")
	}
	if o.WithBrowser {
		b.WriteString(" --with-browser")
	}
	if o.NoSwap {
		b.WriteString(" --no-swap")
	}
	return b.String()
}

// joinCommand is the one-line command the user runs on the server. The token is
// set in the environment (never an argument, so it stays out of `ps`); sudo is
// used only when the user is not already root.
func joinCommand(publicURL, tok string, opts contracts.InstallOpts, reregister bool) string {
	flags := installFlagString(opts)
	if reregister {
		flags += " --reregister"
	}
	return "curl -fsSL --proto '=https' " + publicURL + "/install.sh | SYNUS_JOIN_TOKEN=" + tok +
		` $( [ "$(id -u)" = 0 ] || echo "sudo --preserve-env=SYNUS_JOIN_TOKEN" ) bash -s -- --hub ` + publicURL + flags
}

// ---- POST /api/node/install-report ----

const (
	maxInstallReportBody = 64 << 10
	installReportWindow  = 10 * time.Minute
)

// reportNode authenticates the installer: the node token once registered, else
// the (still unused) join token.
func (s *server) reportNode(r *http.Request, tok string) (contracts.Node, bool) {
	h := hashToken(tok)
	if n, err := s.deps.Store.NodeByTokenHash(r.Context(), h); err == nil {
		return n, true
	}
	uid, nid, ok := parseJoinToken(tok)
	if !ok {
		return contracts.Node{}, false
	}
	if valid, err := s.deps.Store.JoinTokenValid(r.Context(), h, time.Now()); err != nil || !valid {
		return contracts.Node{}, false
	}
	n, err := s.deps.Store.GetNode(r.Context(), uid, nid)
	if err != nil {
		return contracts.Node{}, false
	}
	return n, true
}

func isAgentCode(code string) bool {
	switch code {
	case provision.CodeAgentMissing, "agent_install_failed", "agent_unhealthy":
		return true
	}
	return false
}

// tailString keeps the last n bytes of s on a line boundary when possible.
func tailString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 {
		s = s[i+1:]
	}
	return strings.ToValidUTF8(s, "")
}

func redactText(red *provision.Redactor, s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = red.Line(l)
	}
	return strings.Join(lines, "\n")
}

// mapInstallReport turns the installer's body into a store report. keepOnline is
// true for a finished install whose agent still needs a retry: the link is up, so
// only the error is recorded and the node's status is left alone.
func mapInstallReport(in wire.InstallReportData, red *provision.Redactor) (rep contracts.InstallReport, keepOnline bool) {
	msg := redactText(red, strings.TrimSpace(in.Error))
	code := strings.TrimSpace(in.ErrorCode)
	if len(code) > 48 || strings.ContainsAny(code, " :\n") {
		code = ""
	}
	rep = contracts.InstallReport{
		Phase:   clipText(in.Phase, 32),
		OS:      clipText(in.OS, 64),
		Arch:    clipText(in.Arch, 16),
		LogTail: tailString(redactText(red, in.LogTail), contracts.MaxInstallLogTail),
	}
	hasErr := code != "" || msg != ""
	errText := ""
	if hasErr {
		if code == "" {
			code = provision.CodeInstallerFailed
		}
		errText = code + ": " + clipText(msg, 500)
		errText = strings.TrimSuffix(errText, ": ")
	}
	switch {
	case !hasErr:
	case in.Phase != wire.InstallPhaseDone:
		rep.Failed, rep.Error = true, errText
	case isAgentCode(code):
		rep.Error, keepOnline = errText, true
	}
	return rep, keepOnline
}

func (s *server) handleInstallReport(w http.ResponseWriter, r *http.Request) {
	tok, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok || tok == "" || len(tok) > 256 {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "missing token")
		return
	}
	if !s.bundleLimiter.Allow("report:ip:" + clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many reports; try again later")
		return
	}
	n, ok := s.reportNode(r, tok)
	if !ok {
		writeErrCode(w, http.StatusUnauthorized, "unauthorized", "invalid token")
		return
	}
	// Lenient: a newer installer may send fields this hub does not know yet.
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInstallReportBody))
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "could not read body")
		return
	}
	var in wire.InstallReportData
	if err := json.Unmarshal(b, &in); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body")
		return
	}
	switch in.Phase {
	case "", wire.InstallPhaseConnecting, wire.InstallPhaseInstallingDeps, wire.InstallPhaseInstallingAgent,
		wire.InstallPhaseStarting, wire.InstallPhaseDone:
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_phase", "unknown install phase")
		return
	}
	red := provision.NewRedactor(tok)
	defer red.Wipe()
	rep, keepOnline := mapInstallReport(in, red)
	ctx := r.Context()
	cur, err := s.deps.Store.SetInstallReport(ctx, n.UserID, n.ID, rep)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return
	}
	if err != nil {
		log.Printf("httpapi: install report: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not record the report")
		return
	}
	// Versions and options the installer ran with; a clean "done" clears an old error.
	patch := contracts.NodePatch{}
	if v := clipText(in.LinkVersion, 64); v != "" {
		patch.LinkVersion = &v
	}
	if v := clipText(in.AgentVersion, 64); v != "" {
		patch.AgentVersion = &v
	}
	o := in.InstallOpts
	var optsFn func(*contracts.InstallOpts)
	if o.AllowApt || o.WithDocker || o.WithBrowser || o.NoSwap || o.Swap != "" {
		optsFn = func(opts *contracts.InstallOpts) { // field-level: NoDelegations stays as stored
			opts.AllowApt, opts.WithDocker, opts.WithBrowser = o.AllowApt, o.WithDocker, o.WithBrowser
			opts.NoSwap = o.NoSwap || o.Swap == "off"
		}
	}
	if in.Phase == wire.InstallPhaseDone && rep.Error == "" && !rep.Failed {
		empty := ""
		patch.InstallError = &empty
	}
	if patch != (contracts.NodePatch{}) || optsFn != nil {
		if u, err := s.updateNodeOpts(ctx, n, optsFn, patch); err == nil {
			cur = u
		}
	}
	if s.deps.Link != nil {
		phase, line := cur.InstallPhase, ""
		switch {
		case rep.Failed:
			phase, line = "error", rep.Error
		case keepOnline:
			line = rep.Error
		}
		s.deps.Link.EmitNodeStatus(ctx, n.UserID, n.ID, phase, line)
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- POST /api/nodes/{id}/retry-install and /repair ----

type repairRequest struct {
	Username string `json:"username"`
	Auth     struct {
		Type         string      `json:"type"`
		Password     secretBytes `json:"password"`
		PrivateKey   secretBytes `json:"private_key"`
		Passphrase   secretBytes `json:"passphrase"`
		SudoPassword secretBytes `json:"sudo_password"`
	} `json:"auth"`
	InstallOpts *contracts.InstallOpts `json:"install_opts"`
	Reregister  bool                   `json:"reregister"`
}

func (s *server) handleRetryInstall(w http.ResponseWriter, r *http.Request) {
	s.sshReinstall(w, r, true)
}
func (s *server) handleRepairNode(w http.ResponseWriter, r *http.Request) {
	s.sshReinstall(w, r, false)
}

// sshReinstall re-runs the installer over SSH with fresh credentials against the
// host key pinned when the server was first added (no new trust decision).
// retry also lets the caller change the install options; repair reuses the stored ones.
func (s *server) sshReinstall(w http.ResponseWriter, r *http.Request, retry bool) {
	if !s.requireLink(w) || !s.requirePublicURL(w) {
		return
	}
	if s.deps.Prov == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "SSH provisioning is not enabled on this hub")
		return
	}
	userID := userIDFrom(r.Context())
	if !s.nodeCreateLimiter.Allow("repair:user:"+userID, "repair:ip:"+clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; try again later")
		return
	}
	var in repairRequest
	defer func() {
		in.Auth.Password.wipe()
		in.Auth.PrivateKey.wipe()
		in.Auth.Passphrase.wipe()
		in.Auth.SudoPassword.wipe()
	}()
	if !decodeJSON(w, r, &in) {
		return
	}
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if n.HostFingerprint == "" {
		writeErrCode(w, http.StatusConflict, "no_pinned_key", "this server was added with a join command, so there is no SSH key to trust; request a new join command instead")
		return
	}
	if s.deps.Prov.Running(n.ID) {
		writeErrCode(w, http.StatusConflict, "install_running", "an install for this server is already running")
		return
	}
	username := strings.TrimSpace(in.Username)
	if username == "" {
		username = "root"
	}
	switch in.Auth.Type {
	case "password":
		if len(in.Auth.Password) == 0 || len(in.Auth.Password) > 1024 {
			writeErrCode(w, http.StatusBadRequest, "invalid_auth", "password is required (max 1024 bytes)")
			return
		}
		in.Auth.PrivateKey.wipe()
		in.Auth.PrivateKey = nil
	case "key":
		if len(in.Auth.PrivateKey) == 0 || len(in.Auth.PrivateKey) > 16<<10 || len(in.Auth.Passphrase) > 1024 {
			writeErrCode(w, http.StatusBadRequest, "invalid_auth", "private_key is required (max 16 KiB)")
			return
		}
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_auth", "auth.type must be password or key")
		return
	}
	if len(in.Auth.SudoPassword) > 1024 {
		writeErrCode(w, http.StatusBadRequest, "invalid_auth", "sudo_password is too long (max 1024 bytes)")
		return
	}
	var optsFn func(*contracts.InstallOpts)
	if retry && in.InstallOpts != nil {
		optsFn = installerOpts(*in.InstallOpts)
	}
	prev := n.InstallError
	empty, now := "", time.Now()
	stored, _ := s.updateNodeOpts(r.Context(), n, optsFn, contracts.NodePatch{InstallError: &empty, InstallAt: &now})
	opts := stored.InstallOpts
	if stored.ID == "" {
		opts = n.InstallOpts
	}
	creds := provision.Credentials{
		Password:     append([]byte(nil), in.Auth.Password...),
		PrivateKey:   append([]byte(nil), in.Auth.PrivateKey...),
		Passphrase:   append([]byte(nil), in.Auth.Passphrase...),
		SudoPassword: append([]byte(nil), in.Auth.SudoPassword...),
	}
	err := s.deps.Prov.Repair(r.Context(), n.UserID, n.ID,
		provision.Target{Host: n.Host, Port: n.Port, Username: username}, n.HostFingerprint, creds,
		provision.RepairOptions{Install: opts, Reregister: in.Reregister})
	if err != nil {
		if prev != "" {
			_, _ = s.deps.Store.UpdateNode(context.Background(), n.UserID, n.ID, contracts.NodePatch{InstallError: &prev})
		}
		switch {
		case errors.Is(err, provision.ErrNoPinnedKey):
			writeErrCode(w, http.StatusConflict, "no_pinned_key", "there is no pinned SSH key for this server; request a new join command instead")
		case errors.Is(err, provision.ErrInstallRunning):
			writeErrCode(w, http.StatusConflict, "install_running", "an install for this server is already running")
		case errors.Is(err, provision.ErrHostDenied):
			writeErrCode(w, http.StatusBadRequest, "host_not_allowed", err.Error())
		case errors.Is(err, provision.ErrBadCredentials):
			writeErrCode(w, http.StatusBadRequest, "invalid_auth", err.Error())
		case errors.Is(err, provision.ErrNoScript):
			writeErrCode(w, http.StatusServiceUnavailable, "install_script_unavailable", "the installer is not available on this hub")
		case errors.Is(err, provision.ErrQueueFull):
			writeErrCode(w, http.StatusServiceUnavailable, "busy", "too many installs are running; try again shortly")
		default:
			log.Printf("httpapi: reinstall: %v", err)
			writeErr(w, http.StatusInternalServerError, "could not start the install")
		}
		return
	}
	cur, err := s.deps.Store.GetNode(r.Context(), n.UserID, n.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load server")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"node": s.nodeView(cur)})
}

// ---- POST /api/nodes/{id}/join-token ----

func (s *server) handleReissueJoinToken(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) || !s.requirePublicURL(w) || !s.requireInstaller(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.nodeCreateLimiter.Allow("rejoin:user:"+userID, "rejoin:ip:"+clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many attempts; try again later")
		return
	}
	var in struct {
		InstallOpts *contracts.InstallOpts `json:"install_opts"`
	}
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if s.deps.Prov != nil && s.deps.Prov.Running(n.ID) {
		writeErrCode(w, http.StatusConflict, "install_running", "an install for this server is already running")
		return
	}
	var optsFn func(*contracts.InstallOpts)
	if in.InstallOpts != nil {
		optsFn = installerOpts(*in.InstallOpts)
	}
	tok, err := s.issueJoinToken(r.Context(), n.UserID, n.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create join token")
		return
	}
	// A node that already registered must replace its registration.
	registered := n.PubKey != ""
	empty, now := "", time.Now()
	patch := contracts.NodePatch{InstallError: &empty, InstallAt: &now}
	if n.Status == contracts.NodeStatusError || n.Status == contracts.NodeStatusPendingHostConfirm {
		st := contracts.NodeStatusInstalling
		patch.Status = &st
	}
	cur, err := s.updateNodeOpts(r.Context(), n, optsFn, patch)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not update server")
		return
	}
	opts := cur.InstallOpts
	s.deps.Link.EmitNodeStatus(r.Context(), n.UserID, n.ID, "connecting", "Waiting for the join command to run on the server")
	writeJSON(w, http.StatusOK, map[string]any{
		"node": s.nodeView(cur), "join_token": tok, "command": joinCommand(s.deps.PublicURL, tok, opts, registered),
		"expires_at": time.Now().Add(joinTokenTTL).Unix(),
	})
}

// ---- GET /uninstall.sh ----

// LoadUninstallScript returns uninstall.sh with only the hub URL substituted.
// Candidates: next to the installer script (SYNUS_INSTALL_SCRIPT), then
// <bundleDir>/uninstall.sh, then the one built into the image.
func LoadUninstallScript(installPath, bundleDir, publicURL string) ([]byte, error) {
	var cands []string
	if installPath != "" {
		cands = append(cands, filepath.Join(filepath.Dir(installPath), "uninstall.sh"))
	}
	if bundleDir != "" {
		cands = append(cands, filepath.Join(bundleDir, "uninstall.sh"))
	}
	cands = append(cands, filepath.Join(builtinBundleDir(), "uninstall.sh"))
	for _, p := range cands {
		if b, ok := readInstaller(p); ok {
			return substituteHubURL(b, publicURL), nil
		}
	}
	return nil, os.ErrNotExist
}

func (s *server) handleUninstallScript(w http.ResponseWriter, r *http.Request) {
	if s.deps.PublicURL == "" {
		writeErrCode(w, http.StatusServiceUnavailable, "public_url_not_configured", "SYNUS_PUBLIC_URL is not set on this hub")
		return
	}
	b, err := LoadUninstallScript(s.deps.InstallScriptPath, s.deps.BundleDir, s.deps.PublicURL)
	if err != nil {
		writeErrCode(w, http.StatusServiceUnavailable, "uninstall_script_unavailable", "the uninstall script is not available on this hub")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
