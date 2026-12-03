package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/usererr"
	"github.com/synus/hub/internal/wire"
)

// registerFleet mounts the fleet routes. Owned by its own work unit so the
// shared route table in api.go never needs editing again.
//
//	GET  /api/fleet/plans?thread_id=ID          plans of a chat with their lanes
//	GET  /api/fleet/plans/{id}                  one plan
//	POST /api/fleet/plans/{id}/stop             stop every lane
//	POST /api/fleet/plans/{id}/lanes/{label}/stop
//	GET  /api/fleet/claims                      live resource claims
//
// Tags and roles are edited with PATCH /api/nodes/{id} {tags, role}.
func (s *server) registerFleet(mux *http.ServeMux) {
	mux.Handle("GET /api/fleet/plans", s.auth(http.HandlerFunc(s.handleFleetPlans)))
	mux.Handle("GET /api/fleet/plans/{id}", s.auth(http.HandlerFunc(s.handleFleetPlan)))
	mux.Handle("POST /api/fleet/plans/{id}/stop", s.auth(http.HandlerFunc(s.handleFleetStopPlan)))
	mux.Handle("POST /api/fleet/plans/{id}/lanes/{label}/stop", s.auth(http.HandlerFunc(s.handleFleetStopLane)))
	mux.Handle("GET /api/fleet/claims", s.auth(http.HandlerFunc(s.handleFleetClaims)))
}

func (s *server) fleet() *orch.Fleet {
	if s.orch == nil {
		return nil
	}
	return s.orch.Fleet()
}

func (s *server) requireFleet(w http.ResponseWriter) *orch.Fleet {
	f := s.fleet()
	if f == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "multi-server plans are not available on this hub")
	}
	return f
}

// fleetStore is the FleetStore behind the hub store, or nil.
func (s *server) fleetStore() contracts.FleetStore {
	fs, _ := s.deps.Store.(contracts.FleetStore)
	return fs
}

// addFleetMeta fills tags and role on node views (best effort).
func (s *server) addFleetMeta(ctx context.Context, userID string, nodes []wire.Node) {
	fs := s.fleetStore()
	if fs == nil || len(nodes) == 0 {
		return
	}
	meta, err := fs.ListNodeFleet(ctx, userID)
	if err != nil {
		return
	}
	for i := range nodes {
		if m, ok := meta[nodes[i].ID]; ok {
			nodes[i].Tags, nodes[i].Role = m.Tags, m.Role
		}
	}
}

// patchFleetMeta validates and stores tags and/or role for PATCH /api/nodes/{id}.
// It writes the error response itself and reports whether to go on.
func (s *server) patchFleetMeta(w http.ResponseWriter, r *http.Request, n contracts.Node, tags *[]string, role *string) bool {
	fs := s.fleetStore()
	if fs == nil {
		writeErrCode(w, http.StatusServiceUnavailable, "unavailable", "server tags are not available on this hub")
		return false
	}
	cur, err := fs.GetNodeFleet(r.Context(), n.UserID, n.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load server tags")
		return false
	}
	if tags != nil {
		cur.Tags = *tags
	}
	if role != nil {
		cur.Role = *role
	}
	norm, err := contracts.NormalizeNodeFleet(cur)
	if err != nil {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", err.Error())
		return false
	}
	if err := fs.SetNodeFleet(r.Context(), n.UserID, n.ID, norm); err != nil {
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "node_not_found", "no such server")
		} else {
			writeErr(w, http.StatusInternalServerError, "could not save tags")
		}
		return false
	}
	return true
}

type planView struct {
	ID        string `json:"id"`
	ThreadID  string `json:"thread_id"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"created_at"`
	// ParentTaskID is the run that started the fan-out: the chat times the card from its end.
	ParentTaskID string               `json:"parent_task_id,omitempty"`
	Lanes        []contracts.PlanLane `json:"lanes"`
}

