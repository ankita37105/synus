package httpapi

// Agent panel REST (docs/agent-panel-contract.md section 3): list and control
// the subagents of one node task. The hub keeps only an in-memory book of
// SubAgent snapshots (linkhub/agents.go); every control call is forwarded to
// the task's server as one acked agent_control frame.

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/orch"
	"github.com/synus/hub/internal/usererr"
	"github.com/synus/hub/internal/wire"
)

const (
	agentControlsPerMin = 30 // control calls per task per minute
	agentListsPerMin    = 6  // GET-triggered node list refills per task per minute
	agentListWait       = 5 * time.Second
	// agentAckWait covers the node's own budget (5 s run-id wait + 15 s agent call): a spawn that
	// outlives a shorter hub wait would still start, and the user's retry would start it twice.
	agentAckWait    = 25 * time.Second
	maxAgentGoal    = 8000 // runes
	maxAgentName    = 60
	maxAgentRole    = 40
	maxAgentContext = 8000
	maxAgentText    = 16384 // bytes
)

var agentModelPattern = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,128}$`)

type agentLimiters struct{ control, list Limiter }

var agentLims sync.Map // *server -> *agentLimiters

func (s *server) agentLimits() *agentLimiters {
	if v, ok := agentLims.Load(s); ok {
		return v.(*agentLimiters)
	}
	mk := func(name string, limit int) Limiter {
		if s.deps.NewLimiter != nil {
			if l := s.deps.NewLimiter(name, limit, time.Minute); l != nil {
				return l
			}
		}
		return newRateLimiter(limit, time.Minute, loginMaxKeys)
	}
	v, _ := agentLims.LoadOrStore(s, &agentLimiters{control: mk("agent_control", agentControlsPerMin), list: mk("agent_list", agentListsPerMin)})
	return v.(*agentLimiters)
}

func (s *server) registerAgents(mux *http.ServeMux) {
	h := func(f http.HandlerFunc) http.Handler { return s.auth(f) }
	mux.Handle("GET /api/tasks/{id}/agents", h(s.handleListAgents))
	mux.Handle("POST /api/tasks/{id}/agents", h(s.handleSpawnAgent))
	mux.Handle("POST /api/tasks/{id}/agents/pause-all", h(s.handleAgentsAll(wire.AgentActPauseAll)))
	mux.Handle("POST /api/tasks/{id}/agents/resume-all", h(s.handleAgentsAll(wire.AgentActResumeAll)))
	mux.Handle("POST /api/tasks/{id}/agents/stop-all", h(s.handleAgentsAll(wire.AgentActStopAll)))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/message", h(s.handleMessageAgent))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/pause", h(s.handleAgentAction(wire.AgentActPause)))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/resume", h(s.handleAgentAction(wire.AgentActResume)))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/stop", h(s.handleAgentAction(wire.AgentActStop)))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/retry", h(s.handleRetryAgent))
	mux.Handle("POST /api/tasks/{id}/agents/{aid}/followup", h(s.handleFollowupAgent))
}

// ownedTask loads the caller's task (404 task_not_found otherwise).
func (s *server) ownedTask(w http.ResponseWriter, r *http.Request) (contracts.Task, bool) {
	t, err := s.deps.Store.GetTask(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "task_not_found", "no such task")
		return contracts.Task{}, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load task")
		return contracts.Task{}, false
	}
	if t.UserID != "" && t.UserID != userIDFrom(r.Context()) {
		writeErrCode(w, http.StatusNotFound, "task_not_found", "no such task")
		return contracts.Task{}, false
	}
	return t, true
}

// agentNode reports whether the task runs on a server whose link controls subagents.
func (s *server) agentNode(r *http.Request, t contracts.Task) bool {
	if s.deps.Link == nil || t.NodeID == "" || t.NodeID == cloudagent.NodeID {
		return false
	}
	n, err := s.deps.Store.GetNode(r.Context(), t.UserID, t.NodeID)
	return err == nil && wire.HasCap(n.Caps, wire.CapAgents)
}

// controlTask runs the checks every control route shares, in contract order:
// owner, rate limit, final task, cloud/old server, server online.
func (s *server) controlTask(w http.ResponseWriter, r *http.Request) (contracts.Task, bool) {
	t, ok := s.ownedTask(w, r)
	if !ok {
		return t, false
	}
	if !s.agentLimits().control.Allow("task:" + t.ID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many agent controls for this task; wait a minute")
		return t, false
	}
	if contracts.TaskTerminal(t.Status) {
		writeErrCode(w, http.StatusConflict, "task_finished", "the task already finished")
		return t, false
	}
	if t.NodeID == cloudagent.NodeID || s.deps.Link == nil {
		writeErrCode(w, http.StatusConflict, wire.CodeNotSupported, "this task cannot run subagents")
		return t, false
	}
	if !s.agentNode(r, t) {
		writeErrCode(w, http.StatusConflict, wire.CodeNotSupported, "this server cannot control subagents yet; update it")
		return t, false
	}
	if !s.deps.Link.IsOnline(t.NodeID) {
		writeErrCode(w, http.StatusServiceUnavailable, "node_offline", "the server is offline")
		return t, false
	}
	return t, true
}

// agentAckHead is the ack body: the generic head plus AgentControlReply.
type agentAckHead struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Code  string `json:"code"`
	wire.AgentControlReply
}

// sendAgentControl forwards one agent_control frame and maps the ack to HTTP
// errors. It reports the reply and whether the node said ok.
func (s *server) sendAgentControl(w http.ResponseWriter, r *http.Request, t contracts.Task, d wire.AgentControlData) (wire.AgentControlReply, bool) {
	d.TaskID = t.ID
	ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameAgentControl, d, agentAckWait)
	switch {
	case errors.Is(err, linkhub.ErrOffline):
		writeErrCode(w, http.StatusServiceUnavailable, "node_offline", "the server is offline")
		return wire.AgentControlReply{}, false
	case errors.Is(err, linkhub.ErrTimeout):
		writeErrCode(w, http.StatusGatewayTimeout, "node_timeout", "the server did not answer in time")
		return wire.AgentControlReply{}, false
	case err != nil:
		writeErrCode(w, http.StatusBadGateway, "node_error", "could not reach the server")
		return wire.AgentControlReply{}, false
	}
	var head agentAckHead
	_ = json.Unmarshal(ack.Raw, &head)
	if ack.OK {
		return head.AgentControlReply, true
	}
	msg := clipText(ack.Error, 200)
	if msg == "" {
		msg = clipText(head.Error, 200)
	}
	or := func(def string) string {
		if msg != "" {
			return msg
		}
		return def
	}
	switch head.Code {
	case wire.CodeAgentNotFound:
		writeErrCode(w, http.StatusNotFound, wire.CodeAgentNotFound, or("no such agent in this task"))
	case wire.CodeAgentFinished:
		writeErrCode(w, http.StatusConflict, wire.CodeAgentFinished, or("the agent already finished"))
	case wire.CodeAgentRunning:
		writeErrCode(w, http.StatusConflict, wire.CodeAgentRunning, or("the agent is still running"))
	case wire.CodeLimit:
		writeErrCode(w, http.StatusConflict, wire.CodeLimit, or("the server is already running as many agents as it allows"))
	case wire.CodeNotSupported, wire.CodeNotImplemented:
		writeErrCode(w, http.StatusConflict, wire.CodeNotSupported, or("this server cannot control subagents yet; update it"))
	case wire.CodeNotRunning:
		// The run already ended on the server (its task_update may still be on the way).
		writeErrCode(w, http.StatusConflict, "task_finished", or("the task is no longer running"))
	case wire.CodeBusy:
		writeErrCode(w, http.StatusConflict, wire.CodeBusy, or("the task is still starting; try again in a moment"))
	default:
		writeErrCode(w, http.StatusBadGateway, "node_error", or("the server could not do that"))
	}
	return wire.AgentControlReply{}, false
}

// ---- list ----

func (s *server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	t, ok := s.ownedTask(w, r)
	if !ok {
		return
	}
	empty := []json.RawMessage{}
	if t.NodeID == cloudagent.NodeID || s.deps.Link == nil {
		writeJSON(w, http.StatusOK, map[string]any{"agents": empty, "supported": false, "all_paused": false})
		return
	}
	supported := s.agentNode(r, t)
	final := contracts.TaskTerminal(t.Status)
	list, known := s.deps.Link.Agents(t.ID)
	if !known && supported && !final && s.deps.Link.IsOnline(t.NodeID) && s.agentLimits().list.Allow("task:"+t.ID) {
		// Nothing in the book for a live task (the hub restarted): ask the server.
		ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameAgentControl,
			wire.AgentControlData{TaskID: t.ID, Action: wire.AgentActList}, agentListWait)
		if err == nil && ack.OK {
			var head agentAckHead
			if json.Unmarshal(ack.Raw, &head) == nil {
				s.deps.Link.FillAgents(t.ID, head.Agents)
				s.deps.Link.SetAgentsPaused(t.ID, head.AllPaused)
				list, _ = s.deps.Link.Agents(t.ID)
			}
		}
	}
	if list == nil {
		list = empty
	}
	if final {
		list = closeAgents(list)
	}
	list = scrubAgents(list)
	writeJSON(w, http.StatusOK, map[string]any{
		"agents": list, "supported": supported, "all_paused": !final && s.deps.Link.AgentsPaused(t.ID),
	})
}

// closeAgents shows the agents of a finished task as final with no controls:
// an agent still open in the book lost its run with the task.
func closeAgents(list []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(list))
	for _, raw := range list {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		var st string
		_ = json.Unmarshal(m["status"], &st)
		if st != "done" && st != "failed" && st != "stopped" {
			m["status"] = json.RawMessage(`"stopped"`)
			m["current_step"] = json.RawMessage(`""`)
			m["pending_approval"] = json.RawMessage("null")
		}
		m["can"] = json.RawMessage("[]")
		if b, err := json.Marshal(m); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// ---- spawn / retry ----

type spawnAgentIn struct {
	Goal    string `json:"goal"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	Model   string `json:"model"`
	Context string `json:"context"`
}

