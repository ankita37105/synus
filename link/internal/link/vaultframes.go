package link

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/vaultd"
)

// Private Vault frames (docs/specs/PVAULT-NODE.md section 1). The link never holds vault keys:
// it forwards each hub pv.* frame to synus-vaultd over its local socket and relays the answer
// as pv.ack. vaultd queues outbound frames (pv.inbox, pv.session_sync, pv.peer, pv.recover_result) in
// its outbox; the link polls pull_outbox every 2 s while connected and sends them.

// Capability and frame types.
const (
	CapPVault = "pvault"

	TypePVRoster        = "pv.roster"
	TypePVInboxPub      = "pv.inbox_pub"
	TypePVPut           = "pv.put"
	TypePVDelete        = "pv.delete"
	TypePVSessionSync   = "pv.session_sync" // both directions
	TypePVPeer          = "pv.peer"         // both directions: sealed login delivery between the user's servers
	TypePVRecover       = "pv.recover"
	TypePVSites         = "pv.sites"          // hub to node: single-session site rules
	TypePVSessionForget = "pv.session_forget" // hub to node: delete one saved session
	TypePVTrust         = "pv.trust"          // hub to node: browser-signed confirmation of the pending signing key

	TypePVSessions       = "pv.sessions"        // node to hub: session health (status only)
	TypePVRefreshRequest = "pv.refresh_request" // node to hub: an expired session could be refreshed

	TypePVHello         = "pv.hello"
	TypePVState         = "pv.state"
	TypePVAck           = "pv.ack"
	TypePVInbox         = "pv.inbox"
	TypePVRecoverResult = "pv.recover_result"
)

const pvPollEvery = 2 * time.Second

// pvCaps announces "pvault" only on servers where synus-vaultd is installed (older installs
// keep working without it, and the hub then sends no pv.* frames).
func pvCaps() []string {
	if vaultd.Installed() {
		return []string{CapPVault}
	}
	return nil
}

func isPVFrame(typ string) bool { return strings.HasPrefix(typ, "pv.") }

var pvOps = map[string]string{
	TypePVRoster:        "pv_roster",
	TypePVPut:           "pv_put",
	TypePVDelete:        "pv_delete",
	TypePVSessionSync:   "pv_session_sync",
	TypePVPeer:          "pv_peer",
	TypePVRecover:       "pv_recover",
	TypePVSites:         "pv_sites",
	TypePVSessionForget: "pv_session_forget",
	TypePVTrust:         "pv_trust",
}

type pvWire struct {
	mu      sync.Mutex
	client  *vaultd.Client
	started bool
	down    bool
	kick    chan struct{}

	// session health reporting (vaultsessions.go)
	lastHealth time.Time
	lastSum    [32]byte
	lastSent   time.Time
	asked      map[string]time.Time
}

var pvWires sync.Map // *Handler -> *pvWire

func (h *Handler) pv() *pvWire {
	if v, ok := pvWires.Load(h); ok {
		return v.(*pvWire)
	}
	v, _ := pvWires.LoadOrStore(h, &pvWire{kick: make(chan struct{}, 1)})
	return v.(*pvWire)
}

func (h *Handler) pvClient() *vaultd.Client {
	w := h.pv()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.client == nil {
		w.client = vaultd.DefaultClient()
	}
	return w.client
}

// SetVaultClient overrides the vaultd client (tests).
func (h *Handler) SetVaultClient(c *vaultd.Client) {
	w := h.pv()
	w.mu.Lock()
	w.client = c
	w.mu.Unlock()
}

// dispatchPV routes one pv.* frame; each is answered with pv.ack.
func (h *Handler) dispatchPV(f Frame) {
	switch f.Type {
	case TypePVInboxPub:
		// Convenience copy only: the node takes inbox_pub from the verified roster.
		h.pvAck(f, nil, nil)
	case TypePVRoster, TypePVPut, TypePVDelete, TypePVSessionSync, TypePVPeer, TypePVRecover, TypePVSites, TypePVSessionForget, TypePVTrust:
		h.enqueueStore(func() { h.handlePV(f) }) // ordered with the other store changes
	default:
		h.pvAck(f, &vaultd.Error{Code: "bad_request", Msg: "unknown pv frame"}, nil)
	}
}

