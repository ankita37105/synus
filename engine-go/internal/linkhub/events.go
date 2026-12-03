package linkhub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/orch/botrun"
	"github.com/synus/hub/internal/usererr"
	"github.com/synus/hub/internal/wire"
)

const (
	maxEventPayload  = 1 << 20 // 1 MiB per node event
	maxSchedules     = 200
	maxMessageBytes  = 512 << 10
	maxDelegateFrame = 64 << 10
	maxSummaryChars  = 2048
	resourceEvery    = 10 * time.Second
)

var msgIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (h *Hub) dispatch(c *conn, f wire.Frame) {
	ctx := h.bgCtx
	switch f.Type {
	case wire.FrameAck:
		var a Ack
		if err := json.Unmarshal(f.Data, &a); err != nil || a.RefID == "" {
			return
		}
		a.Raw = f.Data
		c.resolveAck(a)
	case wire.FrameEvent:
		h.handleEvent(ctx, c, f.Data)
	case wire.FrameHello:
		h.handleHello(ctx, c, f.Data)
	case wire.FrameDelegate:
		if x := h.hdl(); x != nil && len(f.Data) <= maxDelegateFrame {
			x.Delegate(ctx, c.userID, c.nodeID, f.ID, f.Data)
		} else {
			log.Printf("linkhub: node %s sent a delegate frame that was dropped", c.nodeID)
		}
	case wire.FrameResources:
		h.handleResources(ctx, c, f.Data)
	case wire.FrameSchedules:
		h.handleSchedules(ctx, c, f.Data)
	case wire.FrameScheduleRun:
		h.handleScheduleRun(ctx, c, f) // schedules.go
	case wire.FramePong:
		// Any inbound frame already reset the idle timer.
	default:
		log.Printf("linkhub: node %s sent unknown frame type %q", c.nodeID, f.Type)
	}
}

type helloIn struct {
	NodeID       string          `json:"node_id"`
	AgentVersion string          `json:"agent_version"`
	LinkVersion  string          `json:"link_version"`
	Arch         string          `json:"arch"`
	RawResources json.RawMessage `json:"resources"`
	// v3.3 (wire.HelloData); stored and reconciled by U08.
	UpdateFailed map[string]string `json:"update_failed"`
	Protocol     int               `json:"protocol"`
	Caps         []string          `json:"caps"`
	ActiveTasks  []string          `json:"active_tasks"`
	// HostSHA is the installer version the node runs (cap host_update_gate; "" = unknown).
	HostSHA string `json:"host_sha"`
}

type resIn struct {
	CPUPct      float64 `json:"cpu_pct"`
	MemUsedMB   int64   `json:"mem_used_mb"`
	MemTotalMB  int64   `json:"mem_total_mb"`
	DiskUsedGB  float64 `json:"disk_used_gb"`
	DiskTotalGB float64 `json:"disk_total_gb"`
	// v3.3: agent health; nil AgentOK = not reported (older link).
	AgentOK *bool `json:"agent_ok"`
	// v1.1 scale round (contract 6.1): run/helper load; nil = older link.
	Capacity *contracts.NodeCapacity `json:"capacity"`
}

// capacity clamps a reported capacity to sane bounds (a link must not claim absurd numbers
// to attract or repel work).
func (r resIn) capacity() (contracts.NodeCapacity, bool) {
	if r.Capacity == nil {
		return contracts.NodeCapacity{}, false
	}
	b := func(v int) int { return min(max(v, 0), maxCapacityCount) }
	c := *r.Capacity
	return contracts.NodeCapacity{
		MaxRuns: b(c.MaxRuns), Running: b(c.Running), Queued: b(c.Queued),
		MaxHelpers: b(c.MaxHelpers), HelpersRunning: b(c.HelpersRunning),
	}, true
}

// maxCapacityCount bounds each heartbeat capacity count.
const maxCapacityCount = 1 << 16

func (r resIn) res() contracts.NodeResources {
	return contracts.NodeResources{
		CPUPct: r.CPUPct, MemUsedMB: r.MemUsedMB, MemTotalMB: r.MemTotalMB,
		DiskUsedGB: r.DiskUsedGB, DiskTotalGB: r.DiskTotalGB,
	}
}