func validAgentFields(w http.ResponseWriter, in *spawnAgentIn, goalRequired bool) bool {
	in.Goal = strings.TrimSpace(in.Goal)
	in.Name = strings.TrimSpace(in.Name)
	in.Role = strings.TrimSpace(in.Role)
	in.Model = strings.TrimSpace(in.Model)
	switch {
	case (goalRequired && in.Goal == "") || utf8.RuneCountInString(in.Goal) > maxAgentGoal || !utf8.ValidString(in.Goal):
		writeErrCode(w, http.StatusBadRequest, "invalid_goal", "goal must be 1 to 8000 characters")
	case utf8.RuneCountInString(in.Name) > maxAgentName || hasControl(in.Name):
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be at most 60 characters")
	case utf8.RuneCountInString(in.Role) > maxAgentRole || hasControl(in.Role):
		writeErrCode(w, http.StatusBadRequest, "invalid_role", "role must be at most 40 characters")
	case in.Model != "" && !agentModelPattern.MatchString(in.Model):
		writeErrCode(w, http.StatusBadRequest, "invalid_model", "model is not a valid model id")
	case utf8.RuneCountInString(in.Context) > maxAgentContext || !utf8.ValidString(in.Context):
		writeErrCode(w, http.StatusBadRequest, "invalid_context", "context must be at most 8000 characters")
	default:
		return true
	}
	return false
}

