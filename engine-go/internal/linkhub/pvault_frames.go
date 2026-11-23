package linkhub

// pvault_frames.go relays the Private Vault link frames (docs/specs/PVAULT-NODE.md
// section 1) between nodes and the vault tables. The hub only moves ciphertext,
// sealed boxes and public keys; it never holds a key that opens any of them.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// ErrNotSupported is returned when a node has not advertised the pvault capability.
// (declared in admin.go as well for other caps; reused here)

const (
	pvMaxFramesPerRedelivery = 400
	pvMaxSessionSyncTargets  = 16
	pvMaxSessionSyncBytes    = 2 << 20
	pvAckTimeout             = 30 * time.Second
)

var pvB64 = base64.RawURLEncoding

func (h *Hub) pvStore(ctx context.Context) contracts.PVaultStore {
	p, ok := h.st.(contracts.PVaultProvider)
	if !ok {
		return nil
	}
	s, err := p.PVault(ctx)
	if err != nil {
		log.Printf("linkhub: vault store unavailable: %v", err)
		return nil
	}
	return s
}

// PVSupports reports whether the user's node exists, is connected and has the
// pvault capability. offline distinguishes "queue it" from "never going to work".
func (h *Hub) PVSupports(ctx context.Context, userID, nodeID string) (capable, online bool, err error) {
	n, err := h.st.GetNode(ctx, userID, nodeID)
	if err != nil {
		return false, false, err
	}
	return wire.HasCap(n.Caps, wire.CapPVault), h.IsOnline(nodeID), nil
}

// readPV routes a node's pv.* frame. It returns false when f is not a vault frame.
func (h *Hub) readPV(c *conn, f wire.Frame) bool {
	if !strings.HasPrefix(f.Type, "pv.") {
		return false
	}
	ctx := h.bgCtx
	switch f.Type {
	case wire.FramePVAck:
		var a Ack
		if err := json.Unmarshal(f.Data, &a); err != nil || a.RefID == "" {
			return true
		}
		a.Raw = f.Data
		c.resolveAck(a)
	case wire.FramePVHello:
		h.pvHello(ctx, c, f.Data)
	case wire.FramePVState:
		var s wire.PVState
		if err := json.Unmarshal(f.Data, &s); err != nil {
			return true
		}
		h.pvSessions(ctx, c, s.Sessions)
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			h.pvRedeliver(c, s)
		}()
	case wire.FramePVInbox:
		h.pvInbox(ctx, c, f.Data)
	case wire.FramePVSessionSync:
		h.pvSessionSync(ctx, c, f.Data)
	case wire.FramePVPeer:
		h.pvPeerIn(ctx, c, f.Data)
	case wire.FramePVRecoverResult:
		h.pvRecoverResult(ctx, c, f.Data)
	case wire.FramePVSessions:
		h.pvSessionsFrame(ctx, c, f.Data)
	case wire.FramePVRefreshRequest:
		h.pvRefreshRequest(ctx, c, f.Data)
	default:
		log.Printf("linkhub: node %s sent unknown vault frame %q", c.nodeID, f.Type)
	}
	return true
}

func (h *Hub) pvHello(ctx context.Context, c *conn, data json.RawMessage) {
	var in wire.PVHello
	if err := json.Unmarshal(data, &in); err != nil {
		return
	}
	raw, err := pvB64.Strict().DecodeString(in.VaultPub)
	if err != nil || len(raw) != 32 || in.FP == "" || len(in.FP) > 80 {
		log.Printf("linkhub: node %s sent an invalid pv.hello", c.nodeID)
		return
	}
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	if err := st.PVUpsertNodeKey(ctx, c.userID, contracts.PVNodeKey{
		NodeID: c.nodeID, VaultPub: in.VaultPub, FP: in.FP, UpdatedAt: time.Now().Unix(),
	}); err != nil {
		log.Printf("linkhub: store node vault key: %v", err)
	}
}

func (h *Hub) pvInbox(ctx context.Context, c *conn, data json.RawMessage) {
	var in wire.PVInbox
	if err := json.Unmarshal(data, &in); err != nil || len(in.ID) != 22 || in.Sealed == "" {
		return
	}
	if len(in.Sealed) > contracts.PVMaxInboxBytes {
		return
	}
	if _, err := pvB64.Strict().DecodeString(in.Sealed); err != nil {
		return
	}
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	for _, r := range in.ID {
		if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return
		}
	}
	if err := st.PVInboxPut(ctx, c.userID, contracts.PVInboxItem{
		ID: in.ID, NodeID: c.nodeID, Sealed: in.Sealed, CreatedAt: time.Now().Unix(),
	}); err != nil {
		log.Printf("linkhub: store vault inbox row: %v", err)
	}
}

