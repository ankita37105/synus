package httpapi

// pvault_sessions.go: saved-session health, single-session sites and background refresh
// (docs/specs/PVAULT-API.md section 13). Sites are identified by the NODE origin hash
// (linkhub.SiteHash), the only id servers know; the hub learns no origin or cookie from it.
// The browser maps hashes back to site names with the user's own login items.

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/wire"
)

func (s *server) pvSessionStore(ctx context.Context) contracts.PVSessionStore {
	st := s.pvStore(ctx)
	if st == nil {
		return nil
	}
	ss, _ := st.(contracts.PVSessionStore)
	return ss
}

func (rt *pvRuntime) registerSessions(mux *http.ServeMux) {
	mux.Handle("GET /api/pvault/sessions", rt.gate(gInit, rt.handleListSessions))
	mux.Handle("POST /api/pvault/sessions/refresh", rt.gate(gOpen, rt.handleRefreshSession))
	mux.Handle("DELETE /api/pvault/sessions/{blind_site}", rt.gate(gOpen, rt.handleForgetSession))
	mux.Handle("GET /api/pvault/sites", rt.gate(gInit, rt.handleListSites))
	mux.Handle("PUT /api/pvault/sites/{blind_site}", rt.gate(gOpen, rt.handlePutSite))
	if rt.s.deps.Link != nil && rt.s.orch != nil {
		rt.s.deps.Link.SetPVRefreshHandler(rt.onRefreshRequest)
	}
}

func (rt *pvRuntime) sessStore(w http.ResponseWriter, r *http.Request) contracts.PVSessionStore {
	ss := rt.s.pvSessionStore(r.Context())
	if ss == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "this hub does not keep session health")
	}
	return ss
}

func (rt *pvRuntime) nodeNames(ctx context.Context, uid string) map[string]string {
	out := map[string]string{}
	if ns, err := rt.s.deps.Store.ListNodes(ctx, uid); err == nil {
		for _, n := range ns {
			out[n.ID] = n.Name
		}
	}
	return out
}

// GET /api/pvault/sessions -> {"sessions":[{blind_site,node_id,node_name,status,captured_at,refresh:{state,at,error}}]}
func (rt *pvRuntime) handleListSessions(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	ss := rt.sessStore(w, r)
	if ss == nil {
		return
	}
	rows, err := ss.PVListSessionHealth(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list sessions", err)
		return
	}
	refresh, err := ss.PVListRefresh(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list sessions", err)
		return
	}
	byBlind := map[string]contracts.PVRefresh{}
	for _, f := range refresh {
		byBlind[f.BlindSite] = f
	}
	names := rt.nodeNames(r.Context(), c.uid)
	out := make([]map[string]any, 0, len(rows))
	for _, h := range rows {
		rf := map[string]any{"state": "none", "at": 0, "error": ""}
		if f, ok := byBlind[h.BlindSite]; ok {
			rf = map[string]any{"state": f.State, "at": f.UpdatedAt, "error": f.Error}
		}
		out = append(out, map[string]any{"blind_site": h.BlindSite, "node_id": h.NodeID, "node_name": names[h.NodeID],
			"status": h.Status, "captured_at": h.CapturedAt, "refresh": rf})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := out[i]["blind_site"].(string), out[j]["blind_site"].(string); a != b {
			return a < b
		}
		return out[i]["node_name"].(string) < out[j]["node_name"].(string)
	})
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

// refreshNode picks the server that runs a refresh: the owner of a single-session site, else the
// requested server, else an online server that holds a saved session for the site.
func (rt *pvRuntime) refreshNode(ctx context.Context, ss contracts.PVSessionStore, uid, blind, want string) (string, bool) {
	if sites, err := ss.PVListSites(ctx, uid); err == nil {
		for _, s := range sites {
			if s.BlindSite == blind && s.SingleSession && s.OwnerNode != "" {
				return s.OwnerNode, true
			}
		}
	}
	if want != "" {
		return want, true
	}
	rows, err := ss.PVListSessionHealth(ctx, uid)
	if err != nil {
		return "", false
	}
	first := ""
	for _, h := range rows {
		if h.BlindSite != blind {
			continue
		}
		if first == "" {
			first = h.NodeID
		}
		if rt.s.deps.Link != nil && rt.s.deps.Link.IsOnline(h.NodeID) {
			return h.NodeID, true
		}
	}
	return first, first != ""
}

func writeRefreshErr(w http.ResponseWriter, e *orch.RefreshError) {
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt(e.RetryAfter, 10))
		writeErrDetail(w, e.Status, e.Code, e.Message, map[string]any{"retry_after_s": e.RetryAfter})
		return
	}
	writeErrCode(w, e.Status, e.Code, e.Message)
}

