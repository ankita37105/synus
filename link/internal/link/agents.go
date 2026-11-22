package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/link/internal/hermes"
)

// Agent panel (docs/agent-panel-contract.md section 5): the link turns the agent's subagent
// events (subagent.* on /v1/runs/{id}/events) into agent_spawned / agent_updated / agent_step /
// agent_message / agent_finished events for the hub, keeps a per-task book of SubAgent
// snapshots, and carries the hub's agent_control frames to the run-scoped subagent routes.
// The legacy subagent_delta event is still sent by mapEvent for older panels.

// Mirrors engine-go/internal/wire/agents.go (the link module does not import engine-go).
const (
	CapAgents         = "agents"
	FrameAgentControl = "agent_control"

	KindAgentSpawned  = "agent_spawned"
	KindAgentUpdated  = "agent_updated"
	KindAgentStep     = "agent_step"
	KindAgentMessage  = "agent_message"
	KindAgentFinished = "agent_finished"

	CodeAgentNotFound = "agent_not_found"
	CodeAgentFinished = "agent_finished"
	CodeAgentRunning  = "agent_running"
	CodeLimit         = "limit"
	CodeNotSupported  = "not_supported"
)

// AgentControlData is the data of an agent_control frame (hub -> node), always acked.
type AgentControlData struct {
	TaskID  string `json:"task_id"`
	AgentID string `json:"agent_id,omitempty"` // "" for spawn, list and *_all
	// Action: list | spawn | message | pause | resume | stop | retry | pause_all | resume_all | stop_all
	Action  string `json:"action"`
	Text    string `json:"text,omitempty"`    // message
	Goal    string `json:"goal,omitempty"`    // spawn, retry
	Name    string `json:"name,omitempty"`    // spawn
	Role    string `json:"role,omitempty"`    // spawn
	Model   string `json:"model,omitempty"`   // spawn, retry
	Context string `json:"context,omitempty"` // spawn, retry
}

// AgentControlReply is the ack body beyond {ref_id, ok, error?, code?}.
type AgentControlReply struct {
	Agent     json.RawMessage   `json:"agent,omitempty"`  // spawn, retry: the new SubAgent
	Agents    []json.RawMessage `json:"agents,omitempty"` // list
	AllPaused bool              `json:"all_paused,omitempty"`
	Status    string            `json:"status,omitempty"` // message: queued | rejected
}

// Agent statuses (SubAgent.status).
const (
	agentQueued  = "queued"
	agentRunning = "running"
	agentWaiting = "waiting"
	agentPaused  = "paused"
	agentDone    = "done"
	agentFailed  = "failed"
	agentStopped = "stopped"
)

const (
	agentCoalesce      = 500 * time.Millisecond // <= 2 agent_updated / agent_message events per second per agent
	maxAgentMsgBytes   = 4 << 10                // one coalesced agent_message
	maxAgentOutput     = 64 << 10               // output tail kept in the book
	maxAgentListOutput = 16 << 10               // output tail per agent in a list ack
	maxAgentStepBytes  = 2 << 10                // step detail
	maxAgentGoal       = 8000
	maxAgentName       = 60
	maxAgentRole       = 40
	maxAgentContext    = 8000
	agentControlWait   = 15 * time.Second
)

// MaxHelpersPerTaskEnv overrides maxAgentsPerTask (helpers tracked per task, default 256; contract 6.2).
const MaxHelpersPerTaskEnv = "SYNUS_MAX_HELPERS_PER_TASK"

// maxAgentsPerTask bounds the helpers one task's book tracks. 256 x the 16 KB list tail stays
// well under the hub's 8 MiB frame limit.
var maxAgentsPerTask = rqInt(MaxHelpersPerTaskEnv, 256)

var (
	agentIDRe    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)
	agentModelRe = regexp.MustCompile(`^[A-Za-z0-9._:/@-]{1,128}$`)
)

// ---- SubAgent JSON (web-panel/src/lib/api/types.ts) ----