// rosterNodes returns the node ids of the user's stored roster.
func rosterNodes(roster string) map[string]bool {
	out := map[string]bool{}
	if roster == "" {
		return out
	}
	var r struct {
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
	}
	if json.Unmarshal([]byte(roster), &r) != nil {
		return out
	}
	for _, n := range r.Nodes {
		out[n.ID] = true
	}
	return out
}

func (h *Hub) pvSessionSync(ctx context.Context, c *conn, data json.RawMessage) {
	if len(data) > pvMaxSessionSyncBytes {
		return
	}
	var in wire.PVSessionSyncIn
	if err := json.Unmarshal(data, &in); err != nil || in.OriginBlind == "" || len(in.To) == 0 || len(in.To) > pvMaxSessionSyncTargets {
		return
	}
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	state, err := st.PVGetState(ctx, c.userID)
	if err != nil {
		return
	}
	inRoster := rosterNodes(state.Roster)
	if !inRoster[c.nodeID] {
		log.Printf("linkhub: session sync from %s refused: node is not in the user's roster", c.nodeID)
		return
	}
	for _, t := range in.To {
		if t.NodeID == c.nodeID || !inRoster[t.NodeID] || t.Sealed == "" {
			continue
		}
		capable, online, err := h.PVSupports(ctx, c.userID, t.NodeID)
		if err != nil || !capable || !online {
			continue
		}
		_ = h.Send(ctx, t.NodeID, wire.FramePVSessionSync, wire.PVSessionSyncOut{
			OriginBlind: in.OriginBlind, FromNode: c.nodeID, CapturedAt: in.CapturedAt, Sealed: t.Sealed,
		})
	}
}

// pvPeerIn stores a sealed node-to-node delivery for the target node and pushes it when the
// target is connected. Both nodes must be in the user's stored roster, and the target must be
// one of the sender's own user's nodes (GetNode is scoped by user), so a node can never queue
// anything for another user's server. The hub never opens the sealed box.
func (h *Hub) pvPeerIn(ctx context.Context, c *conn, data json.RawMessage) {
	if len(data) > contracts.PVMaxPeerSealed+4096 {
		return
	}
	var in wire.PVPeerIn
	if err := json.Unmarshal(data, &in); err != nil || len(in.ID) != 22 || in.Sealed == "" || in.ToNode == "" || in.ToNode == c.nodeID {
		return
	}
	if len(in.Sealed) > contracts.PVMaxPeerSealed { // 64 KiB of ciphertext, as vaultd accepts
		return
	}
	for _, r := range in.ID {
		if !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return
		}
	}
	if raw, err := pvB64.Strict().DecodeString(in.Sealed); err != nil || len(raw) > contracts.PVMaxPeerBytes {
		return
	}
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	state, err := st.PVGetState(ctx, c.userID)
	if err != nil {
		return
	}
	inRoster := rosterNodes(state.Roster)
	if !inRoster[c.nodeID] || !inRoster[in.ToNode] {
		log.Printf("linkhub: peer delivery from %s refused: not both in the user's roster", c.nodeID)
		return
	}
	if _, err := h.st.GetNode(ctx, c.userID, in.ToNode); err != nil {
		log.Printf("linkhub: peer delivery from %s refused: target is not this user's node", c.nodeID)
		return
	}
	it := contracts.PVPeerItem{ID: in.ID, FromNode: c.nodeID, ToNode: in.ToNode, Sealed: in.Sealed, CreatedAt: time.Now().Unix()}
	if err := st.PVPeerPut(ctx, c.userID, it); err != nil {
		log.Printf("linkhub: store peer delivery: %v", err)
		return
	}
	if capable, online, err := h.PVSupports(ctx, c.userID, in.ToNode); err == nil && capable && online {
		h.pvSendPeer(c.userID, it)
	}
}

