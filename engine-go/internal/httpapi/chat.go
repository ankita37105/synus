package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/llm/pool"
	"github.com/synus/hub/internal/orch"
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

// failTask marks a task failed, tells the user's clients and releases the
// project lock. Safe to call from any goroutine.
func (s *server) failTask(userID string, t contracts.Task, msg string) {
	s.orch.Fail(userID, t, msg)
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
		// KeepWorking starts (or keeps) a mission with goal = content
		// (docs/autonomy-contract.md 4.2). Missions run on servers only.
		KeepWorking bool `json:"keep_working"`
		// Bypass, when present, saves the chat's Bypass setting before the
		// run starts, so the first message of a new chat already runs with it.
		Bypass *bool `json:"bypass"`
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
	if in.Bypass != nil {
		// thread was loaded for this user above, so the setting is owner-checked.
		if err := s.deps.Store.PutThreadSettings(r.Context(), contracts.ThreadSettings{
			ThreadID: thread.ID, UserID: userID, Bypass: *in.Bypass,
		}); err != nil {
			writeErr(w, http.StatusInternalServerError, "could not save chat settings")
			return
		}
	}
	if thread.Kind == contracts.ThreadKindChannel {
		// A channel: one task per addressed bot (channels.go).
		s.postChannelMessage(w, r, thread, cloudMsg{thread: thread, content: content, mode: mode, secretID: in.ModelSecretID, model: in.Model}, in.NodeID)
		return
	}
	var project *contracts.Project
	if thread.ProjectID != "" {
		p, err := s.deps.Store.GetProject(r.Context(), userID, thread.ProjectID)
		if err != nil && !errors.Is(err, contracts.ErrNotFound) {
			writeErr(w, http.StatusInternalServerError, "could not load project")
			return
		}
		if err == nil {
			project = &p
		}
	}

	cm := cloudMsg{thread: thread, project: project, content: content, mode: mode, secretID: in.ModelSecretID, model: in.Model}
	// A message sent while the thread's cloud run works joins that run (202
	// with the running task) instead of starting a second one.
	if s.cloudInject(w, r, in.NodeID, cm) {
		return
	}
	// From here on a run may start on the thread: hold its lock so a mission
	// cycle cannot start beside this message's run. The context marks it held,
	// so keep_working (StartMission) does not lock again.
	lctx, unlockThread := s.orch.LockThread(r.Context(), userID, thread.ID)
	defer unlockThread()
	r = r.WithContext(lctx)
	if !cloudRequested(in.NodeID, thread) {
		// The user's reply is what a blocked mission waits for: it runs again
		// once this message's run finishes.
		s.orch.ResumeBlocked(lctx, userID, thread.ID)
	}
	// Likewise a message sent while the thread's server task runs steers that
	// task (steer frame) instead of starting a second one.
	if s.steerNodeTask(w, r, in.NodeID, cm, in.KeepWorking) {
		return
	}
	if cloudRequested(in.NodeID, thread) {
		s.cloudPost(w, r, cm, false)
		return
	}

	// Server + model key + model: explicit node, the project's node, the
	// thread's node (quick chats) or the best server ("auto", the default).
	s.ensureAutoSource()
	res, err := s.orch.ResolveServer(r.Context(), orch.ResolveIn{
		UserID: userID, NodeID: in.NodeID, ThreadNodeID: thread.NodeID, ThreadID: thread.ID, Project: project,
		SecretID: in.ModelSecretID, Model: in.Model,
		Text: content, Mode: mode, Images: hasImageAttachment(content),
	})
	if err != nil {
		if s.cloudFallback(w, r, cm, err) {
			return
		}
		var oe *orch.Error
		if errors.As(err, &oe) {
			s.writeResolveErr(w, r, oe)
		} else {
			writeErr(w, http.StatusInternalServerError, "could not choose a server")
		}
		return
	}
	node, sec := res.Node, res.Secret

	projectID := ""
	if res.Project != nil {
		projectID = res.Project.ID
	}
	// A message that starts the mission (keep_working) or is sent while it is
	// active runs as the mission's current cycle: its run gets the mission block
	// and a report key, and its synus-mission done/block report counts.
	missionWasActive := s.orch.MissionActive(r.Context(), userID, thread.ID)
	prompt := ""
	if in.KeepWorking || missionWasActive {
		prompt = orch.MissionTurnPrompt
	}
	task, err := s.deps.Store.CreateTask(r.Context(), contracts.Task{
		UserID: userID, ID: randomHex(16), ThreadID: thread.ID, NodeID: node.ID, Title: taskTitle(content),
		Status: contracts.TaskQueued, Mode: mode, Model: res.Model, ProjectID: projectID, ModelSecretID: sec.ID,
		Prompt: prompt, BotID: s.threadBotID(r.Context(), userID, thread), Origin: contracts.OriginUser,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not create task")
		return
	}
	msg := contracts.Message{ID: randomHex(16), ThreadID: thread.ID, Role: "user", Content: content, TaskID: task.ID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorUser}
	if err := s.deps.Store.SaveMessage(r.Context(), userID, msg); err != nil {
		s.failTask(userID, task, "could not save the message")
		writeErr(w, http.StatusInternalServerError, "could not save message")
		return
	}

	ctx := r.Context()
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindMessage, wire.MessageOf(msg))
	s.deps.Link.Emit(ctx, userID, thread.ID, wire.KindTaskUpdate, wire.TaskOf(task))

	// keep_working: start the mission BEFORE the run is built, so this task's
	// run is the mission's first cycle (the queued task keeps the thread busy,
	// so no separate cycle starts beside it; its finish schedules the next).
	var mission *contracts.Mission
	if in.KeepWorking {
		if m, ok := s.keepWorking(r, thread.ID, node.ID, content, in.Model); ok {
			mission = &m
		}
	}

	// The run's memory context is built from what was indexed BEFORE this
	// message; the message itself is indexed right after the run is assembled.
	cur, err := s.orch.LaunchWith(ctx, task, orch.RunOptions{Models: res.Roster})
	s.orch.IndexMessageAsync(userID, msg)
	if err != nil && mission != nil && !missionWasActive {
		// The message never ran: do not leave a mission this request started looping.
		if _, perr := s.orch.SetMission(ctx, userID, thread.ID, orch.MissionUpdate{State: contracts.MissionPaused}); perr != nil {
			log.Printf("httpapi: pause mission on thread %s: %v", thread.ID, perr)
		}
	}
	if err != nil {
		if errors.Is(err, linkhub.ErrOffline) {
			s.writeResolveErr(w, r, &orch.Error{Status: http.StatusConflict, Code: "node_offline", Message: "the server is offline",
				NoServer: &wire.NoServerReady{NodeID: node.ID, NodeName: node.Name, Reason: wire.ReasonOffline}})
			return
		}
		log.Printf("httpapi: start task on %s: %v", node.ID, err)
		writeErr(w, http.StatusInternalServerError, "could not start the task")
		return
	}
	out := map[string]any{"message": wire.MessageOf(msg)}
	wt := wire.TaskOf(cur)
	wt.Auto = res.Auto
	out["task"] = wt
	if mission != nil {
		if m, err := s.orch.Mission(ctx, userID, thread.ID); err == nil && m != nil {
			mission = m // the run may have changed it meanwhile
		}
		out["mission"] = *mission
	}
	writeJSON(w, http.StatusAccepted, out)
}

