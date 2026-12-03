package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/synus/hub/internal/updates"
)

// Staged rollout admin API (canary servers, waves, soak time, error threshold,
// resume/skip of a paused release).

// GET /api/admin/releases/rollout
func (s *server) handleAdminRollout(w http.ResponseWriter, _ *http.Request) {
	if s.updates == nil {
		writeJSON(w, http.StatusOK, map[string]any{"rollout": updates.DisabledRolloutView()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rollout": s.updates.Rollout()})
}

// PUT /api/admin/releases/rollout
//
//	{"soak_minutes": n, "canary_nodes": [ids],
//	 "auto_pick_canary": bool, "waves": [10, 50, 100], "error_threshold": 0.1}
//
// Every field is optional: an absent field (or soak_minutes 0) keeps the
// current value, so older panels that only send soak_minutes + canary_nodes
// keep working. waves [] restores the default waves; [100] means canary, then
// everyone. error_threshold below 1 is a share of the wave's servers, 1 or more
// a server count, 0 the default.
func (s *server) handleAdminRolloutSet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SoakMinutes    int       `json:"soak_minutes"`
		CanaryNodes    *[]string `json:"canary_nodes"`
		AutoPickCanary *bool     `json:"auto_pick_canary"`
		Waves          *[]int    `json:"waves"`
		ErrorThreshold *float64  `json:"error_threshold"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if s.updates == nil || in.SoakMinutes < 0 || in.SoakMinutes > 7*24*60 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "soak_minutes must be between 1 and 10080")
		return
	}
	// A deleted server can never get healthy on a release: keeping it as a canary would hold
	// every release forever. Only servers that still exist are kept (when the list is known).
	if in.CanaryNodes != nil && len(*in.CanaryNodes) > 0 {
		if nodes, _, truncated, err := s.fleetStoredNodes(r.Context()); err == nil && !truncated && len(nodes) > 0 {
			exists := map[string]bool{}
			for _, n := range nodes {
				exists[n.ID] = true
			}
			keep := make([]string, 0, len(*in.CanaryNodes))
			for _, id := range *in.CanaryNodes {
				if exists[id] {
					keep = append(keep, id)
				}
			}
			in.CanaryNodes = &keep
		}
	}
	err := s.updates.ConfigureRolloutPolicy(updates.RolloutPolicy{
		SoakSeconds: in.SoakMinutes * 60, CanaryNodes: in.CanaryNodes, AutoPickCanary: in.AutoPickCanary,
		Waves: in.Waves, ErrorThreshold: in.ErrorThreshold,
	})
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "invalid rollout settings (waves 1-100, at most 10; error_threshold >= 0)")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rollout": s.updates.Rollout()})
}

// pruneDeletedCanaries drops flagged canaries that are no longer stored servers. Servers deleted
// before ForgetNode existed (or while the hub was down) would otherwise hold every release at the
// canary stage until an admin re-saved the rollout settings. Runs once at boot; it only acts when
// the full server list is known.
func (s *server) pruneDeletedCanaries(ctx context.Context) int {
	if s.updates == nil {
		return 0
	}
	flagged := s.updates.Rollout().CanaryNodes
	if len(flagged) == 0 {
		return 0
	}
	nodes, _, truncated, err := s.fleetStoredNodes(ctx)
	if err != nil || truncated || s.acct == nil {
		return 0
	}
	exists := map[string]bool{}
	for _, n := range nodes {
		exists[n.ID] = true
	}
	dropped := 0
	for _, id := range flagged {
		if !exists[id] {
			s.updates.ForgetNode(id)
			dropped++
		}
	}
	if dropped > 0 {
		log.Printf("updates: dropped %d deleted server(s) from the rollout canaries", dropped)
	}
	return dropped
}

// POST /api/admin/releases/rollout/resume: retry the canaries (or the failing servers of the wave) of a paused release.
func (s *server) handleAdminRolloutResume(w http.ResponseWriter, _ *http.Request) {
	s.rolloutAction(w, func() error { return s.updates.ResumeRollout() })
}

// POST /api/admin/releases/rollout/skip: open the release for every server now.
func (s *server) handleAdminRolloutSkip(w http.ResponseWriter, _ *http.Request) {
	s.rolloutAction(w, func() error { return s.updates.SkipRollout() })
}

func (s *server) rolloutAction(w http.ResponseWriter, fn func() error) {
	if s.updates == nil {
		writeErrCode(w, http.StatusConflict, "no_rollout", "staged rollout is not active on this hub")
		return
	}
	if err := fn(); err != nil {
		if errors.Is(err, updates.ErrNotPaused) || errors.Is(err, updates.ErrBadRollout) {
			writeErrCode(w, http.StatusConflict, "nothing_to_do", "the release is not waiting on a canary or a wave")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not change the rollout")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rollout": s.updates.Rollout()})
}