type agentStep struct {
	StepID    string `json:"step_id"`
	Title     string `json:"title"`
	State     string `json:"state"` // running | done | error
	Tool      string `json:"tool,omitempty"`
	Detail    string `json:"detail,omitempty"` // the call's arguments (from its start)
	Result    string `json:"result,omitempty"` // the end preview (<= 2 KB)
	StartedAt int64  `json:"started_at"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

type agentFile struct {
	Path   string `json:"path"`
	Action string `json:"action"` // read | written
	FileID string `json:"file_id,omitempty"`
}

type agentLogLine struct {
	Role string `json:"role"` // agent | user | system
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type subAgent struct {
	ID              string      `json:"id"`
	TaskID          string      `json:"task_id"`
	ParentID        *string     `json:"parent_id"`
	Kind            string      `json:"kind"`
	Name            string      `json:"name"`
	Role            string      `json:"role"`
	Goal            string      `json:"goal"`
	Status          string      `json:"status"`
	CurrentStep     string      `json:"current_step"`
	Steps           []agentStep `json:"steps"`
	StartedAt       *int64      `json:"started_at"`
	EndedAt         *int64      `json:"ended_at"`
	TokensIn        int64       `json:"tokens_in"`
	TokensOut       int64       `json:"tokens_out"`
	CostUSD         *float64    `json:"cost_usd,omitempty"`
	Model           string      `json:"model"`
	Summary         string      `json:"summary"`
	Output          string      `json:"output"`
	Files           []agentFile `json:"files"`
	PendingApproval *string     `json:"pending_approval"`
	Error           string      `json:"error,omitempty"`
	RetryOf         *string     `json:"retry_of"`
	Attempt         int         `json:"attempt"`
	UserSpawned     bool        `json:"user_spawned"`
	Can             []string    `json:"can"`
}

// ---- the per-task book ----

type agentEntry struct {
	a              subAgent
	acceptingSteer bool
	stopRequested  bool
	cur            *agentStep // the running step (a child tool call), nil when none
	// reported is the files_written list of the agent's completion: only these are uploaded.
	reported map[string]bool

	lastUpd  time.Time
	patch    map[string]any
	updArmed bool
	lastMsg  time.Time
	text     strings.Builder
	msgArmed bool
}

type agentBook struct {
	mu        sync.Mutex
	agents    map[string]*agentEntry
	order     []string
	n         int // spawn counter for "Agent N"
	allPaused bool
	// helper uploads of the whole task so far (agentfiles.go budget)
	uploadFiles int
	uploadBytes int64
	closed      bool
}

// agentBooks maps *taskState -> *agentBook (taskState lives in runner.go; the book is kept here).
var agentBooks sync.Map

// agentBook returns the task's book; create makes it on first use. A task re-attached after a
// link restart (lastSeq >= 0) seeds the book from the agent's list so known agents are not
// announced twice.
func (h *Handler) agentBook(t *taskState, create bool) *agentBook {
	if v, ok := agentBooks.Load(t); ok {
		return v.(*agentBook)
	}
	if !create {
		return nil
	}
	b := &agentBook{agents: map[string]*agentEntry{}}
	b.mu.Lock()
	v, loaded := agentBooks.LoadOrStore(t, b)
	if loaded {
		b.mu.Unlock()
		return v.(*agentBook)
	}
	t.mu.Lock()
	resumed, runID := t.lastSeq >= 0, t.runID
	t.mu.Unlock()
	if resumed && runID != "" && h.Agent != nil {
		ctx, cancel := context.WithTimeout(h.base(), 5*time.Second)
		if l, err := h.Agent.ListSubagents(ctx, runID); err == nil {
			b.allPaused = l.AllPaused
			for _, info := range l.Subagents {
				if e, created := b.upsert(t, info.SubagentID); e != nil {
					fillFromInfo(e, info, created)
					e.a.Can = canFor(e)
				}
			}
		}
		cancel()
	}
	b.mu.Unlock()
	return b
}

// upsert returns the entry for id, creating a minimal queued row (b.mu held). nil when the id
// is invalid or the per-task cap is reached.
func (b *agentBook) upsert(t *taskState, id string) (*agentEntry, bool) {
	if e := b.agents[id]; e != nil {
		return e, false
	}
	if !agentIDRe.MatchString(id) || len(b.agents) >= maxAgentsPerTask {
		return nil, false
	}
	b.n++
	e := &agentEntry{acceptingSteer: true, a: subAgent{
		ID: id, TaskID: t.taskID, Kind: "hermes", Name: fmt.Sprintf("Agent %d", b.n), Status: agentQueued,
		Steps: []agentStep{}, Files: []agentFile{}, Attempt: 1, Can: []string{},
	}}
	e.a.Can = canFor(e)
	b.agents[id] = e
	b.order = append(b.order, id)
	return e, true
}

func finalStatus(s string) bool { return s == agentDone || s == agentFailed || s == agentStopped }

// canFor applies the contract's control rules (section 1.2). The task is live while the book is.
func canFor(e *agentEntry) []string {
	switch e.a.Status {
	case agentRunning, agentWaiting, agentQueued:
		if e.acceptingSteer {
			return []string{"message", "pause", "stop"}
		}
		return []string{"pause", "stop"}
	case agentPaused:
		return []string{"resume", "stop", "message"}
	default:
		return []string{"retry"}
	}
}

// snapshot is the SubAgent as sent in agent_spawned and acks: no steps, output only when asked.
func (e *agentEntry) snapshot(withOutput bool) subAgent {
	a := e.a
	a.Steps = []agentStep{}
	if !withOutput {
		a.Output = ""
	}
	a.Files = append([]agentFile{}, e.a.Files...)
	a.Can = append([]string{}, e.a.Can...)
	return a
}

func (e *agentEntry) raw(withOutput bool) json.RawMessage {
	b, _ := json.Marshal(e.snapshot(withOutput))
	return b
}

// diffFields is the snapshot as JSON fields, for computing agent_updated patches.
func diffFields(e *agentEntry) map[string]json.RawMessage {
	b, _ := json.Marshal(e.snapshot(false))
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(b, &m)
	delete(m, "steps")
	delete(m, "output")
	delete(m, "id")
	delete(m, "task_id")
	return m
}

func nowMS() int64 { return time.Now().UnixMilli() }

func strPtr(s string) *string { return &s }

// ---- emission (b.mu held while sending so events of one task keep their order) ----

func (h *Handler) agentSpawned(t *taskState, e *agentEntry) {
	h.sendOrQueue(TypeEvent, event(t, KindAgentSpawned, map[string]any{"agent": e.raw(false)}))
	e.lastUpd = time.Now()
}

// change runs fn on the entry and emits the result: agent_spawned for a new entry, else the
// changed fields as a coalesced agent_updated.
func (h *Handler) change(t *taskState, b *agentBook, e *agentEntry, created bool, fn func()) {
	var before map[string]json.RawMessage
	if !created {
		before = diffFields(e)
	}
	fn()
	e.a.Can = canFor(e)
	if created {
		h.agentSpawned(t, e)
		return
	}
	after := diffFields(e)
	patch := map[string]any{}
	for k, v := range after {
		if string(before[k]) != string(v) {
			patch[k] = v
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			patch[k] = nil
		}
	}
	h.queuePatch(t, b, e, patch)
}

func (h *Handler) queuePatch(t *taskState, b *agentBook, e *agentEntry, patch map[string]any) {
	if len(patch) == 0 {
		return
	}
	if e.patch == nil {
		e.patch = map[string]any{}
	}
	for k, v := range patch {
		e.patch[k] = v
	}
	if wait := agentCoalesce - time.Since(e.lastUpd); wait > 0 {
		if !e.updArmed {
			e.updArmed = true
			time.AfterFunc(wait, func() {
				b.mu.Lock()
				defer b.mu.Unlock()
				e.updArmed = false
				if !b.closed {
					h.flushPatch(t, e)
				}
			})
		}
		return
	}
	h.flushPatch(t, e)
}

func (h *Handler) flushPatch(t *taskState, e *agentEntry) {
	if len(e.patch) == 0 {
		return
	}
	h.sendStream(event(t, KindAgentUpdated, map[string]any{"agent_id": e.a.ID, "patch": e.patch}))
	e.patch = nil
	e.lastUpd = time.Now()
}

// addAgentText records streamed child text: the output tail and a coalesced agent_message.
func (h *Handler) addAgentText(t *taskState, b *agentBook, e *agentEntry, s string) {
	if s == "" {
		return
	}
	e.a.Output = tailString(e.a.Output+s, maxAgentOutput)
	e.text.WriteString(s)
	if e.text.Len() > maxAgentMsgBytes {
		// A burst larger than one event keeps its newest part.
		keep := tailString(e.text.String(), maxAgentMsgBytes-4)
		e.text.Reset()
		e.text.WriteString("…\n" + keep)
	}
	if wait := agentCoalesce - time.Since(e.lastMsg); wait > 0 {
		if !e.msgArmed {
			e.msgArmed = true
			time.AfterFunc(wait, func() {
				b.mu.Lock()
				defer b.mu.Unlock()
				e.msgArmed = false
				if !b.closed {
					h.flushText(t, e)
				}
			})
		}
		return
	}
	h.flushText(t, e)
}

func (h *Handler) flushText(t *taskState, e *agentEntry) {
	if e.text.Len() == 0 {
		return
	}
	line := agentLogLine{Role: "agent", Text: e.text.String(), At: nowMS()}
	e.text.Reset()
	e.lastMsg = time.Now()
	h.sendStream(event(t, KindAgentMessage, map[string]any{"agent_id": e.a.ID, "line": line}))
}

// agentNote sends a log line (user message or Synus note) at once.
func (h *Handler) agentNote(t *taskState, e *agentEntry, role, text string) {
	h.flushText(t, e)
	h.sendStream(event(t, KindAgentMessage, map[string]any{"agent_id": e.a.ID,
		"line": agentLogLine{Role: role, Text: truncate(text, maxSteerBytes), At: nowMS()}}))
}

func (h *Handler) agentStepEvent(t *taskState, e *agentEntry, st agentStep) {
	h.sendStream(event(t, KindAgentStep, map[string]any{"agent_id": e.a.ID, "step": st}))
}

// closeStep ends the running step (state done unless given).
func (h *Handler) closeStep(t *taskState, e *agentEntry, state string, elapsedMS int64) {
	if e.cur == nil {
		return
	}
	st := *e.cur
	e.cur = nil
	st.State = state
	if elapsedMS <= 0 {
		elapsedMS = nowMS() - st.StartedAt
	}
	st.ElapsedMS = elapsedMS
	h.agentStepEvent(t, e, st)
}

// finishAgent emits agent_finished after flushing what is pending.
func (h *Handler) finishAgent(t *taskState, b *agentBook, e *agentEntry, status, summary, errMsg string, extra ...string) {
	if finalStatus(e.a.Status) {
		return
	}
	h.closeStep(t, e, map[bool]string{true: "error", false: "done"}[status == agentFailed], 0)
	h.flushText(t, e)
	h.change(t, b, e, false, func() {
		e.a.Status = status
		e.a.CurrentStep = ""
		e.a.PendingApproval = nil
		end := nowMS()
		e.a.EndedAt = &end
		if summary != "" {
			e.a.Summary = summary
		}
		if errMsg != "" {
			e.a.Error = errMsg
		}
	})
	h.flushPatch(t, e)
	p := map[string]any{
		"agent_id": e.a.ID, "status": status, "summary": e.a.Summary, "ended_at": *e.a.EndedAt,
		"tokens_in": e.a.TokensIn, "tokens_out": e.a.TokensOut, "files": e.a.Files,
	}
	if e.a.Error != "" {
		p["error"] = e.a.Error
	}
	// extra = [error_code, model]: e.g. "provider_side_tools" lets the hub stop picking a model
	// whose tools run on the provider's servers (Auto trust ranking).
	if len(extra) > 0 && extra[0] != "" {
		p["error_code"] = truncate(extra[0], 64)
	}
	if m := firstNonEmpty(append(extra[min(len(extra), 1):], e.a.Model)...); m != "" {
		p["model"] = truncate(m, 128)
	}
	if e.a.CostUSD != nil {
		p["cost_usd"] = *e.a.CostUSD
	}
	h.sendOrQueue(TypeEvent, event(t, KindAgentFinished, p))
	h.startAgentUploads(t, b, e) // agentfiles.go: written files get a file_id
}

// closeAgents is called when the run ends: every open agent is reported stopped. The closed book
// stays registered until dropTask (forgetAgents), so a control or event racing the end of the run
// finds it closed instead of creating a fresh book that would announce the agents again and leak.
func (h *Handler) closeAgents(t *taskState) {
	v, ok := agentBooks.Load(t)
	if !ok {
		return
	}
	b := v.(*agentBook)
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range b.order {
		e := b.agents[id]
		h.finishAgent(t, b, e, agentStopped, "", "")
		h.flushText(t, e)
		h.flushPatch(t, e)
	}
	b.closed = true
}

// forgetAgents drops the task's book (dropTask).
func forgetAgents(t *taskState) { agentBooks.Delete(t) }

// ---- Hermes event mapping ----

// subagentIDOf is the subagent id of an event (same rule as the legacy subagent_delta).
func subagentIDOf(ev hermes.Event) string {
	id := firstNonEmpty(ev.Str("subagent_id"), ev.Str("delegation_id"))
	if id == "" {
		if _, ok := ev.Fields["task_index"]; ok {
			id = fmt.Sprintf("sub-%v", ev.Fields["task_index"])
		}
	}
	return id
}

func evInt(ev hermes.Event, k string) (int64, bool) {
	if f, ok := ev.Fields[k].(float64); ok && f >= 0 {
		return int64(f), true
	}
	return 0, false
}

// mapHermesStatus maps an agent status string to an AgentStatus ("" when unknown).
func mapHermesStatus(s string) string {
	switch strings.ToLower(s) {
	case "completed", "success", "done", "ok":
		return agentDone
	case "failed", "error", "timeout", "timed_out":
		return agentFailed
	case "interrupted", "cancelled", "canceled", "stopped":
		return agentStopped
	case "paused":
		return agentPaused
	case "queued", "pending", "spawn_requested", "waiting_for_slot":
		return agentQueued
	case "waiting", "waiting_for_approval":
		return agentWaiting
	case "running", "active", "resumed", "started":
		return agentRunning
	}
	return ""
}

// fillFromInfo copies a list row into an entry (display fields only where empty; the name only
// on a row just created, which still has its "Agent N" default).
func fillFromInfo(e *agentEntry, info hermes.SubagentInfo, created bool) {
	if e.a.Goal == "" {
		e.a.Goal = truncateRunes(info.Goal, maxAgentGoal)
	}
	if n := strings.TrimSpace(info.Name); n != "" && created {
		e.a.Name = truncateRunes(n, maxAgentName)
	}
	if e.a.Role == "" {
		e.a.Role = truncateRunes(info.Role, maxAgentRole)
	}
	if e.a.Model == "" {
		e.a.Model = info.Model
	}
	if info.UserSpawned {
		e.a.UserSpawned = true
	}
	if info.RetryOf != "" && e.a.RetryOf == nil {
		e.a.RetryOf = strPtr(info.RetryOf)
	}
	if info.AcceptingSteer != nil {
		e.acceptingSteer = *info.AcceptingSteer
	}
	if e.a.StartedAt == nil && info.StartedAt > 0 {
		ms := int64(info.StartedAt)
		if info.StartedAt < 1e12 {
			ms = int64(info.StartedAt * 1000)
		}
		e.a.StartedAt = &ms
	}
	if !finalStatus(e.a.Status) {
		st := mapHermesStatus(info.Status)
		if info.Paused && st != agentQueued { // queued = held only by pause-all
			st = agentPaused
		}
		if st != "" && e.a.Status != agentWaiting {
			e.a.Status = st
		}
	}
}

// applyMeta copies identity fields an event carries.
func (b *agentBook) applyMeta(e *agentEntry, ev hermes.Event, created bool) {
	if g := ev.Str("goal"); g != "" && e.a.Goal == "" {
		e.a.Goal = truncateRunes(g, maxAgentGoal)
	}
	if n := strings.TrimSpace(ev.Str("name")); n != "" && created {
		e.a.Name = truncateRunes(n, maxAgentName)
	}
	if r := ev.Str("role"); r != "" {
		e.a.Role = truncateRunes(r, maxAgentRole)
	}
	if m := ev.Str("model"); m != "" {
		e.a.Model = truncate(m, 128)
	}
	if p := ev.Str("parent_id"); p != "" && p != e.a.ID && e.a.ParentID == nil {
		if _, known := b.agents[p]; known {
			e.a.ParentID = strPtr(p)
		}
	}
	if ev.Bool("user_spawned") {
		e.a.UserSpawned = true
	}
	if r := ev.Str("retry_of"); r != "" && e.a.RetryOf == nil && agentIDRe.MatchString(r) {
		e.a.RetryOf = strPtr(r)
		if old := b.agents[r]; old != nil && created {
			e.a.Attempt = old.a.Attempt + 1
		}
	}
	if v, ok := ev.Fields["accepting_steer"].(bool); ok {
		e.acceptingSteer = v
	}
	if n, ok := evInt(ev, "input_tokens"); ok {
		e.a.TokensIn = n
	}
	if n, ok := evInt(ev, "output_tokens"); ok {
		e.a.TokensOut = n
	}
	if f, ok := ev.Fields["cost_usd"].(float64); ok && f >= 0 {
		e.a.CostUSD = &f
	}
}

// mapAgentEvent turns one agent event into agent_* events (mapEvent defers to it, so the legacy
// events and approval_request go out first). Events of the root agent are ignored, except that a
// settled approval may release a waiting subagent.
func (h *Handler) mapAgentEvent(t *taskState, ev hermes.Event) {
	switch ev.Name {
	case "subagent.spawn_requested", "subagent.start", "subagent.tool", "subagent.text", "subagent.update", "subagent.complete":
	case "approval.request", "clarify.request":
		if ev.Str("subagent_id") == "" {
			return
		}
	case "approval.settled", "clarify.settled", "approval.responded":
		if b := h.agentBook(t, false); b != nil {
			h.reconcileWaiting(t, b)
		}
		return
	default:
		return
	}
	id := subagentIDOf(ev)
	if id == "" || !agentIDRe.MatchString(id) {
		return
	}
	// An agent without the subagent routes (no CapAgents) keeps to the legacy subagent_delta.
	if h.agentBook(t, false) == nil && len(h.agentCaps()) == 0 {
		return
	}
	b := h.agentBook(t, true)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	e, created := b.upsert(t, id)
	if e == nil {
		return
	}
	switch ev.Name {
	case "subagent.spawn_requested":
		h.change(t, b, e, created, func() {
			b.applyMeta(e, ev, created)
			if created && e.a.Goal == "" {
				e.a.Goal = truncateRunes(ev.Str("preview"), maxAgentGoal)
			}
		})
	case "subagent.start":
		h.change(t, b, e, created, func() {
			b.applyMeta(e, ev, created)
			if created && e.a.Goal == "" {
				e.a.Goal = truncateRunes(ev.Str("preview"), maxAgentGoal)
			}
			if !finalStatus(e.a.Status) && e.a.Status != agentPaused && e.a.Status != agentWaiting {
				e.a.Status = agentRunning
			}
			if e.a.StartedAt == nil {
				ms := nowMS()
				e.a.StartedAt = &ms
			}
		})
	case "subagent.tool":
		h.agentTool(t, b, e, created, ev)
	case "subagent.text":
		if created {
			h.agentSpawned(t, e)
		}
		h.addAgentText(t, b, e, firstNonEmpty(ev.Str("text"), ev.Str("delta"), ev.Str("preview")))
	case "subagent.update":
		prev := e.a.Status
		h.change(t, b, e, created, func() {
			b.applyMeta(e, ev, created)
			if s := mapHermesStatus(ev.Str("status")); s != "" && !finalStatus(s) && !finalStatus(e.a.Status) {
				e.a.Status = s
			}
			if cs, ok := ev.Fields["current_step"].(string); ok {
				e.a.CurrentStep = truncate(cs, 200)
			}
		})
		switch {
		case e.a.Status == agentPaused && prev != agentPaused:
			h.agentNote(t, e, "system", "Paused")
		case prev == agentPaused && e.a.Status != agentPaused && !finalStatus(e.a.Status):
			h.agentNote(t, e, "system", "Resumed")
		}
	case "subagent.complete":
		if created {
			h.agentSpawned(t, e)
		}
		h.agentComplete(t, b, e, ev)
	case "approval.request", "clarify.request":
		kind := "apr"
		if ev.Name == "clarify.request" {
			kind = "clr"
		}
		pid := pendingID(t, ev, kind)
		h.change(t, b, e, created, func() {
			if !finalStatus(e.a.Status) {
				e.a.Status = agentWaiting
				e.a.PendingApproval = strPtr(pid)
			}
		})
	}
}

func (h *Handler) agentTool(t *taskState, b *agentBook, e *agentEntry, created bool, ev hermes.Event) {
	if created {
		h.agentSpawned(t, e)
		created = false
	}
	tool := firstNonEmpty(ev.Str("tool"), ev.Str("tool_name"))
	state := strings.ToLower(ev.Str("state"))
	callID := ev.Str("tool_call_id")
	ending := state == "completed" || state == "done" || state == "error" || state == "failed"
	if ending {
		stState := "done"
		if state == "error" || state == "failed" || ev.Bool("error") || ev.Bool("is_error") {
			stState = "error"
		}
		dur := int64(ev.Num("duration") * 1000)
		result := truncate(ev.Str("preview"), maxAgentStepBytes)
		if e.cur != nil && (callID == "" || e.cur.StepID == callID) {
			e.cur.Result = result
			h.closeStep(t, e, stState, dur)
		} else {
			args := stepArgs(ev)
			h.agentStepEvent(t, e, agentStep{StepID: firstNonEmpty(callID, fmt.Sprintf("%s-t%d", e.a.ID, ev.Seq)),
				Title: stepTitle(tool, args, ""), State: stState, Tool: tool,
				Detail: argsDetail(args), Result: result, StartedAt: nowMS() - dur, ElapsedMS: dur})
		}
		h.change(t, b, e, false, func() { e.a.CurrentStep = "" })
		return
	}
	// A new tool call: the previous one (if the agent never reported its end) is done.
	h.closeStep(t, e, "done", 0)
	args, preview := stepArgs(ev), ev.Str("preview")
	detail := argsDetail(args)
	if detail == "" {
		detail = truncate(preview, maxAgentStepBytes)
	}
	st := agentStep{StepID: firstNonEmpty(callID, fmt.Sprintf("%s-t%d", e.a.ID, ev.Seq)),
		Title: stepTitle(tool, args, preview), State: "running", Tool: tool, Detail: detail, StartedAt: nowMS()}
	e.cur = &st
	h.agentStepEvent(t, e, st)
	written := writtenPaths(tool, args, preview)
	h.change(t, b, e, false, func() {
		addLiveFiles(e, written) // live agent_updated {files}
		e.a.CurrentStep = st.Title
		if e.a.Status == agentQueued {
			e.a.Status = agentRunning
		}
		if e.a.StartedAt == nil {
			ms := nowMS()
			e.a.StartedAt = &ms
		}
	})
}

func (h *Handler) agentComplete(t *taskState, b *agentBook, e *agentEntry, ev hermes.Event) {
	raw := ev.Str("status")
	status := mapHermesStatus(raw)
	if !finalStatus(status) {
		status = agentDone
		if ev.Str("error") != "" {
			status = agentFailed
		}
	}
	if e.stopRequested && status != agentDone {
		status = agentStopped
	}
	b.applyMeta(e, ev, false)
	var files []agentFile
	seen := map[string]bool{}
	for _, p := range stringList(ev.Fields["files_read"]) {
		if !seen["r"+p] {
			seen["r"+p] = true
			files = append(files, agentFile{Path: p, Action: "read"})
		}
	}
	for _, p := range stringList(ev.Fields["files_written"]) {
		if !seen["w"+p] {
			seen["w"+p] = true
			files = append(files, agentFile{Path: p, Action: "written"})
			if e.reported == nil {
				e.reported = map[string]bool{}
			}
			e.reported[p] = true
		}
	}
	if len(files) > 0 {
		e.a.Files = mergeFiles(e.a.Files, files)
	}
	summary := truncate(firstNonEmpty(ev.Str("summary"), ev.Str("output_tail")), 16<<10)
	errMsg := ""
	if status == agentFailed {
		errMsg = truncate(firstNonEmpty(ev.Str("error"), ev.Str("failure_reason"), raw, "the agent failed"), 500)
	}
	h.finishAgent(t, b, e, status, summary, errMsg, ev.Str("error_code"), ev.Str("model"))
}

// reconcileWaiting puts a waiting subagent back to running once its approval is no longer open.
func (h *Handler) reconcileWaiting(t *taskState, b *agentBook) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	t.mu.Lock()
	open := map[string]bool{}
	for id := range t.approvals {
		open[id] = true
	}
	t.mu.Unlock()
	for _, id := range b.order {
		e := b.agents[id]
		if e.a.Status != agentWaiting || (e.a.PendingApproval != nil && open[*e.a.PendingApproval]) {
			continue
		}
		h.change(t, b, e, false, func() {
			e.a.Status = agentRunning
			e.a.PendingApproval = nil
		})
	}
}

// approvalAgentID is the agent_id an approval/clarify event carries ("" for the root agent).
func approvalAgentID(ev hermes.Event) string {
	if id := ev.Str("subagent_id"); agentIDRe.MatchString(id) {
		return id
	}
	return ""
}

// ---- capability ----

type agentsProbe struct {
	mu sync.Mutex
	at time.Time
	ok bool
}

var agentProbes sync.Map // *Handler -> *agentsProbe

// agentCaps announces CapAgents when the local agent serves the subagent routes. The answer is
// cached (10 min when present, 30 s when absent, so an agent update is picked up soon).
func (h *Handler) agentCaps() []string {
	if h.Agent == nil {
		return nil
	}
	v, _ := agentProbes.LoadOrStore(h, &agentsProbe{})
	p := v.(*agentsProbe)
	p.mu.Lock()
	defer p.mu.Unlock()
	ttl := 30 * time.Second
	if p.ok {
		ttl = 10 * time.Minute
	}
	if p.at.IsZero() || time.Since(p.at) > ttl {
		p.ok = h.Agent.ProbeSubagents(h.base())
		p.at = time.Now()
	}
	if p.ok {
		return []string{CapAgents}
	}
	return nil
}

// ---- hub -> node control ----

type agentAckErr struct {
	msg, code string
}

func (e *agentAckErr) Error() string { return e.msg }

func ackErr(code, msg string) error { return &agentAckErr{msg: msg, code: code} }

func (h *Handler) ackAgent(f Frame, err error, extra map[string]any) {
	var ae *agentAckErr
	if errors.As(err, &ae) && ae.code != "" {
		if extra == nil {
			extra = map[string]any{}
		}
		extra["code"] = ae.code
	}
	h.ack(f, err, extra)
}

// agentAPIErr maps a failed agent call to an ack error (section 5).
func agentAPIErr(err error, withAgent bool) error {
	var ae *hermes.APIError
	if !errors.As(err, &ae) {
		return errors.New("could not reach the agent")
	}
	switch {
	case ae.Code == CodeNotRunning || ae.Code == "run_not_found" || ae.Code == "run_not_accepting_steer":
		return ackErr(CodeNotRunning, "the run is no longer running")
	case ae.Status == http.StatusNotFound && withAgent:
		return ackErr(CodeAgentNotFound, "no such agent in this task")
	case ae.Status == http.StatusNotFound, ae.Status == http.StatusMethodNotAllowed, ae.Status == http.StatusNotImplemented:
		return ackErr(CodeNotSupported, "this server's agent cannot control subagents")
	case ae.Status == http.StatusConflict && ae.Code != "":
		return ackErr(ae.Code, firstNonEmpty(truncate(ae.Message, 200), ae.Code))
	case ae.Status == http.StatusConflict:
		return ackErr(CodeBusy, "the agent refused the request right now")
	}
	return errors.New(firstNonEmpty(truncate(ae.Message, 200), "the agent refused the request"))
}

func validateAgentControl(d *AgentControlData) error {
	switch d.Action {
	case "message", "pause", "resume", "stop", "retry":
		if !agentIDRe.MatchString(d.AgentID) {
			return errors.New("invalid agent_id")
		}
	case "list", "spawn", "pause_all", "resume_all", "stop_all":
	default:
		return errors.New("unknown agent action")
	}
	d.Goal = strings.TrimSpace(d.Goal)
	d.Name = strings.TrimSpace(d.Name)
	d.Role = strings.TrimSpace(d.Role)
	d.Model = strings.TrimSpace(d.Model)
	if d.Action == "spawn" && d.Goal == "" {
		return errors.New("goal is required")
	}
	switch {
	case utf8.RuneCountInString(d.Goal) > maxAgentGoal:
		return errors.New("goal is too long")
	case utf8.RuneCountInString(d.Name) > maxAgentName:
		return errors.New("name is too long")
	case utf8.RuneCountInString(d.Role) > maxAgentRole:
		return errors.New("role is too long")
	case utf8.RuneCountInString(d.Context) > maxAgentContext:
		return errors.New("context is too long")
	case d.Model != "" && !agentModelRe.MatchString(d.Model):
		return errors.New("invalid model")
	}
	if d.Action == "message" {
		d.Text = strings.TrimSpace(d.Text)
		if d.Text == "" {
			return errors.New("message text is empty")
		}
		d.Text = truncate(d.Text, maxSteerBytes)
	}
	return nil
}

func (h *Handler) handleAgentControl(f Frame) {
	var d AgentControlData
	if err := json.Unmarshal(f.Data, &d); err != nil || d.TaskID == "" {
		h.ack(f, errors.New("invalid agent_control payload"), nil)
		return
	}
	if err := validateAgentControl(&d); err != nil {
		h.ack(f, err, nil)
		return
	}
	t := h.getTask(d.TaskID)
	if t == nil {
		h.ack(f, errors.New("task is not running on this node"), map[string]any{"code": CodeNotRunning})
		return
	}
	runID := h.waitRunID(t, steerAdmitWait)
	if runID == "" {
		h.ack(f, errors.New("the run is not ready yet"), map[string]any{"code": CodeBusy})
		return
	}
	if h.Agent == nil {
		h.ack(f, errors.New("no agent on this node"), map[string]any{"code": CodeNotSupported})
		return
	}
	b := h.agentBook(t, true)
	if h.getTask(d.TaskID) != t {
		// The run ended (dropTask) while this control waited: do not keep a book for it.
		forgetAgents(t)
		h.ack(f, errors.New("task is not running on this node"), map[string]any{"code": CodeNotRunning})
		return
	}
	ctx, cancel := context.WithTimeout(h.base(), agentControlWait)
	defer cancel()
	switch d.Action {
	case "list":
		h.agentList(ctx, f, t, b, runID)
	case "spawn", "retry":
		h.agentSpawn(ctx, f, t, b, runID, d)
	case "message":
		h.agentMessage(ctx, f, t, b, runID, d)
	case "pause", "resume", "stop":
		h.agentOne(ctx, f, t, b, runID, d)
	default:
		h.agentAll(ctx, f, t, b, runID, d)
	}
}

// precheck refuses controls on a final agent the book knows (b.mu held).
func precheck(b *agentBook, d AgentControlData) error {
	e := b.agents[d.AgentID]
	if e == nil || b.closed {
		return nil
	}
	if d.Action == "retry" {
		if !finalStatus(e.a.Status) {
			return ackErr(CodeAgentRunning, "the agent is still running")
		}
		return nil
	}
	if finalStatus(e.a.Status) {
		return ackErr(CodeAgentFinished, "the agent has finished")
	}
	return nil
}

func (h *Handler) agentList(ctx context.Context, f Frame, t *taskState, b *agentBook, runID string) {
	l, err := h.Agent.ListSubagents(ctx, runID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil && len(b.order) == 0 {
		h.ackAgent(f, agentAPIErr(err, false), nil)
		return
	}
	if err == nil && !b.closed {
		b.allPaused = l.AllPaused
		rows := append([]hermes.SubagentInfo{}, l.Subagents...)
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].StartedAt < rows[j].StartedAt })
		for _, info := range rows {
			e, created := b.upsert(t, info.SubagentID)
			if e == nil {
				continue
			}
			if created {
				h.change(t, b, e, true, func() { fillFromInfo(e, info, true) })
				continue
			}
			// The book wins for display fields; the agent's list for steer and pause state.
			h.change(t, b, e, false, func() {
				if info.AcceptingSteer != nil {
					e.acceptingSteer = *info.AcceptingSteer
				}
				if !finalStatus(e.a.Status) && e.a.Status != agentWaiting {
					if info.Paused {
						e.a.Status = agentPaused
						if mapHermesStatus(info.Status) == agentQueued {
							e.a.Status = agentQueued
						}
					} else if e.a.Status == agentPaused && mapHermesStatus(info.Status) == agentRunning {
						e.a.Status = agentRunning
					}
				}
			})
		}
	}
	list := make([]json.RawMessage, 0, len(b.order))
	for _, id := range b.order {
		// 64 agents x a 64 KB output tail would pass the hub's 8 MiB frame limit and drop the
		// connection; the hub keeps only a 4000-character tail anyway.
		a := b.agents[id].snapshot(true)
		a.Output = tailString(a.Output, maxAgentListOutput)
		raw, _ := json.Marshal(a)
		list = append(list, raw)
	}
	h.ack(f, nil, map[string]any{"agents": list, "all_paused": b.allPaused})
}

func (h *Handler) agentSpawn(ctx context.Context, f Frame, t *taskState, b *agentBook, runID string, d AgentControlData) {
	req := hermes.SpawnSubagentRequest{Goal: d.Goal, Name: d.Name, Role: d.Role, Model: d.Model, Context: d.Context}
	attempt := 1
	if d.Action == "retry" {
		b.mu.Lock()
		err := precheck(b, d)
		if old := b.agents[d.AgentID]; old != nil {
			if req.Goal == "" {
				req.Goal = old.a.Goal
			}
			if req.Role == "" {
				req.Role = old.a.Role
			}
			attempt = old.a.Attempt + 1
		}
		b.mu.Unlock()
		if err != nil {
			h.ackAgent(f, err, nil)
			return
		}
		req.RetryOf = d.AgentID
		req.Name = ""
	}
	rep, err := h.Agent.SpawnSubagent(ctx, runID, req)
	if err != nil {
		h.ackAgent(f, agentAPIErr(err, d.Action == "retry"), nil)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		h.ack(f, errors.New("the run is no longer running"), map[string]any{"code": CodeNotRunning})
		return
	}
	e, created := b.upsert(t, rep.SubagentID)
	if e == nil {
		h.ack(f, errors.New("too many agents in this task"), map[string]any{"code": CodeLimit})
		return
	}
	h.change(t, b, e, created, func() {
		e.a.UserSpawned = true
		if created {
			if n := firstNonEmpty(d.Name, strings.TrimSpace(rep.Name)); n != "" && d.Action == "spawn" {
				e.a.Name = truncateRunes(n, maxAgentName)
			}
			e.a.Attempt = attempt
		}
		if e.a.Goal == "" {
			e.a.Goal = firstNonEmpty(rep.Goal, req.Goal)
		}
		if e.a.Model == "" {
			e.a.Model = firstNonEmpty(rep.Model, req.Model)
		}
		if e.a.Role == "" {
			e.a.Role = firstNonEmpty(rep.Role, req.Role)
		}
		if d.Action == "retry" && e.a.RetryOf == nil {
			e.a.RetryOf = strPtr(d.AgentID)
			e.a.Attempt = attempt
		}
	})
	if d.Action == "retry" {
		if old := b.agents[d.AgentID]; old != nil {
			h.agentNote(t, old, "system", "Retried as "+e.a.Name)
		}
	}
	h.ack(f, nil, map[string]any{"agent": e.raw(false)})
}

func (h *Handler) agentMessage(ctx context.Context, f Frame, t *taskState, b *agentBook, runID string, d AgentControlData) {
	b.mu.Lock()
	err := precheck(b, d)
	b.mu.Unlock()
	if err != nil {
		h.ackAgent(f, err, nil)
		return
	}
	status, err := h.Agent.SteerSubagent(ctx, runID, d.AgentID, d.Text)
	if err != nil {
		h.ackAgent(f, agentAPIErr(err, true), nil)
		return
	}
	if status == "queued" {
		b.mu.Lock()
		if e, created := b.upsert(t, d.AgentID); e != nil && !b.closed {
			if created {
				h.agentSpawned(t, e)
			}
			h.agentNote(t, e, "user", d.Text)
		}
		b.mu.Unlock()
	}
	h.ack(f, nil, map[string]any{"status": status})
}

var agentNotes = map[string]string{"pause": "Paused by you", "resume": "Resumed by you", "stop": "Stopped by you"}

func (h *Handler) agentOne(ctx context.Context, f Frame, t *taskState, b *agentBook, runID string, d AgentControlData) {
	b.mu.Lock()
	err := precheck(b, d)
	if err == nil && d.Action == "stop" {
		if e := b.agents[d.AgentID]; e != nil {
			e.stopRequested = true
		}
	}
	b.mu.Unlock()
	if err != nil {
		h.ackAgent(f, err, nil)
		return
	}
	if err := h.Agent.SubagentControl(ctx, runID, d.AgentID, d.Action); err != nil {
		h.ackAgent(f, agentAPIErr(err, true), nil)
		return
	}
	b.mu.Lock()
	if e := b.agents[d.AgentID]; e != nil && !b.closed {
		h.agentNote(t, e, "system", agentNotes[d.Action])
	}
	b.mu.Unlock()
	h.ack(f, nil, nil)
}

func (h *Handler) agentAll(ctx context.Context, f Frame, t *taskState, b *agentBook, runID string, d AgentControlData) {
	verb := strings.ReplaceAll(d.Action, "_", "-")
	if d.Action == "stop_all" {
		b.mu.Lock()
		for _, e := range b.agents {
			if !finalStatus(e.a.Status) {
				e.stopRequested = true
			}
		}
		b.mu.Unlock()
	}
	if err := h.Agent.SubagentsAll(ctx, runID, verb); err != nil {
		h.ackAgent(f, agentAPIErr(err, false), nil)
		return
	}
	b.mu.Lock()
	switch d.Action {
	case "pause_all":
		b.allPaused = true
	case "resume_all":
		b.allPaused = false
	}
	paused := b.allPaused
	b.mu.Unlock()
	h.ack(f, nil, map[string]any{"all_paused": paused})
}

// ---- small helpers ----

// tailString keeps the last max bytes of s on a rune boundary.
func tailString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[len(s)-max:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return s
}

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n]))
	}
	return s
}
