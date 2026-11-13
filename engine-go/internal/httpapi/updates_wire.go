package httpapi

import (
	"errors"
	"github.com/synus/hub/internal/contracts"

	"context"
	"github.com/synus/hub/internal/updates"
	"net/http"
	"sync"
	"time"

	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

// nodeBusy answers the update scheduler's "is this node running work?" question
// from the task table (running, waiting or dispatched-but-unreported tasks). The
// scheduler only knows node ids, so the owner is remembered from each hello.
// Answers are cached for a few seconds: Busy is called under the scheduler lock.
type nodeBusy struct {
	s *server

	mu    sync.Mutex
	owner map[string]string // node id -> user id
	cache map[string]busyEntry
}

type busyEntry struct {
	counts map[string]int
	at     time.Time
}

const busyCacheTTL = 3 * time.Second

func newNodeBusy(s *server) *nodeBusy {
	return &nodeBusy{s: s, owner: map[string]string{}, cache: map[string]busyEntry{}}
}

// hello records the node's owner, then forwards to the scheduler's hello hook.
func (b *nodeBusy) hello(next linkhub.HelloHook) linkhub.HelloHook {
	return func(userID, nodeID string, info linkhub.HelloInfo) {
		b.mu.Lock()
		b.owner[nodeID] = userID
		b.mu.Unlock()
		next(userID, nodeID, info)
	}
}

// Busy implements updates.Busy. An unknown owner or a store error counts as idle
// (an update is never blocked forever by a failing query).
func (b *nodeBusy) Busy(nodeID string) bool {
	b.mu.Lock()
	user := b.owner[nodeID]
	e, ok := b.cache[user]
	b.mu.Unlock()
	if user == "" {
		return false
	}
	if !ok || time.Since(e.at) > busyCacheTTL {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		counts, err := b.s.deps.Store.RunningTasksByNode(ctx, user)
		cancel()
		if err != nil {
			return false
		}
		e = busyEntry{counts: counts, at: time.Now()}
		b.mu.Lock()
		b.cache[user] = e
		b.mu.Unlock()
	}
	return e.counts[nodeID] > 0
}

// handlePatchNode is PATCH /api/nodes/{id}: {"accept_delegations": bool}. Off makes
// the server refuse tasks that the user's other servers hand over to it.
func (s *server) handlePatchNode(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) {
		return
	}
	var in struct {
		AcceptDelegations *bool     `json:"accept_delegations"`
		Tags              *[]string `json:"tags"`
		Role              *string   `json:"role"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	n, ok := s.getOwnedNode(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if in.AcceptDelegations == nil && in.Tags == nil && in.Role == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "nothing to change (accept_delegations, tags or role)")
		return
	}
	if in.Tags != nil || in.Role != nil {
		if !s.patchFleetMeta(w, r, n, in.Tags, in.Role) {
			return
		}
	}
	cur := n
	if in.AcceptDelegations != nil {
		var err error
		if cur, err = s.orch.SetAcceptDelegations(r.Context(), n.UserID, n.ID, *in.AcceptDelegations); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save the setting")
			return
		}
	}
	if s.deps.Link != nil {
		s.deps.Link.EmitNodeStatus(r.Context(), n.UserID, n.ID, "", "")
	}
	view := []wire.Node{s.nodeView(cur)}
	s.addFleetMeta(r.Context(), n.UserID, view)
	writeJSON(w, http.StatusOK, map[string]any{"node": view[0]})
}

// ---- admin: release history, rollback and pin ----

func (s *server) releaseErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, updates.ErrNoHistory):
		writeErrCode(w, http.StatusConflict, "no_history", "this hub keeps no release history (no bundle volume)")
	case errors.Is(err, updates.ErrNoPrevious):
		writeErrCode(w, http.StatusConflict, "no_previous", "there is no earlier release to roll back to")
	case errors.Is(err, updates.ErrNotInStore):
		writeErrCode(w, http.StatusNotFound, "release_not_found", "no such archived release")
	default:
		writeReleaseErr(w, err, "release")
	}
}

// GET /api/admin/releases: the archived releases, newest first.
func (s *server) handleAdminReleases(w http.ResponseWriter, _ *http.Request) {
	h, err := s.releases.History(s.deps.BundleDir, builtinBundleDir())
	if err != nil {
		s.releaseErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"releases": h})
}

// POST /api/admin/releases/rollback: serve the release before the current one.
func (s *server) handleAdminRollback(w http.ResponseWriter, _ *http.Request) {
	e, err := s.releases.Rollback(s.deps.BundleDir, builtinBundleDir())
	if err != nil {
		s.releaseErr(w, err)
		return
	}
	if s.updates != nil {
		s.updates.CheckAll()
	}
	writeJSON(w, http.StatusOK, map[string]any{"release": e})
}

// POST /api/admin/releases/pin {"id"}: serve an archived release.
func (s *server) handleAdminPin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	e, err := s.releases.Pin(s.deps.BundleDir, builtinBundleDir(), in.ID)
	if err != nil {
		s.releaseErr(w, err)
		return
	}
	if s.updates != nil {
		s.updates.CheckAll()
	}
	writeJSON(w, http.StatusOK, map[string]any{"release": e})
}

// DELETE /api/admin/releases/pin: back to the latest release.
func (s *server) handleAdminUnpin(w http.ResponseWriter, _ *http.Request) {
	if err := s.releases.Unpin(s.deps.BundleDir); err != nil {
		s.releaseErr(w, err)
		return
	}
	if s.updates != nil {
		s.updates.CheckAll()
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// updateNodeOpts writes patch together with a field-level change of the node's
// install options, re-reading the row under a lock so the accept-delegations
// switch (PATCH /api/nodes/{id}) is never overwritten from a stale read. fn may be nil.
func (s *server) updateNodeOpts(ctx context.Context, n contracts.Node, fn func(*contracts.InstallOpts), patch contracts.NodePatch) (contracts.Node, error) {
	if s.orch != nil {
		return s.orch.UpdateInstallOpts(ctx, n.UserID, n.ID, fn, patch)
	}
	opts := n.InstallOpts
	if fn != nil {
		fn(&opts)
	}
	patch.InstallOpts = &opts
	return s.deps.Store.UpdateNode(ctx, n.UserID, n.ID, patch)
}

// installerOpts overlays the options a request chose (never NoDelegations, which only
// the PATCH route sets) onto the stored ones.
func installerOpts(chosen contracts.InstallOpts) func(*contracts.InstallOpts) {
	return func(o *contracts.InstallOpts) {
		keep := o.NoDelegations
		*o = chosen
		o.NoDelegations = keep
	}
}