func (h *Handler) pvAck(f Frame, err error, res map[string]any) {
	d := map[string]any{"ref_id": f.ID, "ok": err == nil}
	if err != nil {
		var ve *vaultd.Error
		if errors.As(err, &ve) {
			d["code"], d["error"] = ve.Code, ve.Msg
		} else {
			d["code"], d["error"] = "vaultd_unavailable", "vault daemon is not reachable"
		}
	}
	for _, k := range []string{"item_id", "version"} {
		if v, ok := res[k]; ok {
			d[k] = v
		}
	}
	h.send(TypePVAck, d)
}

func (h *Handler) handlePV(f Frame) {
	op := pvOps[f.Type]
	args := json.RawMessage(f.Data)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !vaultd.Installed() {
		h.pvAck(f, &vaultd.Error{Code: "vaultd_unavailable", Msg: "synus-vaultd is not installed on this server"}, nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	defer cancel()
	var res map[string]any
	err := h.pvClient().Do(ctx, op, args, &res)
	if err != nil {
		var ve *vaultd.Error
		if errors.As(err, &ve) {
			h.Log.Info("pv frame refused", "type", f.Type, "code", ve.Code)
		} else {
			h.Log.Warn("pv frame failed", "type", f.Type)
		}
	}
	h.pvAck(f, err, res)
	h.pvKick() // a roster, session or recovery step may have queued outbound frames
}

func (h *Handler) pvKick() {
	select {
	case h.pv().kick <- struct{}{}:
	default:
	}
}

// pvOnConnected runs after every (re)connect: announce the vault key and item state, and make
// sure the outbox poller is running.
func (h *Handler) pvOnConnected() {
	if !vaultd.Installed() {
		return
	}
	w := h.pv()
	w.mu.Lock()
	w.down = true // force a hello on the first successful poll
	start := !w.started
	w.started = true
	w.mu.Unlock()
	if start {
		go h.pvPoll()
	}
	h.pvKick()
}

// pvHello sends pv.hello then pv.state. It reports whether vaultd answered.
func (h *Handler) pvHello() bool {
	ctx, cancel := context.WithTimeout(h.base(), 10*time.Second)
	defer cancel()
	var id struct {
		VaultPub string `json:"vault_pub"`
		FP       string `json:"fp"`
		Version  string `json:"vaultd_version"`
		RosterTS int64  `json:"roster_ts"`
	}
	c := h.pvClient()
	if err := c.Do(ctx, "identity", map[string]any{}, &id); err != nil {
		return false
	}
	var st map[string]any
	if err := c.Do(ctx, "pv_state", map[string]any{}, &st); err != nil {
		return false
	}
	h.send(TypePVHello, map[string]any{"vault_pub": id.VaultPub, "fp": id.FP, "vaultd_version": id.Version, "roster_ts": id.RosterTS})
	h.send(TypePVState, st)
	return true
}

// pvPoll drains the vaultd outbox every 2 s while a hub session exists.
func (h *Handler) pvPoll() {
	t := time.NewTicker(pvPollEvery)
	defer t.Stop()
	for {
		select {
		case <-h.base().Done():
			return
		case <-t.C:
		case <-h.pv().kick:
		}
		if h.session() == nil {
			continue
		}
		w := h.pv()
		w.mu.Lock()
		down := w.down
		w.mu.Unlock()
		if down {
			if !h.pvHello() {
				continue
			}
			w.mu.Lock()
			w.down = false
			w.mu.Unlock()
		}
		if !h.pvDrain() {
			w.mu.Lock()
			w.down = true // vaultd restarted or went away: say hello again when it is back
			w.mu.Unlock()
		}
		h.pvHealthTick(time.Now())
	}
}

// pvDrain sends queued frames and acks the ones that went out. false = vaultd unreachable.
func (h *Handler) pvDrain() bool {
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	c := h.pvClient()
	for {
		var out struct {
			Frames []struct {
				OutboxID string          `json:"outbox_id"`
				Type     string          `json:"type"`
				Data     json.RawMessage `json:"data"`
			} `json:"frames"`
		}
		if err := c.Do(ctx, "pull_outbox", map[string]any{"max": 50}, &out); err != nil {
			return false
		}
		if len(out.Frames) == 0 {
			return true
		}
		var sent []string
		for _, f := range out.Frames {
			if !h.send(f.Type, f.Data) {
				break
			}
			sent = append(sent, f.OutboxID)
		}
		if len(sent) > 0 {
			if err := c.Do(ctx, "ack_outbox", map[string]any{"ids": sent}, nil); err != nil {
				return false
			}
		}
		if len(sent) < len(out.Frames) {
			return true // connection dropped mid-way: the rest is redelivered next time
		}
	}
}
