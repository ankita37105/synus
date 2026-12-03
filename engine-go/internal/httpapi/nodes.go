package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/provision"
	"github.com/synus/hub/internal/updates"
	"github.com/synus/hub/internal/wire"
)

const (
	nodeCreateMax    = 10
	nodeCreateWindow = time.Hour
	registerMax      = 30
	registerWindow   = 10 * time.Minute
	bundleMax        = 60

	joinTokenTTL = 30 * time.Minute
	maxNodeName  = 60
)

// ---- helpers ----

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("httpapi: crypto/rand failed: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// hashToken is the stored form of join and node tokens.
func hashToken(tok string) string {
	h := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(h[:])
}

func newToken(prefix string) string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("httpapi: crypto/rand failed: " + err.Error())
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func (s *server) requireLink(w http.ResponseWriter) bool {
	if s.deps.Link == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "node link is not enabled on this hub")
		return false
	}
	return true
}

func (s *server) requirePublicURL(w http.ResponseWriter) bool {
	if s.deps.PublicURL == "" {
		writeErrCode(w, http.StatusServiceUnavailable, "public_url_not_configured",
			"the hub operator must set SYNUS_PUBLIC_URL before servers can be added")
		return false
	}
	return true
}

// decodeJSONOptional is decodeJSON that also accepts an empty body.
func decodeJSONOptional(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	b, err := io.ReadAll(r.Body)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "could not read body")
		return false
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func (s *server) getOwnedNode(w http.ResponseWriter, r *http.Request, id string) (contracts.Node, bool) {
	n, err := s.deps.Store.GetNode(r.Context(), userIDFrom(r.Context()), id)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		return contracts.Node{}, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load server")
		return contracts.Node{}, false
	}
	return n, true
}

// ---- GET /api/nodes ----

func (s *server) handleListNodes(w http.ResponseWriter, r *http.Request) {
	ns, err := s.deps.Store.ListNodes(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load servers")
		return
	}
	out := make([]wire.Node, 0, len(ns))
	for _, n := range ns {
		out = append(out, s.nodeView(n))
	}
	s.addFleetMeta(r.Context(), userIDFrom(r.Context()), out)
	writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
}

// nodeView reflects live link state: a node whose connection is gone is
// reported offline even if the row has not caught up yet.
func (s *server) nodeView(n contracts.Node) wire.Node {
	v := wire.NodeOf(n)
	if s.deps.Link != nil && (n.Status == contracts.NodeStatusOnline) && !s.deps.Link.IsOnline(n.ID) {
		v.Status = contracts.NodeStatusOffline
	}
	if c := s.nodeCapacity(n.ID); c != nil {
		v.Capacity = c
	}
	return v
}

// ---- POST /api/nodes ----

// secretBytes decodes a JSON string into a byte slice that can be zeroed later.
type secretBytes []byte

func (b *secretBytes) UnmarshalJSON(d []byte) error {
	if string(d) == "null" {
		return nil
	}
	if len(d) >= 2 && d[0] == '"' && d[len(d)-1] == '"' && !bytes.Contains(d, []byte{'\\'}) {
		*b = append([]byte(nil), d[1:len(d)-1]...)
		return nil
	}
	var s string
	if err := json.Unmarshal(d, &s); err != nil {
		return err
	}
	*b = []byte(s)
	return nil
}

func (b secretBytes) wipe() {
	for i := range b {
		b[i] = 0
	}
}

type createNodeRequest struct {
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Auth     struct {
		Type       string      `json:"type"`
		Password   secretBytes `json:"password"`
		PrivateKey secretBytes `json:"private_key"`
		Passphrase secretBytes `json:"passphrase"`
		// SudoPassword is for a non-root user who logs in with a key (or whose
		// sudo password differs from the login password).
		SudoPassword secretBytes `json:"sudo_password"`
	} `json:"auth"`
	InstallOpts *contracts.InstallOpts `json:"install_opts"`
}