// pvSendPeer pushes one stored delivery; the row is deleted when the target acks it (or refuses it for good).
func (h *Hub) pvSendPeer(userID string, it contracts.PVPeerItem) {
	out := wire.PVPeerOut{ID: it.ID, FromNode: it.FromNode, CreatedAt: it.CreatedAt, Sealed: it.Sealed}
	err := h.RequestAsync(it.ToNode, wire.FramePVPeer, out, pvAckTimeout, func(a Ack, err error) {
		if err != nil {
			return // stays queued; resent on the target's next pv.state
		}
		if !a.OK {
			var head struct {
				Code string `json:"code"`
			}
			_ = json.Unmarshal(a.Raw, &head)
			switch head.Code {
			case "bad_request", "payload_invalid", "ct_open_failed", "too_large", "roster_mismatch", "user_mismatch":
				// the node will never take this one
			default:
				return // roster_required, trust_unconfirmed, vaultd_unavailable ...: try again later
			}
		}
		st := h.pvStore(h.bgCtx)
		if st == nil {
			return
		}
		if e := st.PVPeerDelete(h.bgCtx, userID, it.ToNode, it.ID); e != nil && !errors.Is(e, contracts.ErrNotFound) {
			log.Printf("linkhub: delete peer delivery: %v", e)
		}
	})
	if err != nil && !errors.Is(err, ErrOffline) {
		log.Printf("linkhub: send pv.peer to %s: %v", it.ToNode, err)
	}
}

func (h *Hub) pvRecoverResult(ctx context.Context, c *conn, data json.RawMessage) {
	var in wire.PVRecoverResult
	if err := json.Unmarshal(data, &in); err != nil || in.RecoveryID == "" {
		return
	}
	switch in.Status {
	case contracts.PVRecPending, contracts.PVRecReady, contracts.PVRecFailed, contracts.PVRecCancelled:
	default:
		return
	}
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	rec, err := st.PVGetRecovery(ctx, c.userID, in.RecoveryID)
	if err != nil || rec.NodeID != c.nodeID {
		return // another node's (or user's) recovery: ignore
	}
	if rec.Status == contracts.PVRecCancelled {
		return // a cancelled recovery never comes back
	}
	if in.SealedUVK != "" {
		if len(in.SealedUVK) > 1024 {
			return
		}
		if _, err := pvB64.Strict().DecodeString(in.SealedUVK); err != nil {
			return
		}
	}
	attempts := -1
	if in.AttemptsLeft != nil {
		attempts = *in.AttemptsLeft
	}
	sealed := ""
	if in.Status == contracts.PVRecReady {
		sealed = in.SealedUVK
	}
	if err := st.PVUpdateRecovery(ctx, c.userID, in.RecoveryID, in.Status, sealed, attempts, in.ReadyAt, time.Now().Unix()); err != nil {
		log.Printf("linkhub: store recovery result: %v", err)
	}
}

// ---- hub to node ----

func putFrame(userID string, g contracts.PVGrant, it contracts.PVItem) wire.PVPutData {
	return wire.PVPutData{
		UserID: userID, ItemID: it.ID, Version: it.Version, Type: it.Type,
		CT: pvB64.EncodeToString(it.CT), SealedIK: g.SealedIK,
		BlindSite: it.BlindSite, Sites: it.Sites,
	}
}

// PVPushItem sends pv.put for the node's grant of itemID. Offline nodes keep the
// grant queued (it is resent on the node's next pv.state). The returned state is
// "queued" (sent or waiting), or "failed" with a code when the node can never
// take it (no pvault capability).
func (h *Hub) PVPushItem(ctx context.Context, userID, nodeID, itemID string) (state, code string, err error) {
	st := h.pvStore(ctx)
	if st == nil {
		return contracts.PVGrantFailed, "vault_unavailable", errors.New("vault store unavailable")
	}
	capable, online, err := h.PVSupports(ctx, userID, nodeID)
	if err != nil {
		return "", "", err
	}
	if !capable {
		_ = st.PVSetGrantState(ctx, userID, itemID, nodeID, contracts.PVGrantFailed, 0, "vaultd_unavailable", time.Now().Unix())
		return contracts.PVGrantFailed, "vaultd_unavailable", nil
	}
	grants, err := st.PVGrantsForItem(ctx, userID, itemID)
	if err != nil {
		return "", "", err
	}
	var g *contracts.PVGrant
	for i := range grants {
		if grants[i].NodeID == nodeID {
			g = &grants[i]
		}
	}
	if g == nil {
		return "", "", contracts.ErrNotFound
	}
	if g.Error == contracts.PVGrantRekeyPending {
		return contracts.PVGrantQueued, contracts.PVGrantRekeyPending, nil
	}
	it, err := st.PVGetItem(ctx, userID, itemID)
	if err != nil {
		return "", "", err
	}
	if it.Deleted {
		return "", "", contracts.ErrNotFound
	}
	if !online {
		return contracts.PVGrantQueued, "", nil
	}
	h.pvSendPut(userID, nodeID, *g, it)
	return contracts.PVGrantQueued, "", nil
}

