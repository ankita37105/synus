package httpapi

// pvault_items.go: items (ciphertext only), node grants, roster, node keys and
// the node-to-user inbox (docs/specs/PVAULT-API.md sections 3 and 7).

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/pvault"
)

func pvItemJSON(it contracts.PVItem) map[string]any {
	sites := it.Sites
	if sites == nil {
		sites = []string{}
	}
	var blind any
	if it.BlindSite != "" {
		blind = it.BlindSite
	}
	return map[string]any{
		"id": it.ID, "type": it.Type, "version": it.Version,
		"ct": pvault.B64.EncodeToString(it.CT), "wrapped_ik": it.WrappedIK, "size": it.Size,
		"blind_site": blind, "sites": sites, "created_at": it.CreatedAt, "updated_at": it.UpdatedAt,
	}
}

func (rt *pvRuntime) handleListItems(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	typ := r.URL.Query().Get("type")
	if typ != "" && !pvault.ValidItemType(typ) {
		pvBad(w, "unknown item type")
		return
	}
	var since int64
	if v := r.URL.Query().Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			pvBad(w, "since must be a unix time")
			return
		}
		since = n
	}
	items, err := c.st.PVListItems(r.Context(), c.uid, typ, since)
	if err != nil {
		pvInternal(w, "list items", err)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		if it.Deleted {
			out = append(out, map[string]any{"id": it.ID, "deleted": true, "version": it.Version})
			continue
		}
		out = append(out, pvItemJSON(it))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (rt *pvRuntime) handlePutItem(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if !rt.itemWrite.Allow("pvi:" + c.uid) {
		pvRateLimited(w, time.Minute)
		return
	}
	id := r.PathValue("id")
	if !pvault.ValidID(id) {
		pvBad(w, "item id must be 22 URL-safe characters")
		return
	}
	var in struct {
		Type      string   `json:"type"`
		Version   *int64   `json:"version"`
		CT        string   `json:"ct"`
		WrappedIK string   `json:"wrapped_ik"`
		BlindSite string   `json:"blind_site"`
		Sites     []string `json:"sites"`
	}
	if !pvDecode(w, r, &in, 2<<20) {
		return
	}
	if in.Version == nil || *in.Version < 0 {
		pvBad(w, "version is required (0 creates)")
		return
	}
	chk, err := pvault.CheckItem(in.Type, in.CT, in.WrappedIK, in.BlindSite, in.Sites)
	if err != nil {
		pvBad(w, err.Error())
		return
	}
	res, err := c.st.PVWriteItem(r.Context(), c.uid, contracts.PVItemWrite{
		ID: id, Type: chk.Type, ExpectVersion: *in.Version, CT: chk.CT, WrappedIK: chk.WrappedIK,
		BlindSite: chk.BlindSite, Sites: chk.Sites, Now: c.now,
	})
	var vc *contracts.PVVersionConflict
	switch {
	case errors.As(err, &vc):
		writeErrDetail(w, http.StatusConflict, "version_conflict", "the item changed; reload and retry",
			map[string]any{"current_version": vc.Current})
		return
	case errors.Is(err, contracts.ErrPVLimit):
		writeErrCode(w, http.StatusConflict, "item_limit", "the vault holds at most 500 items")
		return
	case errors.Is(err, contracts.ErrConflict):
		writeErrCode(w, http.StatusConflict, "type_immutable", "an item's type cannot change")
		return
	case err != nil:
		pvInternal(w, "store the item", err)
		return
	}
	// Every node holding a grant gets the new ciphertext. After an item-key
	// rotation the stored sealed_ik is stale, so those grants wait for a re-grant.
	if rt.s.deps.Link != nil && !res.IKChanged {
		for _, nid := range res.GrantNodes {
			if _, _, err := rt.s.deps.Link.PVPushItem(r.Context(), c.uid, nid, id); err != nil {
				pvLogPush(c.uid, nid, id, err)
			}
		}
	}
	writeJSON(w, http.StatusOK, pvItemJSON(res.Item))
}

func (rt *pvRuntime) handleDeleteItem(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if !rt.itemWrite.Allow("pvi:" + c.uid) {
		pvRateLimited(w, time.Minute)
		return
	}
	id := r.PathValue("id")
	if !pvault.ValidID(id) {
		pvBad(w, "bad item id")
		return
	}
	ver, err := strconv.ParseInt(r.URL.Query().Get("version"), 10, 64)
	if err != nil || ver < 1 {
		pvBad(w, "version query parameter is required")
		return
	}
	nodes, tomb, err := c.st.PVDeleteItem(r.Context(), c.uid, id, ver, c.now)
	var vc *contracts.PVVersionConflict
	switch {
	case errors.As(err, &vc):
		writeErrDetail(w, http.StatusConflict, "version_conflict", "the item changed; reload and retry",
			map[string]any{"current_version": vc.Current})
		return
	case errors.Is(err, contracts.ErrNotFound):
		writeErrCode(w, http.StatusNotFound, "not_found", "no such item")
		return
	case err != nil:
		pvInternal(w, "delete the item", err)
		return
	}
	if rt.s.deps.Link != nil {
		for _, nid := range nodes {
			rt.s.deps.Link.PVPushDelete(r.Context(), c.uid, nid, id, tomb)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- node grants ----

type pvGrantResult struct {
	ItemID string `json:"item_id"`
	NodeID string `json:"node_id"`
	State  string `json:"state"`
	Error  string `json:"error,omitempty"`
}

func (rt *pvRuntime) handlePutGrants(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		Grants []struct {
			ItemID   string `json:"item_id"`
			NodeID   string `json:"node_id"`
			SealedIK string `json:"sealed_ik"`
			Version  int64  `json:"version"`
		} `json:"grants"`
	}
	if !pvDecode(w, r, &in, 256<<10) {
		return
	}
	if len(in.Grants) == 0 || len(in.Grants) > 100 {
		pvBad(w, "send between 1 and 100 grants")
		return
	}
	inRoster := rosterNodeSet(c.state.Roster)
	results := make([]pvGrantResult, 0, len(in.Grants))
	for _, g := range in.Grants {
		res := pvGrantResult{ItemID: g.ItemID, NodeID: g.NodeID, State: contracts.PVGrantFailed}
		switch {
		case !pvault.ValidID(g.ItemID):
			res.Error = "bad_item_id"
		case len(g.SealedIK) == 0:
			res.Error = "sealed_ik_required"
		default:
			sealed, err := pvault.DecodeB64(g.SealedIK)
			if err != nil || (len(sealed) != pvSealedIKBytes && len(sealed) != pvSealedIKBytes+pvGrantSigBytes) {
				res.Error = "bad_sealed_ik"
				break
			}
			if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, g.NodeID); err != nil {
				res.Error = "node_not_found"
				break
			}
			if !inRoster[g.NodeID] {
				res.Error = "not_in_roster"
				break
			}
			err = c.st.PVPutGrant(r.Context(), c.uid, contracts.PVGrant{ItemID: g.ItemID, NodeID: g.NodeID, SealedIK: g.SealedIK}, g.Version, c.now)
			var vc *contracts.PVVersionConflict
			switch {
			case errors.As(err, &vc):
				res.Error = "version_conflict"
			case errors.Is(err, contracts.ErrNotFound):
				res.Error = "item_not_found"
			case err != nil:
				res.Error = "storage_error"
			default:
				res.State = contracts.PVGrantQueued
				if rt.s.deps.Link != nil {
					st, code, perr := rt.s.deps.Link.PVPushItem(r.Context(), c.uid, g.NodeID, g.ItemID)
					if perr != nil {
						pvLogPush(c.uid, g.NodeID, g.ItemID, perr)
					} else if st != "" {
						res.State = st
						if st == contracts.PVGrantFailed {
							res.Error = code
						}
					}
				}
			}
		}
		results = append(results, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// pvSealedIKBytes is crypto_box_seal of a 32-byte item key: 32 + 16 + 32.
const pvSealedIKBytes = 80

// pvGrantSigBytes is the Ed25519 signature a browser appends to a sealed_ik; the node verifies it (PVAULT-CRYPTO 5.1).
const pvGrantSigBytes = 64

func rosterNodeSet(roster string) map[string]bool {
	out := map[string]bool{}
	if roster == "" {
		return out
	}
	r, err := pvault.ParseRosterNodes(roster)
	if err != nil {
		return out
	}
	for _, id := range r {
		out[id] = true
	}
	return out
}

func (rt *pvRuntime) handleListGrants(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	gs, err := c.st.PVListGrants(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list grants", err)
		return
	}
	out := make([]map[string]any, 0, len(gs))
	for _, g := range gs {
		m := map[string]any{"item_id": g.ItemID, "node_id": g.NodeID, "state": g.State,
			"applied_version": g.AppliedVersion, "updated_at": g.UpdatedAt}
		if g.Error != "" {
			m["error"] = g.Error
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": out})
}

func (rt *pvRuntime) handleDeleteGrant(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	itemID, nodeID := r.PathValue("item_id"), r.PathValue("node_id")
	if !pvault.ValidID(itemID) {
		pvBad(w, "bad item id")
		return
	}
	it, ierr := c.st.PVGetItem(r.Context(), c.uid, itemID)
	err := c.st.PVDeleteGrant(r.Context(), c.uid, itemID, nodeID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "no such grant")
		return
	}
	if err != nil {
		pvInternal(w, "delete the grant", err)
		return
	}
	if ierr == nil && rt.s.deps.Link != nil {
		rt.s.deps.Link.PVPushDelete(r.Context(), c.uid, nodeID, itemID, it.Version)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (rt *pvRuntime) handleNodeKeys(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	keys, err := c.st.PVListNodeKeys(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list server keys", err)
		return
	}
	out := make([]map[string]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, map[string]any{"node_id": k.NodeID, "vault_pub": k.VaultPub, "fp": k.FP, "updated_at": k.UpdatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": out})
}

// ---- roster ----

func (rt *pvRuntime) handlePutRoster(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	var in struct {
		Roster string `json:"roster"`
		Sig    string `json:"sig"`
	}
	if !pvDecode(w, r, &in, 128<<10) {
		return
	}
	ro, err := pvault.ParseRoster(in.Roster, in.Sig, c.state.SignPub, c.uid, c.state.InboxPub, c.state.RosterTS)
	switch {
	case errors.Is(err, pvault.ErrRosterRollback):
		writeErrCode(w, http.StatusConflict, "roster_rollback", "the roster is not newer than the stored one")
		return
	case errors.Is(err, pvault.ErrRosterSig):
		writeErrCode(w, http.StatusForbidden, "roster_signature_invalid", "the roster signature does not verify")
		return
	case err != nil:
		pvBad(w, err.Error())
		return
	}
	ids := make([]string, 0, len(ro.Nodes))
	for _, n := range ro.Nodes {
		if _, err := rt.s.deps.Store.GetNode(r.Context(), c.uid, n.ID); err != nil {
			pvBad(w, "the roster lists a server that is not yours")
			return
		}
		ids = append(ids, n.ID)
	}
	if err := c.st.PVSetRoster(r.Context(), c.uid, in.Roster, in.Sig, ro.TS, c.now); err != nil {
		if errors.Is(err, contracts.ErrConflict) {
			writeErrCode(w, http.StatusConflict, "roster_rollback", "the roster is not newer than the stored one")
			return
		}
		pvInternal(w, "store the roster", err)
		return
	}
	if rt.s.deps.Link != nil {
		rt.s.deps.Link.PVPushRoster(r.Context(), c.uid, ids)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ts": ro.TS})
}

func (rt *pvRuntime) handleGetRoster(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	if c.state.Roster == "" {
		writeErrCode(w, http.StatusNotFound, "not_found", "no roster yet")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"roster": c.state.Roster, "sig": c.state.RosterSig, "sign_pub": c.state.SignPub, "ts": c.state.RosterTS,
	})
}

// ---- inbox ----

func (rt *pvRuntime) handleListInbox(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	rows, err := c.st.PVInboxList(r.Context(), c.uid)
	if err != nil {
		pvInternal(w, "list the inbox", err)
		return
	}
	out := make([]map[string]any, 0, len(rows))
	for _, it := range rows {
		out = append(out, map[string]any{"id": it.ID, "node_id": it.NodeID, "sealed": it.Sealed, "created_at": it.CreatedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (rt *pvRuntime) handleDeleteInbox(w http.ResponseWriter, r *http.Request, c *pvCtx) {
	id := r.PathValue("id")
	if !pvault.ValidID(id) {
		pvBad(w, "bad inbox id")
		return
	}
	err := c.st.PVInboxDelete(r.Context(), c.uid, id)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "no such inbox entry")
		return
	}
	if err != nil {
		pvInternal(w, "delete the inbox entry", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
