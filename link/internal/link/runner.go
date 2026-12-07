package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/vault"
)

type taskState struct {
	taskID, threadID, mode, model string
	runID                         string
	messageID                     string
	// sessionKey is the agent session key when it is not the thread id (channel runs, thread~bot;
	// cyclesession.go runSessionKey). "" = the thread id.
	sessionKey string

	mu        sync.Mutex
	approvals map[string]pendingControl // approval_id / clarify_id -> what the agent is waiting for
	stepTitle map[string]string
	stepsDone int
	commands  int // terminal tool calls that finished (the plain summary when a reply has no text)
	sawDelta  bool
	scrub     echoScrubber    // strips tool results a model echoed into its reply from the delta stream
	text      strings.Builder // streamed text (bounded); the final-message fallback and summary source
	stopping  bool
	lastSeq   int // last agent stream seq handled (set to -1 for a fresh run)
	// workDir is the run's project directory ("" without a project): relative paths a helper
	// writes resolve against it when its files are uploaded (agentfiles.go).
	workDir string
	// reportKey is the synus-mission --task value of a mission cycle (task id + nonce, mission.go);
	// "" for other runs, which never read a mission report.
	reportKey string
	// routineKey is the synus-routine --task value of a routine run (routine.go); "" otherwise.
	routineKey string
	// bypass: the run frame asked for Bypass permissions (approvals "bypass"). grantPath is the
	// grant file a start call holds right now (bypassgrant.go; "" otherwise, guarded by mu).
	bypass    bool
	grantPath string

	cancel func() // stops the task's helpers (outbox watcher) when it ends

	// Drain and resume across an update (drain.go). resuming: parked until the update is over (the hub
	// task stays running); drain: stop at the next step boundary and park (guarded by mu).
	resuming      atomic.Bool
	drain         bool
	drainStopped  bool
	drainReason   string
	resumeStarted bool
	attempt       int               // resume starts so far (idempotency key of the next one)
	baseReq       hermes.RunRequest // instructions, provider, model options of the first run (no input)
}

// pendingControl is an approval.request or clarify.request the user has not answered yet.
type pendingControl struct {
	reqID      string   // the agent's prompt_id ("" for an agent that sent none)
	generation int      // execution_generation from the event, -1 when absent
	choices    []string // approval choices the agent offered (nil = not stated)
	clarify    bool
	form       string    // clarify: "vault_login" for a login card ("" = a plain question)
	agentID    string    // raised inside this subagent ("" = the main agent)
	at         time.Time // when it was raised (oldest-first for a steer answer)
}

var providerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.-]{0,79}$`)

var modeInstructions = map[string]string{
	"fast": "Be quick and concise. Avoid unnecessary exploration.",
	"deep": "Work carefully and thoroughly: plan first, verify your results, and double-check before answering.",
	"team": "Split the work into independent parts and delegate them to subagents in parallel, then merge their results.",
}

func buildRunRequest(d RunData) (hermes.RunRequest, error) {
	return buildRunRequestOpts(d, false)
}

// buildRunRequestOpts builds the agent request. With sessionExists (the agent already has this
// thread's conversation, keyed by X-Hermes-Session-Key) only the new input is sent.
func buildRunRequestOpts(d RunData, sessionExists bool) (hermes.RunRequest, error) {
	msgs := d.Messages
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			last = i
			break
		}
	}
	if last < 0 {
		last = len(msgs) - 1
	}
	if last < 0 || strings.TrimSpace(msgs[last].Content) == "" {
		return hermes.RunRequest{}, errors.New("run has no user message")
	}
	rr := hermes.RunRequest{Input: msgs[last].Content, Instructions: modeInstructions[d.Mode], Model: d.Model.Model,
		SessionKey: runSessionKey(d), IdempotencyKey: d.TaskID}
	for _, m := range msgs[:last] {
		if sessionExists {
			break
		}
		if m.Content == "" || (m.Role != "user" && m.Role != "assistant" && m.Role != "system") {
			continue
		}
		rr.ConversationHistory = append(rr.ConversationHistory, hermes.Message{Role: m.Role, Content: m.Content})
	}
	switch {
	case d.Model.SecretID != "":
		if !envelope.ValidID(d.Model.SecretID) {
			return hermes.RunRequest{}, errors.New("invalid model secret_id")
		}
		rr.Provider = vault.ProviderRef(d.Model.SecretID)
	case d.Model.Provider != "":
		// Only a provider name already configured on the node; base_url from the hub is never used.
		if !providerRe.MatchString(d.Model.Provider) {
			return hermes.RunRequest{}, errors.New("invalid model provider")
		}
		rr.Provider = d.Model.Provider
	}
	return rr, nil
}

func (h *Handler) handleRun(f Frame) {
	var d RunData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid run payload"), nil)
		return
	}
	if d.LiveOutput {
		h.liveOutput.Store(true) // liveout.go: this hub takes live command output
	}
	rr, err := h.runs().buildRunRequestFor(d) // fresh session for a scheduled mission cycle (cyclesession.go)
	if err == nil {
		err = h.ensureHubProvider(d) // hub-stored key: route through the hub LLM proxy (hubllm.go)
	}
	if err == nil && h.taskProvider(d) != "" {
		err = h.ensureTaskProvider(d) // per-task scoped token (hubllm.go)
		rr.Provider = vault.ProviderRef(taskProviderID(d.TaskID))
	}
	if err == nil {
		rr.ConnectorRunToken = connectorRunToken(d) // hub attributes connector calls to this task
		rr.ModelOptions = withModeOptions(d.Mode, h.poolFallbackOptions(d)) // this run's own fallback chain (sealed pool members) + Deep reasoning effort
	}
	if err == nil && d.Mission != nil {
		d.reportKey = newMissionReportKey(d.TaskID) // mission.go: only this run knows it
	}
	if err == nil && d.Routine != nil {
		d.routineKey = routineReportKey(d) // routine.go
	}
	if err == nil {
		rr.Input = rulesNote(h.RulesFile) + rr.Input
		// Auto roster: each helper model gets a provider route before the agent sees the list.
		rr.Instructions = runInstructionsAt(d, h.NodeID, h.rosterProviders(d, rr.Provider), h.Home)
		// Bypass is applied per start call with a fresh grant (bypassgrant.go startAgentRun).
	}
	if err != nil {
		h.ack(f, err, nil)
		h.sendOrQueue(TypeEvent, h.taskEvent(&taskState{taskID: d.TaskID, threadID: d.ThreadID}, "failed", err.Error()))
		return
	}
	t := &taskState{
		taskID: d.TaskID, threadID: d.ThreadID, sessionKey: ownSessionKey(rr.SessionKey, d.ThreadID), mode: d.Mode, model: d.Model.Model,
		messageID: "m_" + d.TaskID,
		approvals: map[string]pendingControl{}, stepTitle: map[string]string{}, lastSeq: -1,
		workDir: projectWorkDir(d, h.Home), reportKey: d.reportKey, routineKey: d.routineKey, bypass: bypassOn(d),
	}
	t.baseReq = rr
	t.baseReq.Input, t.baseReq.ConversationHistory = "", nil
	h.ensureProjectDir(d.Context)
	h.mu.Lock()
	if h.tasks == nil {
		h.tasks = map[string]*taskState{}
	}
	if _, dup := h.tasks[d.TaskID]; dup {
		h.mu.Unlock()
		h.ack(f, errors.New("task is already running"), nil)
		return
	}
	h.tasks[d.TaskID] = t
	h.mu.Unlock()

	// Attachments land in the project dir before the run starts. A failed download never
	// aborts the run: the files that arrived are listed and the agent is told what is missing.
	if len(d.Attachments) > 0 {
		actx, acancel := context.WithTimeout(h.base(), 5*time.Minute)
		paths, aerr := h.prepareAttachments(actx, d, attachmentDir(d, h.Home))
		acancel()
		if len(paths) > 0 {
			rr.Input += "\n\nAttached files (saved on this server):\n- " + strings.Join(paths, "\n- ")
		}
		if aerr != nil {
			h.Log.Warn("some attachments failed", "task_id", d.TaskID, "error", aerr)
			rr.Input += "\n\n(Some attached files could not be downloaded to this server: " + truncate(aerr.Error(), 500) + ". Tell the user which ones are missing.)"
		}
	}

	// An agent at capacity queues the run here instead of failing it (runqueue.go).
	runID, acked, stopped, err := h.startRun(f, t, rr)
	if stopped {
		h.Log.Info("queued run stopped before it started", "task_id", d.TaskID)
		h.sendOrQueue(TypeEvent, h.taskEvent(t, "stopped", ""))
		h.dropTask(d.TaskID)
		h.maybeRestartAgent()
		return
	}
	if err != nil {
		h.dropTask(d.TaskID)
		defer h.maybeRestartAgent()
		msg := "could not start the run on the agent: " + err.Error()
		h.Log.Warn("run start failed", "task_id", d.TaskID, "error", err)
		if !acked {
			h.ack(f, errors.New(msg), nil)
		}
		h.sendOrQueue(TypeEvent, h.taskEvent(t, "failed", msg))
		return
	}
	t.mu.Lock()
	t.runID = runID
	stopEarly := t.stopping
	t.mu.Unlock()
	h.runs().noteRunSession(d, rr)
	h.runs().putTask(&savedTask{TaskID: d.TaskID, ThreadID: d.ThreadID, SessionKey: t.sessionKey, RunID: runID, LastSeq: -1,
		Mode: d.Mode, Model: d.Model.Model, MessageID: t.messageID, StartedAt: time.Now().Unix(),
		WorkDir: t.workDir, ReportKey: t.reportKey, RoutineKey: t.routineKey, Bypass: t.bypass})
	h.startTaskAux(t)
	h.Log.Info("run started", "task_id", d.TaskID, "run_id", runID, "mode", d.Mode, "was_queued", acked)
	if !acked {
		h.ack(f, nil, map[string]any{"run_id": runID})
	}
	if stopEarly {
		// A stop arrived while the run was being admitted; apply it now.
		sctx, scancel := context.WithTimeout(h.base(), 15*time.Second)
		_ = h.Agent.Stop(sctx, runID)
		scancel()
	}
	h.send(TypeEvent, h.taskEvent(t, "running", ""))
	h.streamRun(t)
}

func (h *Handler) dropTask(id string) {
	defer h.kickRunQueue() // a slot may be free now: start the next waiting run (runqueue.go)
	defer h.dropTaskProvider(id)
	h.mu.Lock()
	t := h.tasks[id]
	delete(h.tasks, id)
	h.mu.Unlock()
	if t != nil {
		forgetAgents(t)     // agents.go
		forgetLiveOutput(t) // liveout.go
		t.mu.Lock()
		cancel := t.cancel
		t.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	h.runs().removeTask(id)
}

// startTaskAux starts the helpers that live as long as the task (the outbox watcher).
func (h *Handler) startTaskAux(t *taskState) {
	ctx, cancel := context.WithCancel(h.base())
	t.mu.Lock()
	t.cancel = cancel
	t.mu.Unlock()
	go h.watchOutbox(ctx, t.taskID)
}

// InboxEnv names a directory shared with the agent (installer: /var/lib/synus-inbox, setgid group synus)
// where attachments land when the link cannot write the agent's home. Unset: the project directory when
// the run has one, else <agent home's parent>/synus/inbox/<task> (same root as the outbox).
const InboxEnv = "SYNUS_INBOX"

// attachmentDir is where a run's attachments are downloaded. agentHome is the agent's home (h.Home).
func attachmentDir(d RunData, agentHome string) string {
	if root := strings.TrimSpace(os.Getenv(InboxEnv)); root != "" {
		return filepath.Join(root, d.TaskID)
	}
	root := os.Getenv(ProjectsDirEnv)
	home, _ := os.UserHomeDir()
	if agentHome != "" {
		home = filepath.Dir(filepath.Clean(agentHome))
	}
	if d.Context != nil && d.Context.Project != nil && slugRe.MatchString(d.Context.Project.Slug) {
		if root == "" {
			root = filepath.Join(home, "synus", "projects")
		}
		return filepath.Join(root, d.Context.Project.Slug)
	}
	return filepath.Join(home, "synus", "inbox", d.TaskID)
}

// projectWorkDir is the run's project directory, or "" when the run has no (valid) project.
func projectWorkDir(d RunData, agentHome string) string {
	if d.Context == nil || d.Context.Project == nil || !slugRe.MatchString(d.Context.Project.Slug) {
		return ""
	}
	root := strings.TrimSpace(os.Getenv(ProjectsDirEnv))
	if root == "" {
		home, _ := os.UserHomeDir()
		if agentHome != "" {
			home = filepath.Dir(filepath.Clean(agentHome))
		}
		root = filepath.Join(home, "synus", "projects")
	}
	return filepath.Join(root, d.Context.Project.Slug)
}

func asAPIError(err error, target **hermes.APIError) bool { return errors.As(err, target) }

func (h *Handler) getTask(id string) *taskState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.tasks[id]
}

// taskEvent builds the "event" frame payload carrying a task_update.
func (h *Handler) taskEvent(t *taskState, status, errMsg string) map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	task := map[string]any{
		"id": t.taskID, "thread_id": t.threadID, "node_id": h.NodeID, "status": status,
		"mode": t.mode, "model": t.model, "steps_done": t.stepsDone,
	}
	if status == "done" || status == "failed" || status == "stopped" {
		task["finished_at"] = time.Now().UTC().Format(time.RFC3339)
	}
	if errMsg != "" {
		task["error"] = errMsg
	}
	return map[string]any{"task_id": t.taskID, "kind": KindTaskUpdate, "payload": task}
}

func event(t *taskState, kind string, payload map[string]any) map[string]any {
	payload["task_id"] = t.taskID
	return map[string]any{"task_id": t.taskID, "kind": kind, "payload": payload}
}

func (h *Handler) streamRun(t *taskState) {
	ctx := h.base()
	t.mu.Lock()
	lastSeq := t.lastSeq
	t.mu.Unlock()
	store := h.runs()
	for retries := 0; ctx.Err() == nil; retries++ {
		done := false
		err := h.Agent.Stream(ctx, t.runID, lastSeq, func(ev hermes.Event) bool {
			if ev.Seq > lastSeq {
				lastSeq = ev.Seq
			}
			done = h.mapEvent(t, ev)
			if !done {
				// high-volume stream events (text deltas, live command output) save the seq throttled
				store.seq(t.taskID, ev.Seq, ev.Name != "message.delta" && ev.Name != "tool.output")
			}
			return !done
		})
		if done {
			return
		}
		if st, serr := h.Agent.Status(ctx, t.runID); serr == nil {
			if s, _ := st["status"].(string); hermes.Terminal(s) {
				out, _ := st["output"].(string)
				msg, _ := st["error"].(string)
				h.finish(t, s, out, msg)
				return
			}
		} else {
			var ae *hermes.APIError
			if errors.As(serr, &ae) && ae.Status == 404 {
				h.finish(t, "failed", "", "the agent no longer has this run (it was restarted or reset)")
				return
			}
		}
		if retries >= 8 {
			h.Log.Warn("lost the agent event stream", "task_id", t.taskID, "error", errString(err))
			h.finish(t, "failed", "", "lost connection to the agent")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Duration(retries+1) * 500 * time.Millisecond):
		}
	}
}

// pendingID is the id the hub uses for an approval/clarify: the agent's prompt_id, else the
// older request_id / approval_id, else one derived from the event position.
func pendingID(t *taskState, ev hermes.Event, kind string) string {
	return firstNonEmpty(ev.Str("prompt_id"), ev.Str("request_id"), ev.Str("approval_id"), fmt.Sprintf("%s-%s-%d", t.runID, kind, ev.Seq))
}

func eventGeneration(ev hermes.Event) int {
	if f, ok := ev.Fields["execution_generation"].(float64); ok && f >= 0 {
		return int(f)
	}
	return -1
}

func stringList(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// emitApproval records and forwards an approval.request (or one found pending on re-attach).
func (h *Handler) emitApproval(t *taskState, ev hermes.Event) {
	id := pendingID(t, ev, "apr")
	choices := stringList(ev.Fields["choices"])
	t.mu.Lock()
	_, seen := t.approvals[id]
	t.approvals[id] = pendingControl{reqID: firstNonEmpty(ev.Str("prompt_id"), ev.Str("request_id"), ev.Str("approval_id")),
		generation: eventGeneration(ev), choices: choices}
	t.mu.Unlock()
	if seen {
		return
	}
	req := ApprovalRequest{
		ApprovalID: id, Kind: ApprovalKindCommand, Source: "chat",
		Summary: firstNonEmpty(ev.Str("description"), ev.Str("command"), "The agent needs your approval"),
		Command: ev.Str("command"), Choices: choices,
	}
	p := structMap(req)
	if aid := approvalAgentID(ev); aid != "" {
		p["agent_id"] = aid // raised inside a subagent (agents.go)
	}
	h.sendOrQueue(TypeEvent, event(t, KindApproval, p))
	h.send(TypeEvent, h.taskEvent(t, "waiting", ""))
}

// clarifySkipRe matches the "Reply skip" hint the agent appends to every clarify question.
var clarifySkipRe = regexp.MustCompile(`(?i)\n*Reply "?skip"? to skip this question\.?\s*$`)

// emitClarify records and forwards a clarify.request.
func (h *Handler) emitClarify(t *taskState, ev hermes.Event) {
	id := pendingID(t, ev, "clr")
	t.mu.Lock()
	_, seen := t.approvals[id]
	form, origin, label := clarifyForm(ev.Str("form"), ev.Str("origin"), ev.Str("suggested_label"))
	t.approvals[id] = pendingControl{reqID: firstNonEmpty(ev.Str("prompt_id"), ev.Str("request_id")), generation: eventGeneration(ev), clarify: true,
		form: form, agentID: approvalAgentID(ev), at: time.Now()}
	t.mu.Unlock()
	if seen {
		return
	}
	req := ClarifyRequest{ClarifyID: id, Question: clarifySkipRe.ReplaceAllString(ev.Str("question"), ""), Choices: stringList(ev.Fields["choices"])}
	req.Form, req.Origin, req.SuggestedLabel = form, origin, label
	p := structMap(req)
	if aid := approvalAgentID(ev); aid != "" {
		p["agent_id"] = aid // raised inside a subagent (agents.go)
	}
	show := func() {
		h.sendOrQueue(TypeEvent, event(t, KindClarify, p))
		h.send(TypeEvent, h.taskEvent(t, "waiting", ""))
	}
	if (autonomous(t) && req.Form == "") || skipsLoginCard(t, req.Form) {
		// Bypass / Keep working: answer it here (clarifyauto.go), off the event loop; the user only
		// sees the question if that fails.
		go func() {
			// a run that ended meanwhile shows no question (its task is gone or replaced)
			if !h.autoAnswerClarify(t, id, req.Form) && h.getTask(t.taskID) == t {
				show()
			}
		}()
		return
	}
	show()
}

// clarifyForm validates the optional login-form fields of a clarify. An unknown form or an invalid
// origin drops all three (the clarify stays a plain question).
func clarifyForm(form, origin, label string) (string, string, string) {
	if form != "vault_login" {
		return "", "", ""
	}
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Host == "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" || strings.Contains(origin, "#") {
		return "", "", ""
	}
	if u.Path != "" && u.Path != "/" {
		return "", "", ""
	}
	host := strings.ToLower(u.Hostname())
	switch u.Scheme {
	case "https":
	case "http":
		if host != "localhost" && host != "127.0.0.1" {
			return "", "", ""
		}
	default:
		return "", "", ""
	}
	norm := u.Scheme + "://" + strings.ToLower(u.Host)
	label = strings.TrimSpace(label)
	if r := []rune(label); len(r) > 80 {
		label = strings.TrimSpace(string(r[:80]))
	}
	return form, norm, label
}

// structMap turns a contract struct into the generic map event() extends with task_id.
func structMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

// settle forgets an approval/clarify the agent reports as settled (answered here or elsewhere).
func (h *Handler) settle(t *taskState, ev hermes.Event) {
	pid := ev.Str("prompt_id")
	if pid == "" {
		return
	}
	t.mu.Lock()
	for id, pc := range t.approvals {
		if pc.reqID == pid {
			delete(t.approvals, id)
		}
	}
	t.mu.Unlock()
}

// syncPending re-announces approvals/clarifications that were already waiting when the link
// re-attached (their events are before the persisted lastSeq): GET /v1/runs/{id}
// lists them in pending_controls.
func (h *Handler) syncPending(t *taskState, status map[string]any) {
	list, _ := status["pending_controls"].([]any)
	gen := -1
	if f, ok := status["execution_generation"].(float64); ok {
		gen = int(f)
	}
	for i, it := range list {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		fields := map[string]any{}
		for k, v := range m {
			fields[k] = v
		}
		if _, has := fields["execution_generation"]; !has && gen >= 0 {
			fields["execution_generation"] = float64(gen)
		}
		ev := hermes.Event{Seq: -1 - i, Fields: fields}
		switch m["kind"] {
		case "approval":
			h.emitApproval(t, ev)
		case "clarify":
			h.emitClarify(t, ev)
		}
	}
}

// mapEvent translates one agent SSE event to link event frames; true when the run ended.
func (h *Handler) mapEvent(t *taskState, ev hermes.Event) bool {
	defer h.mapAgentEvent(t, ev) // agents.go: agent panel events, after the legacy ones below
	switch ev.Name {
	case "message.delta":
		if text := ev.Str("delta"); text != "" {
			t.mu.Lock()
			text = t.scrub.feed(text)
			if text != "" {
				t.sawDelta = true
				t.addText(text)
			}
			t.mu.Unlock()
			if text == "" {
				break
			}
			h.sendStream(event(t, KindDelta, map[string]any{"message_id": t.messageID, "text": text}))
		}
	case "message.interim":
		if text := scrubEchoedToolOutput(ev.Str("text")); text != "" && !ev.Bool("already_streamed") {
			t.mu.Lock()
			t.sawDelta = true
			t.addText(text + "\n\n")
			t.mu.Unlock()
			h.sendStream(event(t, KindDelta, map[string]any{"message_id": t.messageID, "text": text + "\n\n"}))
		}
	case "tool.started":
		id := stepID(ev)
		title := firstNonEmpty(ev.Str("preview"), ev.Str("tool"))
		t.mu.Lock()
		t.stepTitle[id] = title
		t.mu.Unlock()
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": id, "title": title, "state": "running", "tool": ev.Str("tool"),
			"detail": ev.Str("preview"), "elapsed_ms": 0,
		}))
	case "tool.completed":
		id := stepID(ev)
		h.endLiveStep(t, id) // liveout.go: the final output replaces the live text
		state := "done"
		if ev.Bool("error") {
			state = "error"
		}
		t.mu.Lock()
		title := firstNonEmpty(t.stepTitle[id], ev.Str("tool"))
		t.stepsDone++
		if isCommandTool(ev.Str("tool")) {
			t.commands++
		}
		t.mu.Unlock()
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": id, "title": title, "state": state, "tool": ev.Str("tool"),
			"detail": ev.Str("preview"), "elapsed_ms": int64(ev.Num("duration") * 1000),
		}))
		h.onStepBoundary(t) // drain.go: a drained task stops between tools
	case "reasoning.available":
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": fmt.Sprintf("reasoning-%d", ev.Seq), "title": "Thinking", "state": "done",
			"detail": ev.Str("text"), "elapsed_ms": 0,
		}))
	case "subagent.start", "subagent.complete":
		state := "running"
		if ev.Name == "subagent.complete" {
			state = "done"
			if s := ev.Str("status"); s == "failed" || s == "error" {
				state = "error"
			}
		}
		p := map[string]any{
			"subagent_id": firstNonEmpty(ev.Str("subagent_id"), ev.Str("delegation_id"), fmt.Sprintf("sub-%v", ev.Fields["task_index"])),
			"goal":        ev.Str("goal"), "state": state,
		}
		if txt := firstNonEmpty(ev.Str("summary"), ev.Str("output_tail"), ev.Str("preview")); txt != "" {
			p["text"] = txt
		}
		h.sendStream(event(t, KindSubagentDelta, p))
	case "tool.failed":
		id := stepID(ev)
		h.endLiveStep(t, id)
		t.mu.Lock()
		title := firstNonEmpty(t.stepTitle[id], ev.Str("tool"), ev.Str("tool_name"))
		t.stepsDone++
		t.mu.Unlock()
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": id, "title": title, "state": "error", "tool": firstNonEmpty(ev.Str("tool"), ev.Str("tool_name")),
			"detail": firstNonEmpty(ev.Str("error"), ev.Str("preview")), "elapsed_ms": int64(ev.Num("duration") * 1000),
		}))
		h.onStepBoundary(t)
	case "tool.output":
		h.onToolOutput(t, ev) // liveout.go
	case "tool.progress":
		tool := firstNonEmpty(ev.Str("tool"), ev.Str("tool_name"))
		if d := firstNonEmpty(ev.Str("delta"), ev.Str("preview")); d != "" {
			h.sendStream(event(t, KindStep, map[string]any{
				"step_id": stepID(ev), "title": firstNonEmpty(tool, "Working"), "state": "running", "tool": tool,
				"detail": d, "elapsed_ms": 0,
			}))
		}
	case "run.steered":
		state, title := "done", "Your message reached the agent"
		if v, ok := ev.Fields["accepted"].(bool); ok && !v {
			state, title = "error", "The agent could not take your message"
		}
		h.sendStream(event(t, KindStep, map[string]any{
			"step_id": fmt.Sprintf("steer-%d", ev.Seq), "title": title, "state": state, "detail": "", "elapsed_ms": 0,
		}))
	case "steer.delivered":
		h.emitSteerRead(t, ev)
	case "replay.truncated":
		h.Log.Warn("agent event replay was truncated", "task_id", t.taskID)
	case "approval.request":
		h.emitApproval(t, ev)
	case "clarify.request":
		h.emitClarify(t, ev)
	case "approval.settled", "clarify.settled":
		h.settle(t, ev)
		h.send(TypeEvent, h.taskEvent(t, "running", ""))
	case "approval.responded":
		h.send(TypeEvent, h.taskEvent(t, "running", ""))
	case "run.completed":
		h.finish(t, "completed", ev.Str("output"), "")
		return true
	case "run.failed":
		h.finish(t, "failed", "", firstNonEmpty(ev.Str("error"), "the agent run failed"))
		return true
	case "run.cancelled":
		h.finish(t, "cancelled", "", "")
		return true
	case "run.interrupted":
		h.finish(t, "interrupted", "", firstNonEmpty(ev.Str("error"), "the agent was interrupted"))
		return true
	}
	return false
}

// Tool-result echo rule (kept identical to agent/agent/synus_echo_reply.py). A JSON object in a
// reply is an echoed tool result when it has "exit_code", or "output" with one of
// toolResultMarkers, or (older shape) only toolResultKeys plus "returncode"/"stdout". An object cut
// off by the end of the text counts when the keys it got to already match. Live 2026-11-22: a
// gateway returned an earlier turn's execute_code result ({"status": "success", "output": ...,
// "exit_code": 0, "kernel": {...}, ...}) as the final reply, and it became the mission report.
var (
	toolResultKeys = map[string]bool{"output": true, "exit_code": true, "error": true, "approval": true,
		"status": true, "success": true, "stdout": true, "stderr": true, "truncated": true, "duration": true,
		"returncode": true, "note": true, "warning": true}
	toolResultMarkers = []string{"status", "error", "approval", "duration_seconds", "tool_calls_made", "kernel", "stdout_truncated"}
	toolResultStart   = regexp.MustCompile(`\{\s*"`)
)

