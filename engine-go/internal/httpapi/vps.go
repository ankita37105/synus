package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

// CANONICAL VPS WIRE SCHEMA (chosen to match the actual consumer,
// web-panel/src/routes/dashboard/vps/vps.ts — docs/API.md should be aligned to
// this; see the summary returned by this task):
//
//	POST /api/vps   body { ip, ssh_port, secret, ssh_user? }  -> 202 vpsNodeView
//	GET  /api/vps                                             -> 200 { node: vpsNodeView | null }
//
// vpsNodeView = { id, ip, status, detail?, created_at }
// status ∈ { connecting, deploying, activating, active, error } (the panel's
// 3-step progress bar). The panel's ActivateBody sends { ip, ssh_port, secret }.
//
// The SSH secret (root password or private key) is write-only: it is accepted
// once over TLS and handed to the provisioner; it is NEVER stored in the node
// view or echoed back. The provisioner itself is not implemented in this repo
// (docs/SECURITY.md §VPS), so this is a seam: we validate, record intent in the
// per-user sync log, keep the latest node in memory, and acknowledge. When the
// real provisioner + control.db vps_nodes table land, they own status advance.

type vpsNodeView struct {
	ID        string `json:"id"`
	IP        string `json:"ip"`
	Status    string `json:"status"`
	Detail    string `json:"detail,omitempty"`
	CreatedAt int64  `json:"created_at"`
}

// vpsRegistry keeps the latest node per user in memory. It is intentionally not
// persisted: the Store boundary has no vps methods (control.go is owned
// elsewhere), and the real provisioner is responsible for durable vps_nodes.
type vpsRegistry struct {
	mu    sync.Mutex
	nodes map[string]vpsNodeView
}

func newVPSRegistry() *vpsRegistry {
	return &vpsRegistry{nodes: make(map[string]vpsNodeView)}
}

func (v *vpsRegistry) get(userID string) (vpsNodeView, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	n, ok := v.nodes[userID]
	return n, ok
}

func (v *vpsRegistry) set(userID string, n vpsNodeView) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.nodes[userID] = n
}

type vpsActivateRequest struct {
	IP      string `json:"ip"`
	SSHPort int    `json:"ssh_port"`
	SSHUser string `json:"ssh_user,omitempty"`
	Secret  string `json:"secret"`
}

// handleVPS records a user's intent to attach their own VPS and returns the
// node's initial state. The provisioner performs the SSH docker-run
// asynchronously; here we validate, acknowledge, and emit a status event.
func (s *server) handleVPS(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in vpsActivateRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.IP = strings.TrimSpace(in.IP)
	if in.IP == "" {
		writeErr(w, http.StatusBadRequest, "ip is required")
		return
	}
	if in.SSHPort == 0 {
		in.SSHPort = 22
	}
	if in.SSHPort < 1 || in.SSHPort > 65535 {
		writeErr(w, http.StatusBadRequest, "ssh_port must be between 1 and 65535")
		return
	}
	if strings.TrimSpace(in.Secret) == "" {
		writeErr(w, http.StatusBadRequest, "secret (root password or private key) is required")
		return
	}
	// The secret is deliberately dropped here: with no provisioner wired there
	// is nowhere safe to hand it, and it must never be stored or echoed.

	node := vpsNodeView{
		ID:        randomID("vps"),
		IP:        in.IP,
		Status:    "connecting", // first step of the panel's progress bar
		CreatedAt: time.Now().Unix(),
	}
	s.vps.set(userID, node)

	payload, _ := json.Marshal(map[string]any{
		"node_id": node.ID, "ip": node.IP, "status": node.Status,
	})
	s.appendAndPublish(r, userID, contracts.SyncEvent{
		ThreadID: "system", Kind: "status", Payload: payload, CreatedAt: time.Now(),
	})

	writeJSON(w, http.StatusAccepted, node)
}

// handleGetVPS returns the caller's current node, or { node: null } when none.
func (s *server) handleGetVPS(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	if node, ok := s.vps.get(userID); ok {
		writeJSON(w, http.StatusOK, map[string]any{"node": node})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"node": nil})
}