func (s *server) handleCreateNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) || !s.requirePublicURL(w) {
		return
	}
	if s.deps.Prov == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "SSH provisioning is not enabled on this hub")
		return
	}
	if !s.requireInstaller(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.nodeCreateLimiter.Allow("user:"+userID, "ip:"+clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many servers added recently; try again later")
		return
	}
	var in createNodeRequest
	// Wipe whatever credential bytes we decoded, however this handler exits.
	defer func() {
		in.Auth.Password.wipe()
		in.Auth.PrivateKey.wipe()
		in.Auth.Passphrase.wipe()
		in.Auth.SudoPassword.wipe()
	}()
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNodeName {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-60 characters")
		return
	}
	if in.Port == 0 {
		in.Port = 22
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
	var opts contracts.InstallOpts
	if in.InstallOpts != nil {
		opts = *in.InstallOpts
	}

	// Probe owns the credential slices from here and wipes them on failure.
	nodeID := randomHex(16)
	creds := provision.Credentials{
		Password:     append([]byte(nil), in.Auth.Password...),
		PrivateKey:   append([]byte(nil), in.Auth.PrivateKey...),
		Passphrase:   append([]byte(nil), in.Auth.Passphrase...),
		SudoPassword: append([]byte(nil), in.Auth.SudoPassword...),
	}
	pctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	hk, err := s.deps.Prov.ProbeHost(pctx, userID, nodeID,
		provision.Target{Host: strings.TrimSpace(in.Host), Port: in.Port, Username: in.Username}, creds)
	if err != nil {
		switch {
		case errors.Is(err, provision.ErrHostDenied):
			writeErrCode(w, http.StatusBadRequest, "host_not_allowed", err.Error())
		case errors.Is(err, provision.ErrBadCredentials):
			writeErrCode(w, http.StatusBadRequest, "invalid_auth", err.Error())
		case errors.Is(err, provision.ErrUnreachable):
			writeErrCode(w, http.StatusBadGateway, "ssh_unreachable", err.Error())
		default:
			log.Printf("httpapi: probe failed: %v", err)
			writeErr(w, http.StatusInternalServerError, "could not contact the server")
		}
		return
	}
	fp := hk.Fingerprint
	n, err := s.deps.Store.CreateNode(r.Context(), contracts.Node{
		ID: nodeID, UserID: userID, Name: name, Host: strings.TrimSpace(in.Host), Port: in.Port,
		Status: contracts.NodeStatusPendingHostConfirm, HostFingerprint: fp,
		InstallOpts: opts, InstallAt: time.Now(),
	})
	if err != nil {
		s.deps.Prov.Discard(nodeID)
		writeErr(w, http.StatusInternalServerError, "could not save server")
		return
	}
	s.deps.Link.EmitNodeStatus(r.Context(), userID, n.ID, "connecting",
		"Server reached. Confirm the host key fingerprint "+fp+" to continue.")
	writeJSON(w, http.StatusAccepted, map[string]any{
		"node": s.nodeView(n), "host_key_type": hk.Type, "keygen_command": hk.KeygenCommand,
	})
}

// ---- POST /api/nodes/{id}/confirm-host ----

func (s *server) handleConfirmHost(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) || !s.requirePublicURL(w) {
		return
	}
	if s.deps.Prov == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "SSH provisioning is not enabled on this hub")
		return
	}
	var in struct {
		Fingerprint string                 `json:"fingerprint"`
		InstallOpts *contracts.InstallOpts `json:"install_opts"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if n.Status != contracts.NodeStatusPendingHostConfirm {
		writeErrCode(w, http.StatusConflict, "invalid_state", "this server is not waiting for host confirmation")
		return
	}
	opts := n.InstallOpts // chosen when the server was added; confirm may override
	if in.InstallOpts != nil {
		if cur, err := s.updateNodeOpts(r.Context(), n, installerOpts(*in.InstallOpts), contracts.NodePatch{}); err == nil {
			opts = cur.InstallOpts
		} else {
			opts = *in.InstallOpts
			opts.NoDelegations = n.InstallOpts.NoDelegations
		}
	}
	err := s.deps.Prov.ConfirmWithOptions(r.Context(), n.UserID, n.ID, in.Fingerprint, opts)
	switch {
	case err == nil:
	case errors.Is(err, provision.ErrAlreadyConfirmed):
		writeErrCode(w, http.StatusConflict, "already_installing", "the install for this server is already running")
		return
	case errors.Is(err, provision.ErrNoPending):
		errStatus := contracts.NodeStatusError
		// Only a node still waiting for confirmation expires; a racing confirm may
		// already have moved it on (installing/online).
		if cur, gerr := s.deps.Store.GetNode(r.Context(), n.UserID, n.ID); gerr == nil && cur.Status == contracts.NodeStatusPendingHostConfirm {
			_, _ = s.deps.Store.UpdateNode(r.Context(), n.UserID, n.ID, contracts.NodePatch{Status: &errStatus})
		}
		writeErrCode(w, http.StatusGone, "credentials_expired", "the connection details expired; remove this server and add it again")
		return
	case errors.Is(err, provision.ErrFingerprintMismatch):
		writeErrCode(w, http.StatusBadRequest, "fingerprint_mismatch", "fingerprint does not match the one shown")
		return
	case errors.Is(err, provision.ErrNoScript):
		writeErrCode(w, http.StatusServiceUnavailable, "install_script_unavailable", "the installer is not available on this hub")
		return
	case errors.Is(err, provision.ErrQueueFull):
		writeErrCode(w, http.StatusServiceUnavailable, "busy", "too many installs are running; try again shortly")
		return
	default:
		log.Printf("httpapi: confirm host: %v", err)
		writeErr(w, http.StatusInternalServerError, "could not start the install")
		return
	}
	n, _ = s.deps.Store.GetNode(r.Context(), n.UserID, n.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{"node": s.nodeView(n)})
}

// ---- POST /api/nodes/join-token ----

func (s *server) handleJoinToken(w http.ResponseWriter, r *http.Request) {
	if !s.requirePublicURL(w) || !s.requireInstaller(w) {
		return
	}
	userID := userIDFrom(r.Context())
	if !s.nodeCreateLimiter.Allow("user:"+userID, "ip:"+clientIP(r)) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many servers added recently; try again later")
		return
	}
	var in struct {
		Name        string                 `json:"name"`
		InstallOpts *contracts.InstallOpts `json:"install_opts"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNodeName {
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be 1-60 characters")
		return
	}
	var opts contracts.InstallOpts
	if in.InstallOpts != nil {
		opts = *in.InstallOpts
	}
	n, err := s.deps.Store.CreateNode(r.Context(), contracts.Node{
		UserID: userID, Name: name, Port: 22, Status: contracts.NodeStatusInstalling,
		InstallOpts: opts, InstallAt: time.Now(),
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create server")
		return
	}
	tok, err := s.issueJoinToken(r.Context(), userID, n.ID)
	if err != nil {
		_ = s.deps.Store.DeleteNode(r.Context(), userID, n.ID)
		writeErr(w, http.StatusInternalServerError, "could not create join token")
		return
	}
	cmd := joinCommand(s.deps.PublicURL, tok, opts, false)
	writeJSON(w, http.StatusCreated, map[string]any{
		"node": s.nodeView(n), "join_token": tok, "command": cmd,
		"expires_at": time.Now().Add(joinTokenTTL).Unix(),
	})
}

// issueJoinToken mints, stores (hashed) and returns a single-use join token.
func (s *server) issueJoinToken(ctx context.Context, userID, nodeID string) (string, error) {
	return issueJoinToken(ctx, s.deps.Store, userID, nodeID)
}

func issueJoinToken(ctx context.Context, st contracts.NodeStore, userID, nodeID string) (string, error) {
	tok := newJoinToken(userID, nodeID)
	if err := st.CreateJoinToken(ctx, userID, nodeID, hashToken(tok), time.Now().Add(joinTokenTTL)); err != nil {
		return "", err
	}
	return tok, nil
}

// ---- DELETE /api/nodes/{id} ----

func (s *server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if s.deps.Prov != nil {
		s.deps.Prov.Discard(n.ID)
	}
	if s.deps.Link != nil && s.deps.Link.IsOnline(n.ID) {
		// Give the node a moment to wipe itself and answer; failure is fine, the
		// node token dies with the row either way.
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		_, _ = s.deps.Link.Request(ctx, n.ID, wire.FrameUninstall, struct{}{}, 5*time.Second)
		cancel()
	}
	if err := s.deps.Store.DeleteNode(r.Context(), n.UserID, n.ID); err != nil && !errors.Is(err, contracts.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, "could not delete server")
		return
	}
	// The server's connector token dies with it.
	s.deps.NodeTokens.Revoke(n.ID)
	if s.mcp != nil {
		s.mcp.tokens.Revoke(n.ID)
	}
	if s.deps.Link != nil {
		s.deps.Link.Drop(n.ID)
	}
	if s.updates != nil {
		s.updates.ForgetNode(n.ID) // a deleted canary must not hold releases
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- POST /api/nodes/{id}/update ----

var versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

func (s *server) handleUpdateNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) {
		return
	}
	var in struct {
		Version   string `json:"version"`
		Component string `json:"component"`
	}
	if !decodeJSONOptional(w, r, &in) {
		return
	}
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.deps.Link.IsOnline(n.ID) {
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		return
	}
	if in.Version != "" && in.Version != "latest" && !versionPattern.MatchString(in.Version) {
		writeErrCode(w, http.StatusBadRequest, "invalid_version", "invalid version")
		return
	}
	if in.Component != "" && in.Component != updates.ComponentAgent && in.Component != updates.ComponentLink {
		writeErrCode(w, http.StatusBadRequest, "invalid_component", "component must be agent or link")
		return
	}
	if _, err := s.updates.Request(n.UserID, n.ID, in.Component, in.Version); err != nil {
		switch {
		case errors.Is(err, linkhub.ErrOffline):
			writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		case errors.Is(err, updates.ErrNoRelease):
			writeErrCode(w, http.StatusServiceUnavailable, "no_bundle", "no agent bundles are published on this hub")
		case errors.Is(err, updates.ErrUnknownVersion):
			writeErrCode(w, http.StatusNotFound, "unknown_version", "no such agent version")
		default:
			log.Printf("httpapi: update node: %v", err)
			writeErr(w, http.StatusInternalServerError, "could not start the update")
		}
		return
	}
	// The scheduler marks the node updating once a slot is free.
	n, err := s.deps.Store.GetNode(r.Context(), n.UserID, n.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load server")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"node": s.nodeView(n)})
}

func clipText(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