// POST /api/pvault/sessions/refresh {"blind_site","origin","label","node_id?"}
func (rt *pvRuntime) handleRefreshSession(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	ss := rt.sessStore(w, r)
	if ss == nil {
		return
	}
	var in struct {
		BlindSite string `json:"blind_site"`
		Origin    string `json:"origin"`
		Label     string `json:"label"`
		NodeID    string `json:"node_id"`
	}
	if !pvDecode(w, r, &in, 8<<10) {
		return
	}
	if !orch.ValidRefreshOrigin(in.Origin, in.BlindSite) || orch.SanitizeLabel(in.Label) == "" {
		pvBad(w, "blind_site, origin and label must describe the same site")
		return
	}
	if rt.s.orch == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "background refresh needs the link hub")
		return
	}
	node, ok := rt.refreshNode(r.Context(), ss, c.uid, in.BlindSite, in.NodeID)
	if !ok {
		writeErrCode(w, http.StatusConflict, "no_session_node", "no server holds a saved session for this site")
		return
	}
	out, rerr := rt.s.orch.StartVaultRefresh(r.Context(), ss, orch.VaultRefreshIn{
		UserID: c.uid, NodeID: node, BlindSite: in.BlindSite, Origin: in.Origin, Label: in.Label})
	if rerr != nil {
		writeRefreshErr(w, rerr)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": out.TaskID, "node_id": out.NodeID, "node_name": out.NodeName})
}

// onRefreshRequest handles a server's pv.refresh_request (an expired session whose login has a
// password and "keep me logged in" on). Failures are logged: the user is told when a refresh
// that really started fails (orch), and the Sessions tab keeps showing "expired".
func (rt *pvRuntime) onRefreshRequest(ctx context.Context, userID, nodeID string, req wire.PVRefreshRequest) {
	ss := rt.s.pvSessionStore(ctx)
	if ss == nil || rt.s.orch == nil {
		return
	}
	if !orch.ValidRefreshOrigin(req.Origin, req.OriginBlind) {
		return
	}
	target, ok := rt.refreshNode(ctx, ss, userID, req.OriginBlind, nodeID)
	if !ok {
		return
	}
	_, rerr := rt.s.orch.StartVaultRefresh(ctx, ss, orch.VaultRefreshIn{
		UserID: userID, NodeID: target, BlindSite: req.OriginBlind, Origin: req.Origin, Label: req.Label})
	if rerr != nil && rerr.Code != "refresh_rate_limited" && rerr.Code != "site_busy" {
		log.Printf("httpapi: automatic login refresh for %s on %s: %s", userID, target, rerr.Code)
	}
}

// DELETE /api/pvault/sessions/{blind_site}: forget the saved session everywhere (the browser also
// deletes the vault's session items, which makes the hub send pv.delete to the servers).
func (rt *pvRuntime) handleForgetSession(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	ss := rt.sessStore(w, r)
	if ss == nil {
		return
	}
	blind := r.PathValue("blind_site")
	if !linkhub.ValidSiteID(blind) {
		pvBad(w, "bad blind_site")
		return
	}
	if err := ss.PVDeleteSessionHealth(r.Context(), c.uid, blind); err != nil {
		pvInternal(w, "forget the session", err)
		return
	}
	if rt.s.deps.Link != nil {
		rt.s.deps.Link.PVForgetSession(r.Context(), c.uid, blind)
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/pvault/sites -> {"sites":[{blind_site,single_session,owner_node}]}
func (rt *pvRuntime) handleListSites(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	ss := rt.sessStore(w, r)
	if ss == nil {
		return
	}
	sites, err := ss.PVListSites(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list sites", err)
		return
	}
	out := make([]map[string]any, 0, len(sites))
	for _, s := range sites {
		out = append(out, map[string]any{"blind_site": s.BlindSite, "single_session": s.SingleSession, "owner_node": s.OwnerNode})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sites": out})
}

// PUT /api/pvault/sites/{blind_site} {"single_session":bool,"owner_node":"<node id>"}
func (rt *pvRuntime) handlePutSite(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	ss := rt.sessStore(w, r)
	if ss == nil {
		return
	}
	blind := r.PathValue("blind_site")
	if !linkhub.ValidSiteID(blind) {
		pvBad(w, "bad blind_site")
		return
	}
	var in struct {
		SingleSession bool   `json:"single_session"`
		OwnerNode     string `json:"owner_node"`
	}
	if !pvDecode(w, r, &in, 4<<10) {
		return
	}
	if in.SingleSession {
		if in.OwnerNode == "" {
			writeErrCode(w, http.StatusBadRequest, "owner_required", "choose the server that owns this site")
			return
		}
		if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, in.OwnerNode); err != nil {
			if errors.Is(err, contracts.ErrNotFound) {
				writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
				return
			}
			pvInternal(w, "save the site", err)
			return
		}
	} else {
		in.OwnerNode = ""
	}
	if err := ss.PVPutSite(r.Context(), c.uid, contracts.PVSite{BlindSite: blind, SingleSession: in.SingleSession, OwnerNode: in.OwnerNode}, c.now); err != nil {
		pvInternal(w, "save the site", err)
		return
	}
	if rt.s.deps.Link != nil {
		rt.s.deps.Link.PVPushSites(r.Context(), c.uid, "")
	}
	writeJSON(w, http.StatusOK, map[string]any{"blind_site": blind, "single_session": in.SingleSession, "owner_node": in.OwnerNode})
}