// reconcileGrace protects tasks that were only just handed to a node: a hello
// that races the run frame must not fail them.
var reconcileGrace = 30 * time.Second

func (h *Hub) handleHello(ctx context.Context, c *conn, data json.RawMessage) {
	c.mu.Lock()
	if !c.lastHello.IsZero() && time.Since(c.lastHello) < helloEvery {
		c.mu.Unlock()
		return // a flood of hellos must not cost a DB write and a goroutine each
	}
	c.lastHello = time.Now()
	c.mu.Unlock()
	var in helloIn
	if err := json.Unmarshal(data, &in); err != nil {
		return
	}
	if in.NodeID != "" && in.NodeID != c.nodeID {
		log.Printf("linkhub: hello from %s claims node_id %q; ignoring claim", c.nodeID, in.NodeID)
	}
	now := time.Now().UTC()
	p := contracts.NodePatch{LastSeen: &now}
	if v := clip(in.AgentVersion, 64); v != "" {
		p.AgentVersion = &v
	}
	if len(in.RawResources) > 0 {
		var r resIn
		if json.Unmarshal(in.RawResources, &r) == nil {
			rr := r.res()
			p.Resources = &rr
			p.AgentOK = r.AgentOK
			if capa, ok := r.capacity(); ok {
				h.setCapacity(c, capa)
			}
		}
	}
	if v := clip(in.LinkVersion, 64); v != "" {
		p.LinkVersion = &v
	}
	if v := clip(in.Arch, 16); v != "" {
		p.Arch = &v
	}
	// A link that speaks protocol >= 2 always reports its failed versions and
	// capabilities (empty clears); an older link leaves the stored values alone.
	if in.UpdateFailed != nil || in.Protocol >= 2 {
		uf := make(map[string]string, len(in.UpdateFailed))
		for k, v := range in.UpdateFailed {
			if k = clip(k, 32); k != "" {
				uf[k] = clip(v, 64)
			}
		}
		p.UpdateFailed = &uf
	}
	if in.Caps != nil || in.Protocol >= 2 {
		caps := make([]string, 0, len(in.Caps))
		for _, cp := range in.Caps {
			if cp = clip(cp, 32); cp != "" && len(caps) < 64 {
				caps = append(caps, cp)
			}
		}
		p.Caps = &caps
	}
	n, err := h.st.GetNode(ctx, c.userID, c.nodeID)
	if err != nil {
		return
	}
	// An `updating` node stays so until the update scheduler finishes the job
	// (it writes online or offline); only an offline node comes back here.
	if n.Status == contracts.NodeStatusOffline {
		on := contracts.NodeStatusOnline
		p.Status = &on
	}
	if _, err := h.st.UpdateNode(ctx, c.userID, c.nodeID, p); err != nil {
		return
	}
	if p.Status != nil {
		h.EmitNodeStatus(ctx, c.userID, c.nodeID, "", "")
	}
	// Only a link that sent the field (running task ids, possibly empty) is
	// reconciled: an old link omits it and must never have its tasks failed.
	if wire.HasCap(in.Caps, wire.CapReattach) && in.ActiveTasks != nil {
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			h.reconcileActive(c.userID, c.nodeID, in.ActiveTasks)
		}()
	}
	if hook := h.helloHook.Load(); hook != nil {
		// The node row (update_failed included) is stored above, so a hook
		// such as the updates scheduler's Hello reads the fresh values.
		info := HelloInfo{
			AgentVersion: clip(in.AgentVersion, 64), LinkVersion: clip(in.LinkVersion, 64), Arch: clip(in.Arch, 16),
			Protocol: in.Protocol, Caps: in.Caps, UpdateFailed: in.UpdateFailed, HostSHA: clip(in.HostSHA, 64),
		}
		uid, nid := c.userID, c.nodeID
		h.bg.Add(1)
		go func() {
			defer h.bg.Done()
			(*hook)(uid, nid, info)
		}()
	}
}