func (s *server) planView(ctx context.Context, f *orch.Fleet, userID string, p contracts.Plan) (planView, error) {
	lanes, err := f.Store().ListPlanLanes(ctx, userID, p.ID)
	if err != nil {
		return planView{}, err
	}
	// A "pending" lane with no task of a plan this hub no longer runs ended before it
	// started. A plan still marked running and only just created may not be registered
	// yet, so it gets a minute before its lanes are called dead (a hub restart leaves
	// plans marked running).
	dead := !f.IsLive(p.ID) && (p.Status != contracts.PlanRunning || time.Since(p.CreatedAt) > time.Minute)
	for i := range lanes {
		lanes[i].Waiting = f.Note(p.ID, lanes[i].Label)
		if lanes[i].Status == "pending" && lanes[i].TaskID == "" && dead {
			// it ended before it ever had a task: show why, not "Queued" forever
			lanes[i].Status, lanes[i].Waiting = contracts.TaskFailed, ""
			lanes[i].Error = "Could not start: " + f.LaneEnd(p.ID, lanes[i].Label)
		}
		scrubLane(&lanes[i])
		if lanes[i].Summary != "" {
			lanes[i].Summary = fleetClip(lanes[i].Summary, 2048)
		}
	}
	return planView{ID: p.ID, ThreadID: p.ThreadID, Status: p.Status, CreatedAt: p.CreatedAt.Unix(), ParentTaskID: p.ParentTaskID, Lanes: lanes}, nil
}

func fleetClip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *server) handleFleetPlans(w http.ResponseWriter, r *http.Request) {
	f := s.requireFleet(w)
	if f == nil {
		return
	}
	userID := userIDFrom(r.Context())
	thread := strings.TrimSpace(r.URL.Query().Get("thread_id"))
	if thread == "" || len(thread) > 128 {
		writeErrCode(w, http.StatusBadRequest, "invalid_request", "thread_id is required")
		return
	}
	plans, err := f.Store().ListPlans(r.Context(), userID, thread)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load plans")
		return
	}
	out := make([]planView, 0, len(plans))
	for i := len(plans) - 1; i >= 0; i-- { // oldest first, like the chat
		v, err := s.planView(r.Context(), f, userID, plans[i])
		if err != nil {
			continue
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": out})
}

func (s *server) handleFleetPlan(w http.ResponseWriter, r *http.Request) {
	f := s.requireFleet(w)
	if f == nil {
		return
	}
	userID := userIDFrom(r.Context())
	p, err := f.Store().GetPlan(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "plan_not_found", "no such plan")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the plan")
		return
	}
	v, err := s.planView(r.Context(), f, userID, p)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the plan")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *server) handleFleetStopPlan(w http.ResponseWriter, r *http.Request) {
	f := s.requireFleet(w)
	if f == nil {
		return
	}
	if err := f.StopPlan(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err != nil {
		writeErrCode(w, http.StatusNotFound, "plan_not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleFleetStopLane(w http.ResponseWriter, r *http.Request) {
	f := s.requireFleet(w)
	if f == nil {
		return
	}
	if err := f.StopLane(r.Context(), userIDFrom(r.Context()), r.PathValue("id"), r.PathValue("label")); err != nil {
		writeErrCode(w, http.StatusNotFound, "lane_not_found", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *server) handleFleetClaims(w http.ResponseWriter, r *http.Request) {
	f := s.requireFleet(w)
	if f == nil {
		return
	}
	cl, err := f.Store().ListClaims(r.Context(), userIDFrom(r.Context()), time.Now())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load claims")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"claims": cl})
}

// scrubLane replaces a model/provider error in a lane with a calm sentence.
func scrubLane(l *contracts.PlanLane) {
	l.Error = usererr.SafeNeutral(l.Error)
	if l.Status == contracts.TaskFailed { // a failed lane's summary is its error text
		l.Summary = usererr.SafeNeutral(l.Summary)
	}
}