func hasControl(s string) bool {
	for _, c := range s {
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

func (s *server) handleSpawnAgent(w http.ResponseWriter, r *http.Request) {
	var in spawnAgentIn
	if !decodeJSON(w, r, &in) || !validAgentFields(w, &in, true) {
		return
	}
	t, ok := s.controlTask(w, r)
	if !ok {
		return
	}
	rep, ok := s.sendAgentControl(w, r, t, wire.AgentControlData{
		Action: wire.AgentActSpawn, Goal: in.Goal, Name: in.Name, Role: in.Role, Model: in.Model, Context: in.Context,
	})
	if !ok {
		return
	}
	s.writeNewAgent(w, t, rep)
}

func (s *server) handleRetryAgent(w http.ResponseWriter, r *http.Request) {
	aid, ok := agentIDParam(w, r)
	if !ok {
		return
	}
	var body struct {
		Goal    string `json:"goal"`
		Model   string `json:"model"`
		Context string `json:"context"`
	}
	if !decodeJSONOptional(w, r, &body) {
		return
	}
	in := spawnAgentIn{Goal: body.Goal, Model: body.Model, Context: body.Context}
	if !validAgentFields(w, &in, false) {
		return
	}
	t, ok := s.controlTask(w, r)
	if !ok {
		return
	}
	rep, ok := s.sendAgentControl(w, r, t, wire.AgentControlData{
		Action: wire.AgentActRetry, AgentID: aid, Goal: in.Goal, Model: in.Model, Context: in.Context,
	})
	if !ok {
		return
	}
	s.writeNewAgent(w, t, rep)
}

// writeNewAgent answers spawn/retry with the node's SubAgent (task_id forced)
// and records it in the book so a GET right after sees it.
func (s *server) writeNewAgent(w http.ResponseWriter, t contracts.Task, rep wire.AgentControlReply) {
	var m map[string]json.RawMessage
	var id string
	if json.Unmarshal(rep.Agent, &m) == nil && m != nil {
		_ = json.Unmarshal(m["id"], &id)
	}
	if !wire.AgentIDPattern.MatchString(id) {
		writeErrCode(w, http.StatusBadGateway, "node_error", "the server did not return the new agent")
		return
	}
	m["task_id"], _ = json.Marshal(t.ID)
	raw, _ := json.Marshal(m)
	s.deps.Link.PutAgent(t.ID, raw)
	writeJSON(w, http.StatusAccepted, map[string]any{"agent": scrubAgent(raw)})
}

// ---- per-agent controls ----

func agentIDParam(w http.ResponseWriter, r *http.Request) (string, bool) {
	aid := r.PathValue("aid")
	if !wire.AgentIDPattern.MatchString(aid) {
		writeErrCode(w, http.StatusBadRequest, "invalid_agent_id", "agent id is not valid")
		return "", false
	}
	return aid, true
}

func (s *server) handleMessageAgent(w http.ResponseWriter, r *http.Request) {
	aid, ok := agentIDParam(w, r)
	if !ok {
		return
	}
	var in struct {
		Text string `json:"text"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Text) == "" || len(in.Text) > maxAgentText || !utf8.ValidString(in.Text) {
		writeErrCode(w, http.StatusBadRequest, "invalid_text", "text must be 1 to 16384 bytes")
		return
	}
	t, ok := s.controlTask(w, r)
	if !ok {
		return
	}
	rep, ok := s.sendAgentControl(w, r, t, wire.AgentControlData{Action: wire.AgentActMessage, AgentID: aid, Text: in.Text})
	if !ok {
		return
	}
	st := rep.Status
	if st != "rejected" {
		st = "queued"
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": st})
}

func (s *server) handleAgentAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		aid, ok := agentIDParam(w, r)
		if !ok {
			return
		}
		if !decodeJSONOptional(w, r, &struct{}{}) {
			return
		}
		t, ok := s.controlTask(w, r)
		if !ok {
			return
		}
		if _, ok := s.sendAgentControl(w, r, t, wire.AgentControlData{Action: action, AgentID: aid}); !ok {
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

func (s *server) handleAgentsAll(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !decodeJSONOptional(w, r, &struct{}{}) {
			return
		}
		t, ok := s.controlTask(w, r)
		if !ok {
			return
		}
		if _, ok := s.sendAgentControl(w, r, t, wire.AgentControlData{Action: action}); !ok {
			return
		}
		switch action {
		case wire.AgentActPauseAll:
			s.deps.Link.SetAgentsPaused(t.ID, true)
		case wire.AgentActResumeAll:
			s.deps.Link.SetAgentsPaused(t.ID, false)
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// ---- follow-up (docs/autonomy-contract.md 4.2) ----

const (
	maxFollowUpFiles    = 100
	maxFollowUpFilePath = 1024 // bytes
)

type followupIn struct {
	Text    string   `json:"text"`
	Name    string   `json:"name"`
	Goal    string   `json:"goal"`
	Summary string   `json:"summary"`
	Files   []string `json:"files"`
}

func validFollowup(w http.ResponseWriter, in *followupIn) bool {
	in.Name = strings.TrimSpace(in.Name)
	in.Goal = strings.TrimSpace(in.Goal)
	in.Summary = strings.TrimSpace(in.Summary)
	switch {
	case strings.TrimSpace(in.Text) == "" || len(in.Text) > maxAgentText || !utf8.ValidString(in.Text):
		writeErrCode(w, http.StatusBadRequest, "invalid_text", "text must be 1 to 16384 bytes")
	case utf8.RuneCountInString(in.Name) > maxAgentName || hasControl(in.Name) || !utf8.ValidString(in.Name):
		writeErrCode(w, http.StatusBadRequest, "invalid_name", "name must be at most 60 characters")
	case utf8.RuneCountInString(in.Goal) > wire.MaxFollowUpGoalChars || !utf8.ValidString(in.Goal):
		writeErrCode(w, http.StatusBadRequest, "invalid_goal", "goal must be at most 8000 characters")
	case utf8.RuneCountInString(in.Summary) > wire.MaxFollowUpSumChars || !utf8.ValidString(in.Summary):
		writeErrCode(w, http.StatusBadRequest, "invalid_summary", "summary must be at most 16000 characters")
	case len(in.Files) > maxFollowUpFiles:
		writeErrCode(w, http.StatusBadRequest, "invalid_files", "at most 100 files")
	default:
		files := make([]string, 0, len(in.Files))
		for _, f := range in.Files {
			f = strings.TrimSpace(f)
			if f == "" || len(f) > maxFollowUpFilePath || hasControl(f) || !utf8.ValidString(f) {
				writeErrCode(w, http.StatusBadRequest, "invalid_files", "each file must be a path of 1 to 1024 bytes")
				return false
			}
			files = append(files, f)
		}
		in.Files = files
		return true
	}
	return false
}

// fillFromBook completes missing follow-up fields from the hub's agent book.
func (s *server) fillFromBook(taskID, aid string, in *followupIn) {
	list, _ := s.deps.Link.Agents(taskID)
	for _, raw := range list {
		var a struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Goal    string `json:"goal"`
			Summary string `json:"summary"`
			Files   []struct {
				Path string `json:"path"`
			} `json:"files"`
		}
		if json.Unmarshal(raw, &a) != nil || a.ID != aid {
			continue
		}
		if in.Name == "" {
			in.Name = clipText(strings.TrimSpace(a.Name), maxAgentName)
		}
		if in.Goal == "" {
			in.Goal = a.Goal
		}
		if in.Summary == "" {
			in.Summary = a.Summary
		}
		if len(in.Files) == 0 {
			for _, f := range a.Files {
				if p := strings.TrimSpace(f.Path); p != "" && len(p) <= maxFollowUpFilePath && !hasControl(p) && len(in.Files) < maxFollowUpFiles {
					in.Files = append(in.Files, p)
				}
			}
		}
		return
	}
}

// emitAgentUserLine shows the user's message in the helper's own log.
func (s *server) emitAgentUserLine(r *http.Request, t contracts.Task, aid, text string) {
	s.deps.Link.Emit(r.Context(), t.UserID, t.ThreadID, wire.KindAgentMessage, map[string]any{
		"task_id": t.ID, "agent_id": aid,
		"line": map[string]any{"role": "user", "text": text, "at": time.Now().UnixMilli()},
	})
}

// handleFollowupAgent lets the user message a helper after it (or its whole
// task) finished: a new run starts on the same chat with the helper's goal,
// summary and files (RunData.FollowUp). While the chat still has a running
// server task, the message steers that task instead.
func (s *server) handleFollowupAgent(w http.ResponseWriter, r *http.Request) {
	aid, ok := agentIDParam(w, r)
	if !ok {
		return
	}
	var in followupIn
	if !decodeJSON(w, r, &in) || !validFollowup(w, &in) {
		return
	}
	if !s.requireLink(w) {
		return
	}
	t, ok := s.ownedTask(w, r)
	if !ok {
		return
	}
	if !s.agentLimits().control.Allow("task:" + t.ID) {
		writeErrCode(w, http.StatusTooManyRequests, "rate_limited", "too many agent controls for this task; wait a minute")
		return
	}
	if t.NodeID == "" || t.NodeID == cloudagent.NodeID || t.ThreadID == "" {
		writeErrCode(w, http.StatusConflict, wire.CodeNotSupported, "this task has no helpers to follow up")
		return
	}
	s.fillFromBook(t.ID, aid, &in)
	name := in.Name
	if name == "" {
		name = "helper"
	}
	userID := userIDFrom(r.Context())
	thread, err := s.deps.Store.GetThread(r.Context(), userID, t.ThreadID)
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "the chat was deleted")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load the chat")
		return
	}
	// One run start at a time on the thread (a mission cycle must not start beside it).
	lctx, unlockThread := s.orch.LockThread(r.Context(), userID, thread.ID)
	defer unlockThread()
	r = r.WithContext(lctx)
	// The user wrote in the chat: a blocked mission there was waiting for that.
	s.orch.ResumeBlocked(r.Context(), userID, thread.ID)

	// The chat is still working: hand the message to the running task.
	_, cur, steered, err := s.orch.Steer(r.Context(), userID, thread.ID, t.NodeID, "About "+name+": "+in.Text)
	if err != nil {
		switch {
		case errors.Is(err, linkhub.ErrOffline):
			writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		case errors.Is(err, linkhub.ErrTimeout):
			writeErrCode(w, http.StatusGatewayTimeout, "node_timeout", "the server did not answer in time")
		default:
			writeErrCode(w, http.StatusBadGateway, "node_error", clipText(err.Error(), 200))
		}
		return
	}
	if steered {
		s.emitAgentUserLine(r, t, aid, in.Text)
		writeJSON(w, http.StatusAccepted, map[string]any{"task_id": cur.ID})
		return
	}

	if !s.deps.Link.IsOnline(t.NodeID) {
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		return
	}
	mode := t.Mode
	if !validModes[mode] {
		mode = "fast"
	}
	nt, err := s.deps.Store.CreateTask(r.Context(), contracts.Task{
		UserID: userID, ID: randomHex(16), ThreadID: thread.ID, NodeID: t.NodeID, Title: taskTitle(orch.FollowUpTitlePrefix + name),
		Status: contracts.TaskQueued, Mode: mode, Model: t.Model, ProjectID: t.ProjectID, ModelSecretID: t.ModelSecretID,
		BotID: s.threadBotID(r.Context(), userID, thread), Origin: contracts.OriginUser,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create task")
		return
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: thread.ID, Role: "user", Content: in.Text, TaskID: nt.ID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorUser}
	if err := s.deps.Store.SaveMessage(r.Context(), userID, msg); err != nil {
		s.failTask(userID, nt, "could not save the message")
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return
	}
	ctx := r.Context()
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindMessage, wire.MessageOf(msg))
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindTaskUpdate, wire.TaskOf(nt))
	s.emitAgentUserLine(r, t, aid, in.Text)

	_, err = s.orch.LaunchWith(ctx, nt, orch.RunOptions{FollowUp: &wire.RunFollowUp{
		AgentID: aid, Name: name, Goal: in.Goal, Summary: in.Summary, Files: in.Files,
	}})
	s.orch.IndexMessageAsync(userID, msg)
	if err != nil {
		if errors.Is(err, linkhub.ErrOffline) {
			writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
			return
		}
		writeErr(w, http.StatusInternalServerError, "could not start the follow-up")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": nt.ID})
}

// scrubAgent hides a model/provider error in one agent object (the hub keeps the
// raw text in its book; the browser gets a calm sentence).
func scrubAgent(raw json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil || !usererr.ScrubErrorField(m) {
		return raw
	}
	if b, err := json.Marshal(m); err == nil {
		return b
	}
	return raw
}

func scrubAgents(list []json.RawMessage) []json.RawMessage {
	out := make([]json.RawMessage, len(list))
	for i, raw := range list {
		out[i] = scrubAgent(raw)
	}
	return out
}