func (h *Hub) handleResources(ctx context.Context, c *conn, data json.RawMessage) {
	var r resIn
	if err := json.Unmarshal(data, &r); err != nil {
		return
	}
	// Capacity is in-memory and changes with every run, so it is kept from every heartbeat;
	// only the store write below is throttled.
	if capa, ok := r.capacity(); ok {
		h.setCapacity(c, capa)
	}
	c.mu.Lock()
	if time.Since(c.lastRes) < resourceEvery {
		c.mu.Unlock()
		return
	}
	c.lastRes = time.Now()
	c.mu.Unlock()
	rr := r.res()
	now := time.Now().UTC()
	_, _ = h.st.UpdateNode(ctx, c.userID, c.nodeID, contracts.NodePatch{Resources: &rr, LastSeen: &now, AgentOK: r.AgentOK})
}

type schedIn struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Cron       string          `json:"cron"`
	Enabled    bool            `json:"enabled"`
	NextRun    json.RawMessage `json:"next_run"`
	LastStatus string          `json:"last_status"`
}

func (h *Hub) handleSchedules(ctx context.Context, c *conn, data json.RawMessage) {
	var in struct {
		Schedules []schedIn `json:"schedules"`
	}
	if err := json.Unmarshal(data, &in); err != nil {
		return
	}
	if len(in.Schedules) > maxSchedules {
		in.Schedules = in.Schedules[:maxSchedules]
	}
	out := make([]contracts.Schedule, 0, len(in.Schedules))
	for _, s := range in.Schedules {
		if s.ID == "" || len(s.ID) > 128 {
			continue
		}
		out = append(out, contracts.Schedule{
			ID: s.ID, UserID: c.userID, NodeID: c.nodeID, Name: clip(s.Name, 200), Cron: clip(s.Cron, 100),
			Enabled: s.Enabled, NextRun: parseTime(s.NextRun), LastStatus: clip(s.LastStatus, 200),
		})
	}
	if err := h.st.ReplaceSchedules(ctx, c.userID, c.nodeID, out); err != nil {
		log.Printf("linkhub: store schedules of %s: %v", c.nodeID, err)
	}
}

