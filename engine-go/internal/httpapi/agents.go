package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/nexus/engine/internal/contracts"
)

type agentRunRequest struct {
	Goal     string `json:"goal"`
	ThreadID string `json:"thread_id,omitempty"`
}

// handleAgentsRun plans a goal into a sub-agent DAG and runs it. Progress is
// emitted through the SAME appendAndPublish path chat.go uses, so every node's
// subagent_delta / status event lands in the per-user sync log and fans out live
// to connected clients (web SubAgentCard, Android), exactly like a chat turn.
//
// Run is executed synchronously within the request so its emitted events are
// persisted under a live request context; the Supervisor bounds node fan-out
// with its own worker pool (ARCHITECTURE.md §Sub-agent DAG).
func (s *server) handleAgentsRun(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())

	if s.deps.Supervisor == nil {
		writeErr(w, http.StatusServiceUnavailable, "sub-agent supervisor not available")
		return
	}

	var in agentRunRequest
	if !decodeJSON(w, r, &in) {
		return
	}
	in.Goal = strings.TrimSpace(in.Goal)
	if in.Goal == "" {
		writeErr(w, http.StatusBadRequest, "goal is required")
		return
	}
	threadID := strings.TrimSpace(in.ThreadID)
	if threadID == "" {
		threadID = randomID("thr")
	}

	dag, err := s.deps.Supervisor.Plan(r.Context(), in.Goal)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "could not plan goal: "+err.Error())
		return
	}

	// Announce the run so clients render it immediately.
	startPayload, _ := json.Marshal(map[string]any{
		"goal": in.Goal, "nodes": len(dag.Nodes), "status": "running",
	})
	s.appendAndPublish(r, userID, contracts.SyncEvent{
		ThreadID: threadID, Kind: "status", Payload: startPayload, CreatedAt: time.Now(),
	})

	// emit bridges Supervisor progress into the sync log. Events without a
	// thread/timestamp inherit this run's thread and now.
	emit := func(e contracts.SyncEvent) {
		if e.ThreadID == "" {
			e.ThreadID = threadID
		}
		if e.CreatedAt.IsZero() {
			e.CreatedAt = time.Now()
		}
		s.appendAndPublish(r, userID, e)
	}

	runErr := s.deps.Supervisor.Run(r.Context(), userID, dag, emit)

	status := "done"
	if runErr != nil {
		status = "error"
	}
	donePayload, _ := json.Marshal(map[string]any{"status": status})
	s.appendAndPublish(r, userID, contracts.SyncEvent{
		ThreadID: threadID, Kind: "status", Payload: donePayload, CreatedAt: time.Now(),
	})

	if runErr != nil {
		writeErr(w, http.StatusBadGateway, "sub-agent run failed: "+runErr.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"thread_id": threadID,
		"nodes":     len(dag.Nodes),
		"status":    status,
	})
}