func (h *Hub) pvSendPut(userID, nodeID string, g contracts.PVGrant, it contracts.PVItem) {
	version := it.Version
	itemID := it.ID
	err := h.RequestAsync(nodeID, wire.FramePVPut, putFrame(userID, g, it), pvAckTimeout, func(a Ack, err error) {
		h.pvPutResult(userID, nodeID, itemID, version, a, err)
	})
	if err != nil && !errors.Is(err, ErrOffline) {
		log.Printf("linkhub: send pv.put to %s: %v", nodeID, err)
	}
}

// pvPutResult records a node's answer to pv.put in the grant row.
func (h *Hub) pvPutResult(userID, nodeID, itemID string, version int64, a Ack, err error) {
	if err != nil {
		return // timeout/offline: the grant stays queued and is resent on the next pv.state
	}
	st := h.pvStore(h.bgCtx)
	if st == nil {
		return
	}
	var ack wire.PVAck
	_ = json.Unmarshal(a.Raw, &ack)
	state, errText := contracts.PVGrantApplied, ""
	applied := version
	if !a.OK {
		state = contracts.PVGrantFailed
		applied = 0
		errText = ack.Code
		if errText == "" {
			errText = clip(a.Error, maxAckError)
		}
	}
	if e := st.PVSetGrantState(h.bgCtx, userID, itemID, nodeID, state, applied, errText, time.Now().Unix()); e != nil && !errors.Is(e, contracts.ErrNotFound) {
		log.Printf("linkhub: record pv.put ack: %v", e)
	}
}

// PVPushDelete sends pv.delete (fire and forget; the node answers with pv.ack).
// A node that was offline is reconciled from its next pv.state.
func (h *Hub) PVPushDelete(ctx context.Context, userID, nodeID, itemID string, version int64) {
	capable, online, err := h.PVSupports(ctx, userID, nodeID)
	if err != nil || !capable || !online {
		return
	}
	_ = h.RequestAsync(nodeID, wire.FramePVDelete, wire.PVDeleteData{UserID: userID, ItemID: itemID, Version: version}, pvAckTimeout, nil)
}

// PVPushRoster sends the user's stored roster (and the convenience inbox_pub) to
// every listed node that is connected and capable. Others receive it on pv.state.
func (h *Hub) PVPushRoster(ctx context.Context, userID string, nodeIDs []string) {
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	state, err := st.PVGetState(ctx, userID)
	if err != nil || state.Roster == "" {
		return
	}
	pub, _, _ := h.pvKeyOf(ctx, st, userID)
	for _, nid := range nodeIDs {
		capable, online, err := h.PVSupports(ctx, userID, nid)
		if err != nil || !capable || !online {
			continue
		}
		h.sendRoster(nid, state, pub)
	}
}

func (h *Hub) pvKeyOf(ctx context.Context, st contracts.PVaultStore, userID string) (inboxPub string, _ contracts.PVState, _ error) {
	s, err := st.PVGetState(ctx, userID)
	return s.InboxPub, s, err
}

func (h *Hub) sendRoster(nodeID string, state contracts.PVState, inboxPub string) {
	_ = h.RequestAsync(nodeID, wire.FramePVRoster, wire.PVRosterData{Roster: state.Roster, Sig: state.RosterSig, SignPub: state.SignPub}, pvAckTimeout, nil)
	if inboxPub != "" {
		_ = h.Send(h.bgCtx, nodeID, wire.FramePVInboxPub, wire.PVInboxPubData{InboxPub: inboxPub})
	}
}

// PVRecover sends a pv.recover frame to the node and waits for its ack.
func (h *Hub) PVRecover(ctx context.Context, userID, nodeID string, d wire.PVRecoverData) error {
	capable, online, err := h.PVSupports(ctx, userID, nodeID)
	if err != nil {
		return err
	}
	if !capable {
		return ErrNotSupported
	}
	if !online {
		return ErrOffline
	}
	ack, err := h.Request(ctx, nodeID, wire.FramePVRecover, d, pvAckTimeout)
	if err != nil {
		return err
	}
	if !ack.OK {
		var head struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(ack.Raw, &head)
		if head.Code == "" {
			head.Code = "node_error"
		}
		return &NodeError{Code: head.Code, Message: clip(ack.Error, maxAckError)}
	}
	return nil
}