// parseTime accepts unix seconds/milliseconds or an RFC3339 string; zero when unknown.
func parseTime(raw json.RawMessage) time.Time {
	if len(raw) == 0 || string(raw) == "null" {
		return time.Time{}
	}
	var n float64
	if json.Unmarshal(raw, &n) == nil {
		if n <= 0 {
			return time.Time{}
		}
		if n > 1e12 {
			n /= 1000
		}
		return time.Unix(int64(n), 0).UTC()
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// ---- node events ----

type eventIn struct {
	TaskID  string          `json:"task_id"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

func (h *Hub) handleEvent(ctx context.Context, c *conn, data json.RawMessage) {
	var in eventIn
	if err := json.Unmarshal(data, &in); err != nil || in.TaskID == "" {
		return
	}
	if in.Kind == wire.KindStepOutput {
		h.handleStepOutput(ctx, c, in) // liveout.go: ephemeral, never stored
		return
	}
	var task contracts.Task
	var err error
	if in.Kind == wire.KindDelta {
		task, err = h.deltaTask(ctx, c, in.TaskID) // hot path: cached lookup
	} else {
		if in.Kind == wire.KindTaskUpdate {
			c.forgetTask(in.TaskID)
		}
		task, err = h.st.GetTask(ctx, c.userID, in.TaskID)
	}
	if err != nil || task.NodeID != c.nodeID {
		// Unknown task, or a node reporting on a task it was never given.
		log.Printf("linkhub: node %s sent event for foreign/unknown task; dropped", c.nodeID)
		return
	}
	if len(in.Payload) > maxEventPayload {
		log.Printf("linkhub: node %s sent oversized %s event (%d bytes); dropped", c.nodeID, in.Kind, len(in.Payload))
		h.flushDeltas(ctx, c)
		h.Emit(ctx, c.userID, task.ThreadID, wire.KindDelta, map[string]any{
			"task_id": task.ID, "message_id": "notice-" + task.ID,
			"text": "\n\n[Synus: the server sent a " + clip(in.Kind, 32) + " that was too large to show, so it was skipped.]\n\n",
		})
		return
	}
	if in.Kind == wire.KindDelta {
		h.queueDelta(ctx, c, task, in.Payload)
		return
	}
	h.flushDeltas(ctx, c)                       // keep the stored order: pending text goes before this event
	noteStepEvent(task.ID, in.Kind, in.Payload) // memory_hook.go: was this run more than a Q&A?
	switch in.Kind {
	case wire.KindSubagentDelta, wire.KindApproval, wire.KindClarify:
		h.relayEvent(ctx, c, task, in.Kind, in.Payload)
	case wire.KindAgentSpawned, wire.KindAgentUpdated, wire.KindAgentStep, wire.KindAgentMessage, wire.KindAgentFinished:
		h.relayEvent(ctx, c, task, in.Kind, in.Payload) // agents.go: agent panel
		h.noteAgentEvent(task.ID, in.Kind, in.Payload)
		if in.Kind == wire.KindAgentFinished {
			h.noteToolSignal(ctx, c.userID, task, in.Payload) // agents.go: Auto trust marks
		}
	case wire.KindFile:
		h.handleFileEvent(ctx, c, task, in.Payload) // files.go
	case wire.KindStep:
		h.relayEvent(ctx, c, task, in.Kind, in.Payload)
		var s struct {
			State string `json:"state"`
		}
		if json.Unmarshal(in.Payload, &s) == nil && s.State == "done" && !contracts.TaskTerminal(task.Status) {
			n := task.StepsDone + 1
			_, _ = h.st.UpdateTask(ctx, c.userID, task.ID, contracts.TaskPatch{StepsDone: &n})
		}
	case wire.KindTaskUpdate:
		h.applyTaskUpdate(ctx, c, task, in.Payload)
	case wire.KindMessage:
		h.storeMessage(ctx, c, task, in.Payload)
	case wire.KindTaskSummary:
		h.storeSummary(ctx, c, task, in.Payload)
	case wire.KindSteerRead:
		h.handleSteerRead(ctx, c, task, in.Payload)
	case wire.KindMissionReport: // autonomy contract 1: consumed by orch/mission.go, then relayed
		// Only a mission cycle task may report (orch.IsMissionTask: a scheduled
		// cycle or the user-message turn that started/continued the mission); the
		// handler says whether it took the report, and an ignored one is not
		// shown either (any other run could otherwise fake mission state).
		if x, ok := h.hdl().(interface {
			MissionReport(context.Context, string, contracts.Task, json.RawMessage) bool
		}); ok && x.MissionReport(ctx, c.userID, task, in.Payload) {
			h.relayEvent(ctx, c, task, in.Kind, in.Payload)
			h.memorizeReport(ctx, c.userID, task, in.Payload) // shared memory (memory_hook.go)
		}
	case wire.KindRoutineReport: // Phase 2: the agent ran `synus-routine quiet`; consumed by orch/routine.go
		if x, ok := h.hdl().(interface {
			RoutineReport(context.Context, string, contracts.Task, json.RawMessage)
		}); ok {
			x.RoutineReport(ctx, c.userID, task, in.Payload)
		}
	default:
		log.Printf("linkhub: node %s sent unknown event kind %q", c.nodeID, in.Kind)
	}
}

// relayEvent persists a streaming event unchanged except that task_id is forced to
// the hub's own task id.
func (h *Hub) relayEvent(ctx context.Context, c *conn, task contracts.Task, kind string, payload json.RawMessage) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(payload, &m); err != nil || m == nil {
		return
	}
	id, _ := json.Marshal(task.ID)
	m["task_id"] = id
	switch kind {
	case wire.KindAgentSpawned, wire.KindAgentUpdated, wire.KindAgentFinished:
		usererr.ScrubAgentFields(m) // the browser never sees a raw model/provider error
	}
	if kind == wire.KindApproval {
		h.notePrivileged(task.ID, m)
	}
	h.Emit(ctx, c.userID, task.ThreadID, kind, m)
}

func (h *Hub) applyTaskUpdate(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	// The node sends PARTIAL task objects; only the fields present are merged.
	var in struct {
		Status     string          `json:"status"`
		StepsDone  *int            `json:"steps_done"`
		Error      string          `json:"error"`
		Model      string          `json:"model"`
		FinishedAt json.RawMessage `json:"finished_at"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return
	}
	var p contracts.TaskPatch
	switch in.Status {
	case "":
	case contracts.TaskQueued, contracts.TaskRunning, contracts.TaskWaiting,
		contracts.TaskDone, contracts.TaskFailed, contracts.TaskStopped:
		p.Status = &in.Status
	default:
		return
	}
	if in.StepsDone != nil && *in.StepsDone > task.StepsDone && *in.StepsDone < 1_000_000 {
		p.StepsDone = in.StepsDone
	}
	if in.Error != "" {
		e := clip(in.Error, 2000)
		p.Error = &e
	}
	if contracts.TaskTerminal(in.Status) {
		// Trust the hub clock; a node-supplied time is only used if it parses and is not in the future.
		ft := time.Now().UTC()
		if t := parseTime(in.FinishedAt); !t.IsZero() && t.Before(ft) {
			ft = t
		}
		p.FinishedAt = &ft
	}
	if in.Model != "" && task.Model == "" {
		m := clip(in.Model, 200)
		p.Model = &m
	}
	t, err := h.st.UpdateTask(ctx, c.userID, task.ID, p)
	if err != nil {
		if !errors.Is(err, contracts.ErrInvalidTransition) {
			log.Printf("linkhub: update task %s: %v", task.ID, err)
		}
		return
	}
	h.Emit(ctx, c.userID, t.ThreadID, wire.KindTaskUpdate, wire.TaskOf(t))
	if contracts.TaskTerminal(t.Status) && !contracts.TaskTerminal(task.Status) {
		runTools.forget(t.ID) // memory_hook.go: the summary and report came before this update
		if x := h.hdl(); x != nil {
			x.TaskFinished(ctx, c.userID, t)
			if mx, ok := x.(interface { // missions: orch/mission.go
				MissionTaskFinished(context.Context, string, contracts.Task)
			}); ok {
				mx.MissionTaskFinished(ctx, c.userID, t)
			}
		}
	}
}

func (h *Hub) storeMessage(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	var in struct {
		ID      string `json:"id"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || len(in.Content) > maxMessageBytes {
		return
	}
	if strings.TrimSpace(in.Content) == "" {
		// A blank assistant message is a model that returned nothing; saving it
		// would show an empty bubble and poison later history.
		log.Printf("linkhub: node %s sent an empty assistant message for task %s; dropped", c.nodeID, task.ID)
		return
	}
	id := in.ID
	if !msgIDPattern.MatchString(id) {
		id = randomUUID()
	}
	// A node may only (re)write assistant messages of its own task: refuse an id
	// that already names some other message in the thread.
	existing, err := h.st.ListMessages(ctx, c.userID, task.ThreadID)
	if err != nil {
		return
	}
	for _, m := range existing {
		if m.ID == id && (m.Role != "assistant" || m.TaskID != task.ID) {
			log.Printf("linkhub: node %s tried to overwrite message %s; dropped", c.nodeID, id)
			return
		}
	}
	if task.ParentTaskID != "" {
		// A delegated child reports through task_summary / delegate_result; its
		// output does not become part of the parent thread's history.
		return
	}
	m := contracts.Message{ID: id, ThreadID: task.ThreadID, Role: "assistant", Content: in.Content, TaskID: task.ID, CreatedAt: time.Now().UTC(),
		AuthorKind: contracts.AuthorBot, AuthorBotID: task.BotID}
	if err := h.st.SaveMessage(ctx, c.userID, m); err != nil {
		log.Printf("linkhub: save assistant message: %v", err)
		return
	}
	botrun.SetPreview(ctx, h.st, c.userID, task.ThreadID, m.Content)
	h.Emit(ctx, c.userID, task.ThreadID, wire.KindMessage, wire.MessageOf(m))
	if x := h.hdl(); x != nil {
		x.MessageSaved(ctx, c.userID, m)
	}
}

// storeSummary keeps the node's task_summary (<= 2 KB) and lets the handler index it.
func (h *Hub) storeSummary(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	var in wire.TaskSummaryData
	if err := json.Unmarshal(payload, &in); err != nil {
		return
	}
	summary := clip(in.Summary, maxSummaryChars)
	if summary == "" {
		return
	}
	t, err := h.st.SetTaskSummary(ctx, c.userID, task.ID, summary)
	if err != nil {
		log.Printf("linkhub: store summary of %s: %v", task.ID, err)
		return
	}
	h.Emit(ctx, c.userID, t.ThreadID, wire.KindTaskUpdate, wire.TaskOf(t))
	if x := h.hdl(); x != nil {
		x.TaskSummary(ctx, c.userID, t)
	}
	h.memorize(ctx, c.userID, t, "task_summary", "result", summary) // shared memory (memory_hook.go)
}

// helloEvery bounds how often one connection's hello frames are processed.
var helloEvery = 10 * time.Second

// ---- delta coalescing ----

const (
	maxPendingDelta = 16 << 10 // flush a message's pending text once it reaches this size
	maxPendingKeys  = 512      // pending (task, message) buffers per connection
)

// deltaFlushEvery is how long streamed text may wait before it is persisted.
// One sync-log row then carries many tokens instead of one row per delta.
var deltaFlushEvery = 100 * time.Millisecond

// deltaSeq orders pending buffers so a flush persists them in arrival order.
var deltaSeq atomic.Uint64

const (
	taskCacheTTL = 30 * time.Second
	taskCacheMax = 256
)

type cachedTask struct {
	task contracts.Task
	at   time.Time
}

// deltaTask returns the task for a streamed-text event. Deltas only need the
// immutable ownership fields (node, thread), so the lookup is cached per
// connection instead of hitting the store once per token. Every other event
// kind reads the task fresh, and a task_update drops the entry.
func (h *Hub) deltaTask(ctx context.Context, c *conn, id string) (contracts.Task, error) {
	c.dmu.Lock()
	e, ok := c.tcache[id]
	c.dmu.Unlock()
	if ok && time.Since(e.at) < taskCacheTTL {
		return e.task, nil
	}
	t, err := h.st.GetTask(ctx, c.userID, id)
	if err != nil {
		return t, err
	}
	c.dmu.Lock()
	if c.tcache == nil || len(c.tcache) >= taskCacheMax {
		c.tcache = map[string]cachedTask{}
	}
	c.tcache[id] = cachedTask{task: t, at: time.Now()}
	c.dmu.Unlock()
	return t, nil
}

func (c *conn) forgetTask(id string) {
	c.dmu.Lock()
	delete(c.tcache, id)
	c.dmu.Unlock()
}

type pendingDelta struct {
	seq   uint64
	task  contracts.Task
	m     map[string]json.RawMessage
	text  strings.Builder
	reset bool
}

// queueDelta merges a streamed-text event into the connection's pending buffer
// for the same task and message; it is persisted by flushDeltas.
func (h *Hub) queueDelta(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(payload, &m); err != nil || m == nil {
		return
	}
	var d struct {
		MessageID string `json:"message_id"`
		Text      string `json:"text"`
		Reset     bool   `json:"reset"`
	}
	if err := json.Unmarshal(payload, &d); err != nil {
		return
	}
	key := task.ID + "\x00" + d.MessageID
	c.dmu.Lock()
	if c.pend == nil {
		c.pend = map[string]*pendingDelta{}
	}
	p := c.pend[key]
	if p == nil || d.Reset {
		p = &pendingDelta{seq: deltaSeq.Add(1), task: task, m: m, reset: d.Reset}
		c.pend[key] = p
	}
	p.text.WriteString(d.Text)
	full := p.text.Len() >= maxPendingDelta || len(c.pend) >= maxPendingKeys
	arm := !full && c.dtimer == nil
	if arm {
		c.dtimer = time.AfterFunc(deltaFlushEvery, func() { h.flushDeltas(h.bgCtx, c) })
	}
	c.dmu.Unlock()
	if full {
		h.flushDeltas(ctx, c)
	}
}

// flushDeltas persists every pending delta of the connection, one event each.
func (h *Hub) flushDeltas(ctx context.Context, c *conn) {
	c.fmu.Lock() // a timer flush must finish emitting before the next event is stored
	defer c.fmu.Unlock()
	c.dmu.Lock()
	pend := c.pend
	c.pend = nil
	if c.dtimer != nil {
		c.dtimer.Stop()
		c.dtimer = nil
	}
	c.dmu.Unlock()
	ordered := make([]*pendingDelta, 0, len(pend))
	for _, p := range pend {
		ordered = append(ordered, p)
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].seq < ordered[j].seq })
	for _, p := range ordered {
		text, _ := json.Marshal(p.text.String())
		p.m["text"] = text
		if p.reset {
			p.m["reset"] = json.RawMessage("true")
		}
		id, _ := json.Marshal(p.task.ID)
		p.m["task_id"] = id
		h.Emit(ctx, c.userID, p.task.ThreadID, wire.KindDelta, p.m)
	}
}

// reconcileActive fails the node's tasks the hub still counts as in flight but
// the node no longer runs (hello.active_tasks is authoritative with CapReattach).
// Tasks handed over moments ago are left alone.
func (h *Hub) reconcileActive(userID, nodeID string, active []string) {
	has := make(map[string]bool, len(active))
	for _, id := range active {
		has[id] = true
	}
	h.stopFinishedActive(userID, nodeID, active)
	h.failNodeTasksWhere(userID, nodeID, "the server restarted and lost this run", func(t contracts.Task) bool {
		return !has[t.ID] && time.Since(t.StartedAt) > reconcileGrace
	})
}

// stopFinishedActive tells the node to stop runs it lists that the hub already
// finished (done, failed or stopped), e.g. failed while the node was offline.
func (h *Hub) stopFinishedActive(userID, nodeID string, active []string) {
	ctx, cancel := context.WithTimeout(h.bgCtx, 30*time.Second)
	defer cancel()
	for i, id := range active {
		if i >= 256 {
			break
		}
		t, err := h.st.GetTask(ctx, userID, id)
		if err != nil || t.NodeID != nodeID || !contracts.TaskTerminal(t.Status) {
			continue
		}
		log.Printf("linkhub: node %s still runs finished task %s (%s); stopping it", nodeID, id, t.Status)
		_ = h.Send(ctx, nodeID, wire.FrameStop, wire.StopData{TaskID: id})
	}
}

// maxSteerReadIDs bounds one steer_read event.
const maxSteerReadIDs = 64

// handleSteerRead marks the user messages the agent read mid-run. The task was
// already checked to belong to this node and user; the store only marks unread
// user-role messages of that task in that task's thread, so a node cannot touch
// any other message.
func (h *Hub) handleSteerRead(ctx context.Context, c *conn, task contracts.Task, payload json.RawMessage) {
	var in struct {
		MessageIDs []string        `json:"message_ids"`
		At         json.RawMessage `json:"at"`
	}
	if err := json.Unmarshal(payload, &in); err != nil || len(in.MessageIDs) == 0 {
		return
	}
	if len(in.MessageIDs) > maxSteerReadIDs {
		in.MessageIDs = in.MessageIDs[:maxSteerReadIDs]
	}
	at := time.Now().UTC()
	if t := parseTime(in.At); !t.IsZero() && t.Before(at) && at.Sub(t) < 24*time.Hour {
		at = t // the agent's own clock, unless it is in the future or stale
	}
	marked, err := h.st.MarkMessagesRead(ctx, c.userID, task.ThreadID, task.ID, in.MessageIDs, at)
	if err != nil {
		log.Printf("linkhub: mark messages read: %v", err)
		return
	}
	if len(marked) == 0 {
		return
	}
	h.Emit(ctx, c.userID, task.ThreadID, wire.KindMessageRead, map[string]any{
		"task_id": task.ID, "thread_id": task.ThreadID, "message_ids": marked, "read_at": at.Unix(),
	})
}