// keepWorking starts (or keeps) the thread's mission for a message sent with
// keep_working. A failure never fails the message itself.
func (s *server) keepWorking(r *http.Request, threadID, nodeID, goal, model string) (contracts.Mission, bool) {
	m, err := s.orch.StartMissionModel(r.Context(), userIDFrom(r.Context()), threadID, nodeID, goal, model)
	if err != nil {
		log.Printf("httpapi: keep working on thread %s: %v", threadID, err)
		return contracts.Mission{}, false
	}
	return m, true
}

// autoSourceSet remembers the orchestrators that got this server's model
// listing as their Auto source.
var autoSourceSet sync.Map // *orch.Orch -> struct{}

// ensureAutoSource gives the orchestrator the hub-stored model listing (the
// same as GET /api/models) for the Auto model on server runs.
func (s *server) ensureAutoSource() {
	if s.orch == nil || s.deps.HubKeys == nil {
		return
	}
	if _, loaded := autoSourceSet.LoadOrStore(s.orch, struct{}{}); loaded {
		return
	}
	// Auto puts models the proxy is skipping (rate limited, quota used up) last.
	s.orch.SetAutoCooling(func(secretID, model string) bool {
		return s.poolHealth().Cooling(pool.Deployment{SecretID: secretID, Model: model})
	})
	// An automatic recovery needs the same standing as a new run: not suspended, within the daily budget.
	s.orch.RecoverAllowed = s.recoveryAllowed
	s.orch.SetAutoSource(func(ctx context.Context, userID string) ([]llm.Candidate, error) {
		entries, err := s.listModels(ctx, userID, true)
		if err != nil {
			return nil, err
		}
		cands := make([]llm.Candidate, 0, len(entries))
		for _, e := range entries {
			cands = append(cands, llm.NewCandidate(e.SecretID, e.Provider, e.Model))
		}
		return cands, nil
	})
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
	// Helpers the user cleared from the agents tree stay in the chat history only.
	gone, err := s.dismissedTaskSet(r, userIDFrom(r.Context()))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "could not load tasks")
		return
	}
	all := r.URL.Query().Get("include_dismissed") != ""
	out := make([]wire.Task, 0, len(ts))
	for _, t := range ts {
		if gone[t.ID] && !all {
			continue
		}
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
	if s.stopCloud(w, r) {
		return
	}
	// The user pressed stop: that also pauses the chat's mission. (A run that
	// ends "stopped" without this, e.g. an agent restart, is retried instead.)
	if s.orch != nil {
		if t, err := s.deps.Store.GetTask(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err == nil {
			s.orch.UserStopped(r.Context(), userIDFrom(r.Context()), t)
		}
	}
	// A project task still waiting for the project lock was never sent to its
	// server: stop it here.
	if s.deps.Link != nil {
		if q, err := s.deps.Store.GetTask(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err == nil &&
			q.Status == contracts.TaskQueued && q.ProjectID != "" {
			if _, err := s.orch.StopQueued(r.Context(), q.UserID, q); err != nil {
				writeErrCode(w, http.StatusConflict, "task_finished", "the task already finished")
				return
			}
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	// The task's server is offline: nothing can run or answer there, so close the
	// task here and release its project lock instead of failing.
	if s.requireLink(w) {
		if ot, err := s.deps.Store.GetTask(r.Context(), userIDFrom(r.Context()), r.PathValue("id")); err == nil &&
			!contracts.TaskTerminal(ot.Status) && !s.deps.Link.IsOnline(ot.NodeID) {
			s.stopLocally(r, ot)
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	t, ok := s.liveTask(w, r)
	if !ok {
		return
	}
	ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameStop, wire.StopData{TaskID: t.ID}, ackWait)
	if err == nil && !ack.OK && strings.Contains(ack.Error, "not running") {
		// The node lost the run (e.g. it restarted): close the task here.
		s.stopLocally(r, t)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if !relayAck(w, ack, err) {
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// stopLocally marks a task stopped on the hub (no server involved) and runs the
// consequences of a final state, which releases its project lock.
func (s *server) stopLocally(r *http.Request, t contracts.Task) {
	stopped := contracts.TaskStopped
	now := time.Now().UTC()
	if nt, err := s.deps.Store.UpdateTask(r.Context(), t.UserID, t.ID, contracts.TaskPatch{Status: &stopped, FinishedAt: &now}); err == nil {
		s.deps.Link.Emit(r.Context(), t.UserID, nt.ThreadID, wire.KindTaskUpdate, wire.TaskOf(nt))
		s.orch.Finished(nt)
	}
}

var approvalIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func (s *server) handleRespondTask(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ApprovalID string `json:"approval_id"`
		Decision   string `json:"decision"`
		Choice     string `json:"choice"`
		Text       string `json:"text"`
	}
	if !decodeJSON(w, r, &in) {
		return
	}
	if !approvalIDPattern.MatchString(in.ApprovalID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_approval_id", "approval_id is required")
		return
	}
	// choice (once | session | always | deny) refines an approval; it implies the
	// decision when that is left out. decision "answer" answers a clarify question.
	switch in.Choice {
	case "":
	case wire.ChoiceOnce, wire.ChoiceSession, wire.ChoiceAlways, wire.ChoiceDeny:
		if in.Decision == "" {
			in.Decision = "approve"
			if in.Choice == wire.ChoiceDeny {
				in.Decision = "deny"
			}
		}
	default:
		writeErrCode(w, http.StatusBadRequest, "invalid_choice", "choice must be once, session, always or deny")
		return
	}
	if in.Decision != "approve" && in.Decision != "deny" && in.Decision != wire.DecisionAnswer {
		writeErrCode(w, http.StatusBadRequest, "invalid_decision", "decision must be approve, deny or answer")
		return
	}
	if (in.Choice == wire.ChoiceDeny) != (in.Decision == "deny") && in.Choice != "" {
		writeErrCode(w, http.StatusBadRequest, "invalid_choice", "choice and decision disagree")
		return
	}
	if utf8.RuneCountInString(in.Text) > 2000 {
		writeErrCode(w, http.StatusBadRequest, "invalid_text", "text is too long")
		return
	}
	// Approvals raised by a server's connector tool call (hub MCP endpoint) are
	// answered here, not by the node.
	if s.resolveMCPApproval(userIDFrom(r.Context()), r.PathValue("id"), in.ApprovalID, in.Decision) {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	t, ok := s.liveTask(w, r)
	if !ok {
		return
	}
	// Root actions are answered once or denied, never "for the session" or "always".
	if in.Decision == "approve" && (in.Choice == wire.ChoiceSession || in.Choice == wire.ChoiceAlways) && s.deps.Link.IsPrivilegedApproval(t.ID, in.ApprovalID) {
		writeErrCode(w, http.StatusBadRequest, "invalid_choice", "a root action can only be approved once or denied")
		return
	}
	ack, err := s.deps.Link.Request(r.Context(), t.NodeID, wire.FrameRespond,
		wire.RespondData{TaskID: t.ID, ApprovalID: in.ApprovalID, Decision: in.Decision, Choice: in.Choice, Text: in.Text}, ackWait)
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

// cloudAvailable reports whether the user could run a message in Synus cloud
// right now: the hub has the built-in agent and the user a hub-stored key.
func (s *server) cloudAvailable(ctx context.Context, userID string) bool {
	if s.cloud == nil || s.deps.HubKeys == nil {
		return false
	}
	_, ok, err := s.deps.HubKeys.Default(ctx, userID)
	return err == nil && ok
}

// writeResolveErr answers a failed server selection. A server that cannot take
// the run (offline, installing, updating, agent down, no model key through the
// hub proxy) is 409 no_server_ready with node_id, node_name, reason and
// cloud_available: the hub never falls back to the cloud silently. The panel
// then offers "Run in Synus cloud this time" (the same message again with
// node_id "cloud"; the thread keeps its server) or "Wait".
func (s *server) writeResolveErr(w http.ResponseWriter, r *http.Request, oe *orch.Error) {
	if oe.NoServer != nil {
		d := *oe.NoServer
		d.CloudAvailable = s.cloudAvailable(r.Context(), userIDFrom(r.Context()))
		writeNoServerReady(w, oe.Message, d)
		return
	}
	writeErrCode(w, oe.Status, oe.Code, oe.Message)
}

// steerNodeTask sends a message written while the thread's server task runs to
// that task as a steer frame. It reports whether it answered the request
// (202 {message, task}); false means start a normal task.
func (s *server) steerNodeTask(w http.ResponseWriter, r *http.Request, nodeID string, m cloudMsg, keepWorking bool) bool {
	if strings.TrimSpace(nodeID) == cloudagent.NodeID {
		return false
	}
	msg, task, ok, err := s.orch.Steer(r.Context(), userIDFrom(r.Context()), m.thread.ID, nodeID, m.content)
	if err != nil {
		switch {
		case errors.Is(err, linkhub.ErrOffline):
			writeErrCode(w, http.StatusConflict, "node_offline", "the server is offline")
		case errors.Is(err, linkhub.ErrTimeout):
			writeErrCode(w, http.StatusGatewayTimeout, "node_timeout", "the server did not answer in time")
		default:
			writeErrCode(w, http.StatusBadGateway, "node_error", clipText(err.Error(), 200))
		}
		return true
	}
	if !ok {
		return false
	}
	out := map[string]any{"message": wire.MessageOf(msg), "task": wire.TaskOf(task)}
	if keepWorking {
		if ms, ok := s.keepWorking(r, m.thread.ID, task.NodeID, m.content, m.model); ok {
			out["mission"] = ms
		}
	}
	writeJSON(w, http.StatusAccepted, out)
	return true
}
