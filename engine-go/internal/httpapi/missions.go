package httpapi

// missions.go: per-chat mission and settings routes (docs/autonomy-contract.md 4.2).
// The loop itself lives in orch/mission.go.

import (
	"errors"
	"net/http"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
)

// registerMissions adds the mission + thread settings routes and starts the
// mission scheduler.
func (s *server) registerMissions(mux *http.ServeMux) {
	mux.Handle("GET /api/threads/{id}/mission", s.auth(http.HandlerFunc(s.handleGetMission)))
	mux.Handle("PUT /api/threads/{id}/mission", s.auth(http.HandlerFunc(s.handlePutMission)))
	mux.Handle("GET /api/threads/{id}/settings", s.auth(http.HandlerFunc(s.handleGetThreadSettings)))
	mux.Handle("PUT /api/threads/{id}/settings", s.auth(http.HandlerFunc(s.handlePutThreadSettings)))
	if s.orch != nil {
		s.orch.StartMissions()
		s.orch.StartRoutines() // routines (Phase 2): idempotent, no-op without a RoutineStore
	}
}

// missionThread loads the caller's thread or answers 404/500.
func (s *server) missionThread(w http.ResponseWriter, r *http.Request) (contracts.Thread, bool) {
	th, err := s.deps.Store.GetThread(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
		return th, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load thread")
		return th, false
	}
	return th, true
}

func (s *server) handleGetMission(w http.ResponseWriter, r *http.Request) {
	th, ok := s.missionThread(w, r)
	if !ok {
		return
	}
	m, err := s.deps.Store.GetMission(r.Context(), userIDFrom(r.Context()), th.ID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeJSON(w, http.StatusOK, map[string]any{"mission": nil})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load mission")
		return
	}
	if m.Needs == nil {
		m.Needs = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"mission": m})
}

func (s *server) handlePutMission(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) {
		return
	}
	th, ok := s.missionThread(w, r)
	if !ok {
		return
	}
	var in struct {
		Goal     *string `json:"goal"`
		State    string  `json:"state"`
		DailyCap *int    `json:"daily_cap"`
		NodeID   string  `json:"node_id"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	m, err := s.orch.SetMission(r.Context(), userIDFrom(r.Context()), th.ID, orch.MissionUpdate{
		Goal: in.Goal, State: in.State, DailyCap: in.DailyCap, NodeID: in.NodeID,
	})
	if err != nil {
		var oe *orch.Error
		if errors.As(err, &oe) {
			writeErrCode(w, oe.Status, oe.Code, oe.Message)
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not save the mission")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mission": m})
}

func (s *server) handleGetThreadSettings(w http.ResponseWriter, r *http.Request) {
	th, ok := s.missionThread(w, r)
	if !ok {
		return
	}
	ts, err := s.deps.Store.GetThreadSettings(r.Context(), userIDFrom(r.Context()), th.ID)
	if err != nil && !errors.Is(err, contracts.ErrNotFound) {
		writeErr(w, http.StatusInternalServerError, "could not load chat settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": map[string]any{"bypass": ts.Bypass}})
}

func (s *server) handlePutThreadSettings(w http.ResponseWriter, r *http.Request) {
	th, ok := s.missionThread(w, r)
	if !ok {
		return
	}
	var in struct {
		Bypass *bool `json:"bypass"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Bypass == nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_settings", "bypass is required")
		return
	}
	userID := userIDFrom(r.Context())
	if err := s.deps.Store.PutThreadSettings(r.Context(), contracts.ThreadSettings{
		ThreadID: th.ID, UserID: userID, Bypass: *in.Bypass,
	}); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save chat settings")
		return
	}
	if *in.Bypass && s.orch != nil {
		// Keep working + Bypass never waits for the owner: resume a blocked mission.
		s.orch.ResumeBypassMission(r.Context(), userID, th.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": map[string]any{"bypass": *in.Bypass}})
}
