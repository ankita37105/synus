package linkhub

// pvault_sessions.go: saved-session health, single-session site rules and refresh requests
// (docs/specs/PVAULT-NODE.md 3.6). The hub only sees origin hashes and statuses.

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// PVRefreshHandler is called when a node asks for a background refresh of an expired session.
// The httpapi vault runtime installs it (it owns the orchestrator).
type PVRefreshHandler func(ctx context.Context, userID, nodeID string, req wire.PVRefreshRequest)

var pvRefreshHandlers sync.Map // *Hub -> PVRefreshHandler

// SetPVRefreshHandler installs the handler for pv.refresh_request frames.
func (h *Hub) SetPVRefreshHandler(fn PVRefreshHandler) { pvRefreshHandlers.Store(h, fn) }

func (h *Hub) pvSessionStore(ctx context.Context) contracts.PVSessionStore {
	st := h.pvStore(ctx)
	if st == nil {
		return nil
	}
	ss, _ := st.(contracts.PVSessionStore)
	return ss
}

// SiteHash is the node-side site id: base64url(SHA-256("pv1|site|" || normOrigin)).
func SiteHash(normOrigin string) string {
	sum := sha256.Sum256([]byte("pv1|site|" + normOrigin))
	return pvB64.EncodeToString(sum[:])
}

// ValidSiteID reports whether s is a node origin hash.
func ValidSiteID(s string) bool {
	if len(s) != 43 {
		return false
	}
	raw, err := pvB64.Strict().DecodeString(s)
	return err == nil && len(raw) == 32
}

// pvSessions stores a node's health report (pv.sessions, or the sessions part of pv.state).
func (h *Hub) pvSessions(ctx context.Context, c *conn, rep *wire.PVSessionsReport) {
	if rep == nil {
		return
	}
	ss := h.pvSessionStore(ctx)
	if ss == nil {
		return
	}
	if len(rep.Items) > 500 {
		rep.Items = rep.Items[:500]
	}
	now := time.Now().Unix()
	rows := make([]contracts.PVSessionHealth, 0, len(rep.Items))
	for _, it := range rep.Items {
		switch it.Status {
		case contracts.PVSessFresh, contracts.PVSessExpiring, contracts.PVSessExpired:
		default:
			continue
		}
		if !ValidSiteID(it.OriginBlind) {
			continue
		}
		rows = append(rows, contracts.PVSessionHealth{NodeID: c.nodeID, BlindSite: it.OriginBlind, Status: it.Status, CapturedAt: it.CapturedAt})
	}
	if err := ss.PVReplaceSessionHealth(ctx, c.userID, c.nodeID, rows, now); err != nil {
		log.Printf("linkhub: store session health: %v", err)
	}
}

func (h *Hub) pvSessionsFrame(ctx context.Context, c *conn, data json.RawMessage) {
	var rep wire.PVSessionsReport
	if err := json.Unmarshal(data, &rep); err != nil {
		return
	}
	h.pvSessions(ctx, c, &rep)
}

func (h *Hub) pvRefreshRequest(ctx context.Context, c *conn, data json.RawMessage) {
	var req wire.PVRefreshRequest
	if err := json.Unmarshal(data, &req); err != nil || !ValidSiteID(req.OriginBlind) || req.Origin == "" || len(req.Origin) > 300 || len(req.Label) > 200 {
		return
	}
	fn, _ := pvRefreshHandlers.Load(h)
	if f, ok := fn.(PVRefreshHandler); ok && f != nil {
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			f(h.bgCtx, c.userID, c.nodeID, req)
		}()
	}
}

// pvSiteRules builds the pv.sites body: every single-session site with the owner server's name.
func (h *Hub) pvSiteRules(ctx context.Context, userID string) ([]wire.PVSiteRule, bool) {
	ss := h.pvSessionStore(ctx)
	if ss == nil {
		return nil, false
	}
	sites, err := ss.PVListSites(ctx, userID)
	if err != nil {
		return nil, false
	}
	names := map[string]string{}
	if nodes, err := h.st.ListNodes(ctx, userID); err == nil {
		for _, n := range nodes {
			names[n.ID] = n.Name
		}
	}
	out := make([]wire.PVSiteRule, 0, len(sites))
	for _, s := range sites {
		if !s.SingleSession {
			continue
		}
		out = append(out, wire.PVSiteRule{OriginBlind: s.BlindSite, SingleSession: true, OwnerNode: s.OwnerNode, OwnerName: names[s.OwnerNode]})
	}
	return out, true
}

// PVPushSites sends the user's single-session rules to every connected, capable server
// (or to nodeID alone when it is non-empty).
func (h *Hub) PVPushSites(ctx context.Context, userID, nodeID string) {
	rules, ok := h.pvSiteRules(ctx, userID)
	if !ok {
		return
	}
	var ids []string
	if nodeID != "" {
		ids = []string{nodeID}
	} else if nodes, err := h.st.ListNodes(ctx, userID); err == nil {
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
	}
	for _, id := range ids {
		capable, online, err := h.PVSupports(ctx, userID, id)
		if err != nil || !capable || !online {
			continue
		}
		_ = h.RequestAsync(id, wire.FramePVSites, wire.PVSitesData{Sites: rules}, pvAckTimeout, nil)
	}
}

// PVForgetSession tells every connected, capable server to delete the saved session.
func (h *Hub) PVForgetSession(ctx context.Context, userID, blindSite string) {
	nodes, err := h.st.ListNodes(ctx, userID)
	if err != nil {
		return
	}
	for _, n := range nodes {
		capable, online, err := h.PVSupports(ctx, userID, n.ID)
		if err != nil || !capable || !online {
			continue
		}
		_ = h.RequestAsync(n.ID, wire.FramePVSessionForget, wire.PVSessionForgetData{OriginBlind: blindSite}, pvAckTimeout, nil)
	}
}