func isCommandTool(name string) bool {
	switch name {
	case "terminal", "shell", "bash", "execute_code", "process":
		return true
	}
	return false
}

// scanJSONObject walks the object starting at s[0] == '{'. It returns the index just past the
// matching '}' (-1 when the text ends first) and the top-level keys it saw.
func scanJSONObject(s string) (int, map[string]bool) {
	keys := map[string]bool{}
	depth, inStr, esc, strStart := 0, false, false, 0
	pending := "" // a depth-1 string that may turn out to be a key
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
				if depth == 1 {
					pending = s[strStart:i]
				}
			}
			continue
		}
		switch c {
		case '"':
			inStr, strStart = true, i+1
			continue
		case ':':
			if depth == 1 && pending != "" {
				keys[pending] = true
			}
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return i + 1, keys
			}
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			pending = ""
		}
	}
	return -1, keys
}

func isToolResultKeys(keys map[string]bool) bool {
	if len(keys) == 0 {
		return false
	}
	if keys["exit_code"] {
		return true
	}
	if keys["output"] {
		for _, m := range toolResultMarkers {
			if keys[m] {
				return true
			}
		}
	}
	for k := range keys {
		if !toolResultKeys[k] {
			return false
		}
	}
	return keys["returncode"] || keys["stdout"]
}