// PVTrust sends the browser-signed trust confirmation (pv.trust) and waits for the ack.
func (h *Hub) PVTrust(ctx context.Context, userID, nodeID string, d wire.PVTrustData) error {
	capable, online, err := h.PVSupports(ctx, userID, nodeID)
	if err != nil {
		return err
	}
	if !capable {
		return ErrNotSupported
	}
	if !online {
		return ErrOffline
	}
	ack, err := h.Request(ctx, nodeID, wire.FramePVTrust, d, pvAckTimeout)
	if err != nil {
		return err
	}
	if !ack.OK {
		var head struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(ack.Raw, &head)
		if head.Code == "" {
			head.Code = "node_error"
		}
		return &NodeError{Code: head.Code, Message: clip(ack.Error, maxAckError)}
	}
	return nil
}

// pvRedeliver reconciles a (re)connected node with the hub after pv.state:
// roster first (puts need it), then every grant the node lacks or holds at an
// older version, then deletes for records the node still holds without a grant.
func (h *Hub) pvRedeliver(c *conn, ns wire.PVState) {
	ctx := h.bgCtx
	st := h.pvStore(ctx)
	if st == nil {
		return
	}
	capable, _, err := h.PVSupports(ctx, c.userID, c.nodeID)
	if err != nil || !capable {
		return
	}
	if rules, ok := h.pvSiteRules(ctx, c.userID); ok && (len(rules) > 0 || ns.SiteRules > 0) {
		_ = h.RequestAsync(c.nodeID, wire.FramePVSites, wire.PVSitesData{Sites: rules}, pvAckTimeout, nil)
	}
	state, err := st.PVGetState(ctx, c.userID)
	if err != nil {
		return // no vault yet
	}
	listed := rosterNodes(state.Roster)
	rosterOK := true
	if state.Roster != "" && listed[c.nodeID] && state.RosterTS > ns.RosterTS {
		ack, err := c.request(ctx, wire.FramePVRoster,
			wire.PVRosterData{Roster: state.Roster, Sig: state.RosterSig, SignPub: state.SignPub}, pvAckTimeout)
		rosterOK = err == nil && ack.OK
		if rosterOK && state.InboxPub != "" {
			_, _ = c.send(ctx, wire.FramePVInboxPub, wire.PVInboxPubData{InboxPub: state.InboxPub})
		}
	}
	has := map[string]int64{}
	for _, it := range ns.Items {
		has[it.ItemID] = it.Version
	}
	grants, err := st.PVGrantsForNode(ctx, c.userID, c.nodeID)
	if err != nil {
		return
	}
	have := map[string]bool{}
	sent := 0
	for _, g := range grants {
		have[g.ItemID] = true
		if g.Error == contracts.PVGrantRekeyPending {
			continue // stale sealed_ik: waits for the browser's re-grant
		}
		it, err := st.PVGetItem(ctx, c.userID, g.ItemID)
		if err != nil || it.Deleted {
			continue
		}
		if v, ok := has[g.ItemID]; ok && v >= it.Version {
			if g.State != contracts.PVGrantApplied || g.AppliedVersion != it.Version {
				_ = st.PVSetGrantState(ctx, c.userID, g.ItemID, c.nodeID, contracts.PVGrantApplied, it.Version, "", time.Now().Unix())
			}
			continue
		}
		if !rosterOK || sent >= pvMaxFramesPerRedelivery {
			continue
		}
		sent++
		h.pvSendPut(c.userID, c.nodeID, g, it)
	}
	if rosterOK && listed[c.nodeID] {
		if rows, err := st.PVPeerList(ctx, c.userID, c.nodeID, pvMaxFramesPerRedelivery); err == nil {
			for _, it := range rows {
				it.ToNode = c.nodeID
				h.pvSendPeer(c.userID, it)
			}
		}
	}
	for itemID, v := range has {
		if have[itemID] || sent >= pvMaxFramesPerRedelivery {
			continue
		}
		sent++
		_ = h.RequestAsync(c.nodeID, wire.FramePVDelete, wire.PVDeleteData{UserID: c.userID, ItemID: itemID, Version: v}, pvAckTimeout, nil)
	}
}
