package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

const (
	maxMessageChars = 32000
	maxHistory      = 100
	maxTaskTitle    = 80
	ackWait         = 10 * time.Second
)

var validModes = map[string]bool{"fast": true, "deep": true, "team": true}

func taskTitle(content string) string {
	t := strings.Join(strings.Fields(content), " ")
	if r := []rune(t); len(r) > maxTaskTitle {
		t = string(r[:maxTaskTitle-1]) + "…"
	}
	return t
}

// failTask marks a task failed and tells the user's clients. Safe to call from
// any goroutine.
func (s *server) failTask(userID string, t contracts.Task, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	failed := contracts.TaskFailed
	now := time.Now().UTC()
	msg = clipText(msg, 500)
	nt, err := s.deps.Store.UpdateTask(ctx, userID, t.ID, contracts.TaskPatch{Status: &failed, Error: &msg, FinishedAt: &now})
	if err != nil {
		return // already terminal (e.g. the node reported its own failure)
	}
	s.deps.Link.Emit(ctx, userID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
}

// ---- POST /api/threads/{id}/messages ----

func (s *server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	if !s.requireLink(w) {
		return
	}
	userID := userIDFrom(r.Context())
	var in struct {
		Content       string `json:"content"`
		NodeID        string `json:"node_id"`
		ModelSecretID string `json:"model_secret_id"`
		Model         string `json:"model"`
		Mode          string `json:"mode"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Content)
	if content == "" || utf8.RuneCountInString(content) > maxMessageChars {
		writeErrCode(w, http.StatusBadRequest, "invalid_content", "content must be 1-32000 characters")
		return
	}
	mode := in.Mode
	if mode == "" {
		mode = "fast"
	}
	if !validModes[mode] {
		writeErrCode(w, http.StatusBadRequest, "invalid_mode", "mode must be fast, deep or team")
		return
	}
	if len(in.Model) > 200 {
		writeErrCode(w, http.StatusBadRequest, "invalid_model", "model is too long")
		return
	}
	thread, err := s.deps.Store.GetThread(r.Context(), userID, r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "not_found", "thread not found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load thread")
		return
	}
	// The composer's server picker wins over the thread's default server.
	nodeID := strings.TrimSpace(in.NodeID)
	if nodeID == "" {
		nodeID = thread.NodeID
	}
	if nodeID == "" {
		writeErrCode(w, http.StatusBadRequest, "node_required", "choose a server for this chat")
		return
	}
	node, ok := s.getOwnedNode(w, r, nodeID)
	if !ok {
		return
	}
	if node.PubKey == "" {
		writeErrCode(w, http.StatusConflict, "node_not_ready", "this server has not finished installing")
		return
	}
	if !s.deps.Link.IsOnline(node.ID) {
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		return
	}

	// Model: explicit secret (must be acked on this node) or the node's first.
	var sec contracts.Secret
	if in.ModelSecretID != "" {
		sec, err = s.deps.Store.GetSecret(r.Context(), userID, in.ModelSecretID)
		if errors.Is(err, contracts.ErrNotFound) || (err == nil && sec.Kind != "model") {
			writeErrCode(w, http.StatusNotFound, "secret_not_found", "no such model key")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load model key")
			return
		}
		on, err := s.deps.Store.ModelSecretOnNode(r.Context(), userID, sec.ID, node.ID)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not check model key")
			return
		}
		if !on {
			writeErrCode(w, http.StatusBadRequest, "model_not_on_node", "that model key is not installed on this server")
			return
		}
	} else {
		sec, err = s.deps.Store.FirstModelSecretOnNode(r.Context(), userID, node.ID)
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusBadRequest, "no_model", "add a model key to this server first")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load model key")
			return
		}
	}
	// meta is display-only; only the default model NAME is taken from it.
	var meta struct {
		DefaultModel string `json:"default_model"`
	}
	_ = json.Unmarshal(sec.Meta, &meta)
	model := strings.TrimSpace(in.Model)
	if model == "" {
		model = meta.DefaultModel
	}
	if model == "" {
		writeErrCode(w, http.StatusBadRequest, "model_required", "choose a model")
		return
	}

	history, err := s.deps.Store.ListMessages(r.Context(), userID, thread.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load messages")
		return
	}

	task, err := s.deps.Store.CreateTask(r.Context(), contracts.Task{
		UserID: userID, ID: randomHex(16), ThreadID: thread.ID, NodeID: node.ID, Title: taskTitle(content),
		Status: contracts.TaskQueued, Mode: mode, Model: model,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create task")
		return
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: thread.ID, Role: "user", Content: content, TaskID: task.ID, CreatedAt: time.Now().UTC()}
	if err := s.deps.Store.SaveMessage(r.Context(), userID, msg); err != nil {
		s.failTask(userID, task, "could not save the message")
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return
	}

	run := wire.RunData{
		TaskID: task.ID, ThreadID: thread.ID, Mode: mode,
		Model: wire.ModelSel{SecretID: sec.ID, Model: model},
	}
	if len(history) > maxHistory-1 {
		history = history[len(history)-(maxHistory-1):]
	}
	for _, m := range history {
		if m.Role == "user" || m.Role == "assistant" || m.Role == "system" {
			run.Messages = append(run.Messages, wire.ChatMessage{Role: m.Role, Content: m.Content})
		}
	}
	run.Messages = append(run.Messages, wire.ChatMessage{Role: "user", Content: content})

	ctx := r.Context()
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindMessage, wire.MessageOf(msg))
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindTaskUpdate, wire.TaskOf(task))

	taskCopy := task
	err = s.deps.Link.RequestAsync(node.ID, wire.FrameRun, run, 2*time.Minute, func(ack linkhub.Ack, err error) {
		switch {
		case err != nil && errors.Is(err, linkhub.ErrTimeout):
			// The node may still be starting the run; its own task_update decides.
		case err != nil:
			s.failTask(userID, taskCopy, "the server disconnected before starting the task")
		case !ack.OK:
			s.failTask(userID, taskCopy, "the server could not start the task: "+ack.Error)
		}
	})
	if err != nil {
		log.Printf("httpapi: send run to %s: %v", node.ID, err)
		s.failTask(userID, task, "the server went offline")
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"message": wire.MessageOf(msg), "task": wire.TaskOf(task)})
}

// ---- tasks ----

func (s *server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	switch status {
	case "", contracts.TaskQueued, contracts.TaskRunning, contracts.TaskWaiting,
		contracts.TaskDone, contracts.TaskFailed, contracts.TaskStopped:
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_status", "unknown status filter")
		return
	}
	ts, err := s.deps.Store.ListTasks(r.Context(), userIDFrom(r.Context()), status)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load tasks")
		return
	}
	out := make([]wire.Task, 0, len(ts))
	for _, t := range ts {
		out = append(out, wire.TaskOf(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

// liveTask loads the user's non-finished task and checks its node is online.
func (s *server) liveTask(w http.ResponseWriter, r *http.Request) (contracts.Task, bool) {
	if !s.requireLink(w) {
		return contracts.Task{}, false
	}
	t, err := s.deps.Store.GetTask(r.Context(), userIDFrom(r.Context()), r.PathValue("id"))
	if errors.Is(err, contracts.ErrNotFound) {
		writeErrCode(w, http.StatusNotFound, "task_not_found", "no such task")
		return contracts.Task{}, false
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load task")
		return contracts.Task{}, false
	}
	if contracts.TaskTerminal(t.Status) {
		writeErrCode(w, http.StatusConflict, "task_finished", "the task already finished")
		return contracts.Task{}, false
	}
	if !s.deps.Link.IsOnline(t.NodeID) {
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		return contracts.Task{}, false
	}
	return t, true
}

// relayAck turns a node ack/err into an HTTP error; it reports whether the node said ok.
func relayAck(w http.ResponseWriter, ack linkhub.Ack, err error) bool {
	switch {
	case errors.Is(err, linkhub.ErrOffline):
		writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
	case errors.Is(err, linkhub.ErrTimeout):
		writeErrCode(w, http.StatusGatewayTimeout, "node_timeout", "the server did not answer in time")
	case err != nil:
		writeErrCode(w, http.StatusBadGateway, "node_error", "could not reach the server")
	case !ack.OK:
		writeErrCode(w, http.StatusBadGateway, "node_error", clipText(ack.Error, 200))
	default:
		return true
	}
	return false
}

func (s *server) handleStopTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.liveTask(w, r)
	if !ok {
		return
	}
	ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameStop, wire.StopData{TaskID: t.ID}, ackWait)
	if err == nil && !ack.OK && strings.Contains(ack.Error, "not running") {
		// The node lost the run (e.g. it restarted): close the task here.
		stopped := contracts.TaskStopped
		now := time.Now().UTC()
		if nt, uerr := s.deps.Store.UpdateTask(r.Context(), t.UserID, t.ID, contracts.TaskPatch{Status: &stopped, FinishedAt: &now}); uerr == nil {
			s.deps.Link.Emit(r.Context(), t.UserID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
		}
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !relayAck(w, ack, err) {
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

var approvalIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func (s *server) handleRespondTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Text       string `json:"text"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !approvalIDPattern.MatchString(in.ApprovalID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_approval_id", "approval_id is required")
		return
	}
	if in.Decision != "approve" && in.Decision != "deny" {
		writeErrCode(w, http.StatusBadRequest, "invalid_decision", "decision must be approve or deny")
		return
	}
	if utf8.RuneCountInString(in.Text) > 2000 {
		writeErrCode(w, http.StatusBadRequest, "invalid_text", "text is too long")
		return
	}
	t, ok := s.liveTask(w, r)
	if !ok {
		return
	}
	ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameRespond,
		wire.RespondData{TaskID: t.ID, ApprovalID: in.ApprovalID, Decision: in.Decision, Text: in.Text}, ackWait)
	if !relayAck(w, ack, err) {
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ---- schedules ----

func (s *server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	list, err := s.deps.Store.ListSchedules(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load schedules")
		return
	}
	out := make([]wire.Schedule, 0, len(list))
	for _, sc := range list {
		out = append(out, wire.ScheduleOf(sc))
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": out})
}

func (s *server) handleSetSchedule(enabled bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requireLink(w) {
			return
		}
		userID := userIDFrom(r.Context())
		sc, err := s.deps.Store.GetSchedule(r.Context(), userID, r.PathValue("id"))
		if errors.Is(err, contracts.ErrNotFound) {
			writeErrCode(w, http.StatusNotFound, "schedule_not_found", "no such schedule")
			return
		}
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "could not load schedule")
			return
		}
		if !s.deps.Link.IsOnline(sc.NodeID) {
			writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
			return
		}
		ack, err := s.deps.Link.Request(r.Context(), sc.NodeID, wire.FrameScheduleSet,
			wire.ScheduleSetData{ScheduleID: sc.ID, Enabled: enabled}, ackWait)
		if !relayAck(w, ack, err) {
			return
		}
		if err := s.deps.Store.SetScheduleEnabled(r.Context(), userID, sc.ID, enabled); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not update schedule")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// ---- rules ----

const (
	maxRules      = 100
	maxRuleAction = 500
)

var (
	ruleModes     = map[string]bool{"auto": true, "when_told": true, "ask": true, "hand_off": true}
	ruleIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func rulesView(rs []contracts.Rule) []wire.Rule {
	out := make([]wire.Rule, 0, len(rs))
	for _, r := range rs {
		out = append(out, wire.Rule{ID: r.ID, Action: r.Action, Mode: r.Mode})
	}
	return out
}

func (s *server) handleGetRules(w http.ResponseWriter, r *http.Request) {
	rs, err := s.deps.Store.GetRules(r.Context(), userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load rules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rulesView(rs)})
}

func (s *server) handlePutRules(w http.ResponseWriter, r *http.Request) {
	userID := userIDFrom(r.Context())
	var in struct {
		Rules []wire.Rule `json:"rules"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if len(in.Rules) > maxRules {
		writeErrCode(w, http.StatusBadRequest, "too_many_rules", "at most 100 rules")
		return
	}
	seen := map[string]bool{}
	rules := make([]contracts.Rule, 0, len(in.Rules))
	for _, x := range in.Rules {
		action := strings.TrimSpace(x.Action)
		if action == "" || utf8.RuneCountInString(action) > maxRuleAction {
			writeErrCode(w, http.StatusBadRequest, "invalid_rule", "each rule needs an action of 1-500 characters")
			return
		}
		if !ruleModes[x.Mode] {
			writeErrCode(w, http.StatusBadRequest, "invalid_rule", "mode must be auto, when_told, ask or hand_off")
			return
		}
		id := x.ID
		if id == "" {
			id = "r_" + randomHex(6)
		}
		if !ruleIDPattern.MatchString(id) || seen[id] {
			writeErrCode(w, http.StatusBadRequest, "invalid_rule", "rule ids must be unique and URL-safe")
			return
		}
		seen[id] = true
		rules = append(rules, contracts.Rule{ID: id, Action: action, Mode: x.Mode})
	}
	if err := s.deps.Store.SaveRules(r.Context(), userID, rules); err != nil {
		writeErr(w, http.StatusInternalServerError, "could not save rules")
		return
	}
	if s.deps.Link != nil {
		s.deps.Link.PushConfig(r.Context(), userID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rulesView(rules)})
}