// stripToolResultJSON removes tool-result JSON objects echoed into a reply (outside code fences),
// including one cut off at the end, and returns the remaining text, trimmed, and how many it removed.
func stripToolResultJSON(text string) (string, int) {
	if !strings.Contains(text, "{") {
		return text, 0
	}
	var out strings.Builder
	n, pos := 0, 0
	for pos < len(text) {
		loc := toolResultStart.FindStringIndex(text[pos:])
		if loc == nil {
			break
		}
		start := pos + loc[0]
		if strings.Count(text[:start], "```")%2 == 1 { // inside a code fence: quoted on purpose
			out.WriteString(text[pos : start+1])
			pos = start + 1
			continue
		}
		end, keys := scanJSONObject(text[start:])
		echo := false
		if end < 0 {
			echo = isToolResultKeys(keys) // truncated mid-object
			end = len(text) - start
		} else {
			var obj map[string]json.RawMessage
			if json.Unmarshal([]byte(text[start:start+end]), &obj) == nil {
				got := make(map[string]bool, len(obj))
				for k := range obj {
					got[k] = true
				}
				echo = isToolResultKeys(got)
			}
		}
		if !echo {
			out.WriteString(text[pos : start+1])
			pos = start + 1
			continue
		}
		out.WriteString(text[pos:start])
		pos = start + end
		n++
	}
	if n == 0 {
		return text, 0
	}
	out.WriteString(text[pos:])
	return strings.TrimSpace(out.String()), n
}

