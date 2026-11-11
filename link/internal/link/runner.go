package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/vault"
)

type taskState struct {
	taskID, threadID, mode, model string
	runID                         string
	messageID                     string

	mu        sync.Mutex
	approvals map[string]string // approval_id -> agent request_id ("" when the agent sent none)
	stepTitle map[string]string
	stepsDone int
	sawDelta  bool
	text      strings.Builder // streamed text (bounded); the summary source when the run has no final output
	stopping  bool
}

var providerRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.-]{0,79}$`)

var modeInstructions = map[string]string{
	"fast": "Be quick and concise. Avoid unnecessary exploration.",
	"deep": "Work carefully and thoroughly: plan first, verify your results, and double-check before answering.",
	"team": "Split the work into independent parts and delegate them to subagents in parallel, then merge their results.",
}

func buildRunRequest(d RunData) (hermes.RunRequest, error) {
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
	rr := hermes.RunRequest{Input: msgs[last].Content, Instructions: modeInstructions[d.Mode], Model: d.Model.Model}
	for _, m := range msgs[:last] {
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
	rr, err := buildRunRequest(d)
	if err == nil {
		rr.Input = rulesNote(h.RulesFile) + rr.Input
		rr.Instructions = runInstructions(d.Mode, d.TaskID, h.NodeID, d.Context)
	}
	if err != nil {
		h.ack(f, err, nil)
		h.sendOrQueue(TypeEvent, h.taskEvent(&taskState{taskID: d.TaskID, threadID: d.ThreadID}, "failed", err.Error()))
		return
	}
	t := &taskState{
		taskID: d.TaskID, threadID: d.ThreadID, mode: d.Mode, model: d.Model.Model,
		messageID: "m_" + d.TaskID,
		approvals: map[string]string{}, stepTitle: map[string]string{},
	}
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

	ctx, cancel := context.WithTimeout(h.base(), 30*time.Second)
	runID, err := h.Agent.StartRun(ctx, rr)
	cancel()
	if err != nil {
		h.dropTask(d.TaskID)
		defer h.maybeRestartAgent()
		msg := "could not start the run on the agent: " + err.Error()
		h.Log.Warn("run start failed", "task_id", d.TaskID, "error", err)
		h.ack(f, errors.New(msg), nil)
		h.sendOrQueue(TypeEvent, h.taskEvent(t, "failed", msg))
		return
	}
	t.mu.Lock()
	t.runID = runID
	stopEarly := t.stopping
	t.mu.Unlock()
	h.Log.Info("run started", "task_id", d.TaskID, "run_id", runID, "mode", d.Mode)
	h.ack(f, nil, map[string]any{"run_id": runID})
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
	h.mu.Lock()
	delete(h.tasks, id)
	h.mu.Unlock()
}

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
	lastSeq := -1
	for retries := 0; ctx.Err() == nil; retries++ {
		done := false
		err := h.Agent.Stream(ctx, t.runID, lastSeq, func(ev hermes.Event) bool {
			if ev.Seq > lastSeq {
				lastSeq = ev.Seq
			}
			done = h.mapEvent(t, ev)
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

// mapEvent translates one agent SSE event to link event frames; true when the run ended.
func (h *Handler) mapEvent(t *taskState, ev hermes.Event) bool {
	switch ev.Name {
	case "message.delta":
		if text := ev.Str("delta"); text != "" {
			t.mu.Lock()
			t.sawDelta = true
			t.addText(text)
			t.mu.Unlock()
			h.send(TypeEvent, event(t, KindDelta, map[string]any{"message_id": t.messageID, "text": text}))
		}
	case "message.interim":
		if text := ev.Str("text"); text != "" && !ev.Bool("already_streamed") {
			t.mu.Lock()
			t.sawDelta = true
			t.addText(text + "\n\n")
			t.mu.Unlock()
			h.send(TypeEvent, event(t, KindDelta, map[string]any{"message_id": t.messageID, "text": text + "\n\n"}))
		}
	case "tool.started":
		id := stepID(ev)
		title := firstNonEmpty(ev.Str("preview"), ev.Str("tool"))
		t.mu.Lock()
		t.stepTitle[id] = title
		t.mu.Unlock()
		h.send(TypeEvent, event(t, KindStep, map[string]any{
			"step_id": id, "title": title, "state": "running", "tool": ev.Str("tool"),
			"detail": ev.Str("preview"), "elapsed_ms": 0,
		}))
	case "tool.completed":
		id := stepID(ev)
		state := "done"
		if ev.Bool("error") {
			state = "error"
		}
		t.mu.Lock()
		title := firstNonEmpty(t.stepTitle[id], ev.Str("tool"))
		t.stepsDone++
		t.mu.Unlock()
		h.send(TypeEvent, event(t, KindStep, map[string]any{
			"step_id": id, "title": title, "state": state, "tool": ev.Str("tool"),
			"detail": ev.Str("preview"), "elapsed_ms": int64(ev.Num("duration") * 1000),
		}))
	case "reasoning.available":
		h.send(TypeEvent, event(t, KindStep, map[string]any{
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
		h.send(TypeEvent, event(t, KindSubagentDelta, p))
	case "approval.request":
		id := firstNonEmpty(ev.Str("request_id"), ev.Str("approval_id"), fmt.Sprintf("%s-apr-%d", t.runID, ev.Seq))
		t.mu.Lock()
		t.approvals[id] = firstNonEmpty(ev.Str("request_id"), ev.Str("approval_id"))
		t.mu.Unlock()
		p := map[string]any{
			"approval_id": id,
			"summary":     firstNonEmpty(ev.Str("description"), ev.Str("command"), "The agent needs your approval"),
		}
		if c := ev.Str("command"); c != "" {
			p["command"] = c
		}
		h.sendOrQueue(TypeEvent, event(t, KindApproval, p))
		h.send(TypeEvent, h.taskEvent(t, "waiting", ""))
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
	status := map[string]string{"completed": "done", "failed": "failed", "cancelled": "stopped", "interrupted": "stopped"}[agentStatus]
	if status == "" {
		status = "failed"
	}
	t.mu.Lock()
	saw := t.sawDelta
	streamed := t.text.String()
	t.mu.Unlock()
	// The summary goes out before the final task_update so the hub has it when the task ends.
	switch status {
	case "done":
		if sum := makeSummary(firstNonEmpty(output, streamed)); sum != "" {
			h.sendOrQueue(TypeEvent, event(t, KindTaskSummary, map[string]any{"summary": sum}))
		}
	case "failed":
		if sum := makeSummary("Failed: " + firstNonEmpty(errMsg, "the run failed")); sum != "" {
			h.sendOrQueue(TypeEvent, event(t, KindTaskSummary, map[string]any{"summary": sum}))
		}
	}
	if status == "done" && (output != "" || saw) {
		h.sendOrQueue(TypeEvent, event(t, KindMessage, map[string]any{
			"id": t.messageID, "thread_id": t.threadID, "role": "assistant", "content": output,
			"created_at": time.Now().UTC().Format(time.RFC3339),
		}))
	}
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
	if runID == "" {
		// Still being admitted by the agent: handleRun applies the stop as soon as it has a run id.
		h.ack(f, nil, nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	h.ack(f, h.Agent.Stop(ctx, runID), nil)
}

func (h *Handler) handleRespond(f Frame) {
	var d RespondData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid respond payload"), nil)
		return
	}
	t := h.getTask(d.TaskID)
	if t == nil {
		h.ack(f, errors.New("task is not running on this node"), nil)
		return
	}
	var choice string
	switch d.Decision {
	case "approve":
		choice = "once"
	case "deny":
		choice = "deny"
	default:
		h.ack(f, errors.New("decision must be approve or deny"), nil)
		return
	}
	t.mu.Lock()
	reqID, known := t.approvals[d.ApprovalID]
	runID := t.runID
	t.mu.Unlock()
	if !known {
		h.ack(f, errors.New("unknown approval_id"), nil)
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), 15*time.Second)
	defer cancel()
	err := h.Agent.Approve(ctx, runID, choice, reqID)
	if err == nil {
		t.mu.Lock()
		delete(t.approvals, d.ApprovalID)
		t.mu.Unlock()
	}
	h.ack(f, err, nil)
}

const maxStreamedText = 16 << 10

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
