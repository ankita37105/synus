package httpapi

// GET /api/fleet (docs/autonomy-contract.md 6.4): one owner-scoped view of
// every server (with live capacity) and every live task across all servers
// and projects, so the web Fleet page can show hundreds of agents at once.

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/synus/hub/internal/contracts"
)

const (
	fleetViewMaxTasks   = 1000
	fleetViewRecentDone = 2 * time.Hour
)

type fleetServerView struct {
	ID       string                  `json:"id"`
	Name     string                  `json:"name"`
	Status   string                  `json:"status"`
	Capacity *contracts.NodeCapacity `json:"capacity"` // null when unknown
}

type fleetTaskView struct {
	ID       string `json:"id"`
	ThreadID string `json:"thread_id"`
	// ProjectID is "" (not null) for a quick chat outside any project; treat
	// "" as "no project". ProjectName is then omitted too.
	ProjectID     string `json:"project_id"`
	ProjectName   string `json:"project_name,omitempty"`
	NodeID        string `json:"node_id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	AgentsRunning int    `json:"agents_running"`
	AgentsTotal   int    `json:"agents_total"`
	NeedsYou      bool   `json:"needs_you"`
	// UpdatedAt is the task's latest known time in unix ms: finished_at when
	// set, else started_at (set at creation; tasks have no separate
	// created_at). Stored times have one-second precision.
	UpdatedAt int64 `json:"updated_at"`
}

func (s *server) registerFleetView(mux *http.ServeMux) {
	mux.Handle("GET /api/fleet", s.auth(http.HandlerFunc(s.handleFleetView)))
}

func (s *server) handleFleetView(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	userID := userIDFrom(ctx)

	nodes, err := s.deps.Store.ListNodes(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load servers")
		return
	}
	servers := make([]fleetServerView, 0, len(nodes))
	for _, n := range nodes {
		if n.UserID != "" && n.UserID != userID {
			continue
		}
		v := s.nodeView(n)
		servers = append(servers, fleetServerView{ID: n.ID, Name: n.Name, Status: v.Status, Capacity: s.nodeCapacity(n.ID)})
	}

	// The store caps one list at 500 rows, so ask per status: each gets its newest.
	cutoff := time.Now().Add(-fleetViewRecentDone)
	seen := map[string]bool{}
	var tasks []contracts.Task
	for _, st := range []string{contracts.TaskRunning, contracts.TaskWaiting, contracts.TaskQueued, contracts.TaskDone, contracts.TaskFailed} {
		list, err := s.deps.Store.ListTasks(ctx, userID, st)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load tasks")
			return
		}
		for _, t := range list {
			if seen[t.ID] || t.Status != st || (t.UserID != "" && t.UserID != userID) {
				continue
			}
			if contracts.TaskTerminal(t.Status) {
				at := t.FinishedAt
				if at.IsZero() {
					at = t.StartedAt
				}
				if at.Before(cutoff) {
					continue
				}
			}
			seen[t.ID] = true
			tasks = append(tasks, t)
		}
	}
	sort.SliceStable(tasks, func(i, j int) bool { return tasks[i].StartedAt.After(tasks[j].StartedAt) })
	if len(tasks) > fleetViewMaxTasks {
		tasks = tasks[:fleetViewMaxTasks]
	}

	// One project lookup for the whole view; a failure only drops the names.
	projectNames := map[string]string{}
	if projects, err := s.deps.Store.ListProjects(ctx, userID); err == nil {
		for _, p := range projects {
			if p.UserID == "" || p.UserID == userID {
				projectNames[p.ID] = p.Name
			}
		}
	}

	out := make([]fleetTaskView, 0, len(tasks))
	for _, t := range tasks {
		updated := t.FinishedAt
		if updated.IsZero() || t.StartedAt.After(updated) {
			updated = t.StartedAt
		}
		v := fleetTaskView{
			ID: t.ID, ThreadID: t.ThreadID, ProjectID: t.ProjectID, NodeID: t.NodeID,
			Title: t.Title, Status: t.Status, NeedsYou: t.Status == contracts.TaskWaiting,
		}
		if t.ProjectID != "" {
			v.ProjectName = projectNames[t.ProjectID]
		}
		if !updated.IsZero() {
			v.UpdatedAt = updated.UnixMilli()
		}
		if s.deps.Link != nil {
			list, _ := s.deps.Link.Agents(t.ID)
			final := contracts.TaskTerminal(t.Status)
			for _, raw := range list {
				var a struct {
					Status string `json:"status"`
				}
				if json.Unmarshal(raw, &a) != nil {
					continue
				}
				v.AgentsTotal++
				if final {
					continue // the task's end closed every agent (see closeAgents)
				}
				switch a.Status {
				case "running":
					v.AgentsRunning++
				case "waiting":
					v.AgentsRunning++
					v.NeedsYou = true
				}
			}
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers, "tasks": out})
}

// nodeCapacity is the server's last reported capacity (contract 6.1), or nil
// (JSON null) when the link hub has none.
func (s *server) nodeCapacity(nodeID string) *contracts.NodeCapacity {
	if s.deps.Link == nil {
		return nil
	}
	c, ok := s.deps.Link.Capacity(nodeID)
	if !ok {
		return nil
	}
	return &c
}