// scrubEchoText strips echoed tool results from a text bound for the hub (summary, mission
// report); when nothing else was written it becomes a plain summary of the run.
func scrubEchoText(text string, steps, commands int) string {
	s, n := stripToolResultJSON(text)
	if n == 0 {
		return text
	}
	if s == "" {
		return plainRunSummary(steps, commands)
	}
	return s
}

// finalReplyText cleans the run output and the streamed text of echoed tool results. When
// nothing but tool results was written, both become a short plain summary of the run.
func finalReplyText(output, streamed string, steps, commands int) (string, string) {
	o, no := stripToolResultJSON(output)
	s, ns := stripToolResultJSON(streamed)
	if no+ns == 0 {
		return output, streamed
	}
	if o == "" && s == "" {
		sum := plainRunSummary(steps, commands)
		return sum, sum
	}
	return o, s
}

func plainRunSummary(steps, commands int) string {
	switch {
	case commands == 1 && steps <= 1:
		return "Ran 1 command."
	case commands > 1 && steps <= commands:
		return fmt.Sprintf("Ran %d commands.", commands)
	case steps == 1:
		return "Finished 1 step."
	case steps > 1:
		return fmt.Sprintf("Finished %d steps.", steps)
	}
	return "Done."
}

func stepID(ev hermes.Event) string {
	return firstNonEmpty(ev.Str("tool_call_id"), fmt.Sprintf("%s-%d", ev.Str("tool"), ev.Seq))
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// finish emits the terminal message and task_update and forgets the task.
func (h *Handler) finish(t *taskState, agentStatus, output, errMsg string) {
	if h.parkForResume(t, agentStatus, errMsg) { // drain.go: stopped for an update, not finished
		return
	}
	// "interrupted" is the agent going away (restart, update, crash), not the user's stop: it ends
	// as failed so a mission retries it instead of pausing. A user stop arrives as run.cancelled.
	status := map[string]string{"completed": "done", "failed": "failed", "cancelled": "stopped", "interrupted": "failed"}[agentStatus]
	if status == "" {
		status = "failed"
	}
	if agentStatus == "interrupted" {
		t.mu.Lock()
		if t.stopping { // the user asked to stop this run
			status = "stopped"
		}
		t.mu.Unlock()
	}
	if status == "stopped" {
		errMsg = ""
	}
	h.closeAgents(t) // agents.go: open subagents end as stopped before the task does
	t.mu.Lock()
	if tail := t.scrub.flush(); tail != "" {
		t.sawDelta = true
		t.addText(tail)
	}
	saw := t.sawDelta
	streamed := t.text.String()
	steps, commands := t.stepsDone, t.commands
	t.mu.Unlock()
	output = scrubEchoedToolOutput(output)
	// A model (or its OpenAI-compatible gateway) sometimes "answers" with the raw tool-result JSON
	// it was given. That belongs in Show work, not the chat: keep its prose, else a plain summary.
	if status == "done" {
		output, streamed = finalReplyText(output, streamed, steps, commands)
	}
	// The summary goes out before the final task_update so the hub has it when the task ends.
	switch status {
	case "done":
		if sum := makeSummary(scrubEchoText(firstNonEmpty(output, streamed), steps, commands)); sum != "" {
			h.sendOrQueue(TypeEvent, event(t, KindTaskSummary, map[string]any{"summary": sum}))
		}
	case "failed":
		if sum := makeSummary("Failed: " + firstNonEmpty(scrubEchoText(errMsg, steps, commands), "the run failed")); sum != "" {
			h.sendOrQueue(TypeEvent, event(t, KindTaskSummary, map[string]any{"summary": sum}))
		}
	}
	if status == "done" && (output != "" || saw) {
		// The run's own output wins; the streamed text stands in when the agent sent none.
		h.sendOrQueue(TypeEvent, event(t, KindMessage, map[string]any{
			"id": t.messageID, "thread_id": t.threadID, "role": "assistant", "content": firstNonEmpty(output, streamed),
			"created_at": time.Now().UTC().Format(time.RFC3339),
		}))
	}
	h.emitMissionReport(t) // mission.go: synus-mission's report, before the task ends on the hub
	h.emitRoutineReport(t) // routine.go: synus-routine quiet, likewise
	h.sendOrQueue(TypeEvent, h.taskEvent(t, status, errMsg))
	h.dropTask(t.taskID)
	h.Log.Info("run finished", "task_id", t.taskID, "status", status)
	h.maybeRestartAgent()
}

func (h *Handler) handleStop(f Frame) {
	var d StopData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid stop payload"), nil)
		return
	}
	t := h.getTask(d.TaskID)
	if t == nil {
		h.ack(f, errors.New("task is not running on this node"), nil)
		return
	}
	t.mu.Lock()
	t.stopping = true
	runID := t.runID
	t.mu.Unlock()
	t.dropBypassGrant() // a start call in flight loses its Bypass grant at once
	if t.resuming.Load() {
		// Parked for an update: there is no agent run to stop; end the task here.
		t.resuming.Store(false)
		h.ack(f, nil, nil)
		h.finish(t, "cancelled", "", "")
		return
	}
	if runID == "" {
		// Waiting for a free slot: leave the queue now (handleRun reports it stopped). Otherwise
		// still being admitted by the agent: handleRun applies the stop as soon as it has a run id.
		h.dequeueStopped(d.TaskID)
		h.ack(f, nil, nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	h.ack(f, h.Agent.Stop(ctx, runID), nil)
}

func (h *Handler) handleRespond(f Frame) {
	if h.handleScheduleRespond(f) {
		return
	}
	var d RespondData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid respond payload"), nil)
		return
	}
	if h.handlePrivRespond(f, d) || h.handleSecretRespond(f, d) {
		return
	}
	t := h.getTask(d.TaskID)
	if t == nil {
		h.ack(f, errors.New("task is not running on this node"), map[string]any{"code": CodeNotRunning})
		return
	}
	t.mu.Lock()
	pc, known := t.approvals[d.ApprovalID]
	runID := t.runID
	t.mu.Unlock()
	if !known {
		h.ack(f, errors.New("unknown approval_id"), nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	var err error
	if pc.clarify {
		if d.Decision != DecisionAnswer || strings.TrimSpace(d.Text) == "" {
			h.ack(f, errors.New("a clarification needs an answer"), nil)
			return
		}
		err = h.Agent.Clarify(ctx, runID, pc.reqID, pc.generation, truncate(d.Text, 8<<10))
	} else {
		choice, cerr := approvalChoice(d, pc)
		if cerr != nil {
			h.ack(f, cerr, nil)
			return
		}
		err = h.Agent.ApproveGen(ctx, runID, choice, pc.reqID, pc.generation)
	}
	if err == nil {
		t.mu.Lock()
		delete(t.approvals, d.ApprovalID)
		t.mu.Unlock()
	}
	h.ack(f, err, nil)
}

// approvalChoice maps a respond frame to the agent's choice: approve + choice
// once|session|always (default once), or deny. A choice the agent did not offer is refused.
func approvalChoice(d RespondData, pc pendingControl) (string, error) {
	var choice string
	switch d.Decision {
	case DecisionApprove:
		choice = firstNonEmpty(d.Choice, ChoiceOnce)
		if choice == ChoiceDeny {
			return ChoiceDeny, nil
		}
		if choice != ChoiceOnce && choice != ChoiceSession && choice != ChoiceAlways {
			return "", errors.New("unknown approval choice")
		}
	case DecisionDeny:
		return ChoiceDeny, nil
	default:
		return "", errors.New("decision must be approve or deny")
	}
	if choice != ChoiceOnce && len(pc.choices) > 0 {
		offered := false
		for _, c := range pc.choices {
			if c == choice {
				offered = true
			}
		}
		if !offered {
			return "", errors.New("that approval choice is not offered for this request")
		}
	}
	return choice, nil
}

const maxStreamedText = 128 << 10

// addText keeps the first maxStreamedText bytes of streamed output (t.mu held).
func (t *taskState) addText(s string) {
	if room := maxStreamedText - t.text.Len(); room > 0 {
		t.text.WriteString(truncate(s, room))
	}
}

// ensureProjectDir creates ~/synus/projects/<slug>/ for the run's project. A failure
// only costs the agent a mkdir, so it never blocks the run.
func (h *Handler) ensureProjectDir(c *RunContext) {
	if c == nil || c.Project == nil || !slugRe.MatchString(c.Project.Slug) || h.Store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 20*time.Second)
	defer cancel()
	if err := h.Store.EnsureProject(ctx, c.Project.Slug); err != nil {
		h.Log.Warn("could not create the project directory", "slug", c.Project.Slug, "error", err)
	}
}
