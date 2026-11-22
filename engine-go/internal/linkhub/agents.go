package linkhub

import (
	"container/list"
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// AgentBook keeps, in memory only, the latest SubAgent snapshot of every
// subagent of a node task (docs/agent-panel-contract.md section 4.2). It is
// rebuilt from the agent_* events the link sends; after a hub restart the
// HTTP layer refills it from the node (agent_control list). Steps and the
// streamed output are not kept here: the sync log replay carries those.
//
// The Hub struct belongs to hub.go, so the book of each Hub lives in a
// package-level map keyed by the Hub pointer (like other per-instance state).

const (
	agentBookMaxPerTask = 256 // helpers per task (contract 6.2)
	agentBookMaxTasks   = 2000
	agentBookKeepDone   = 24 * time.Hour
	agentBookMaxBytes   = 64 << 20 // total snapshot bytes across all tasks
	agentSnapshotMax    = 16 << 10 // one agent snapshot
	agentTextFieldMax   = 4000     // runes kept of summary/output/error in a snapshot
)

var agentBooks sync.Map // *Hub -> *AgentBook

type agentRow struct {
	fields map[string]json.RawMessage
	size   int
}

type taskAgents struct {
	id        string
	agents    map[string]*agentRow
	order     []string // spawn order
	allPaused bool
	bytes     int
	// doneAt is when the last open agent finished (zero while one is open).
	doneAt time.Time
	elem   *list.Element
}

// AgentBook is the per-hub in-memory subagent registry.
type AgentBook struct {
	mu    sync.Mutex
	tasks map[string]*taskAgents
	lru   *list.List // front = most recently used; values are task ids
	bytes int
	now   func() time.Time
}

func newAgentBook() *AgentBook {
	return &AgentBook{tasks: map[string]*taskAgents{}, lru: list.New(), now: time.Now}
}

func (h *Hub) agentBook() *AgentBook {
	if b, ok := agentBooks.Load(h); ok {
		return b.(*AgentBook)
	}
	b, _ := agentBooks.LoadOrStore(h, newAgentBook())
	return b.(*AgentBook)
}

// Agents returns the task's agent snapshots in spawn order. ok is false when
// the book has no entry for the task at all (never seen, evicted, or the hub
// restarted).
func (h *Hub) Agents(taskID string) (list []json.RawMessage, ok bool) {
	return h.agentBook().list(taskID)
}

// AgentsPaused reports whether pause-all is in force for the task.
func (h *Hub) AgentsPaused(taskID string) bool { return h.agentBook().paused(taskID) }

// SetAgentsPaused records the pause-all state of the task (from a node ack).
func (h *Hub) SetAgentsPaused(taskID string, on bool) { h.agentBook().setPaused(taskID, on) }

// FillAgents merges a list of SubAgent snapshots (from the node) into the book.
// It always creates the task entry, so an empty list marks the task as known.
func (h *Hub) FillAgents(taskID string, agents []json.RawMessage) {
	h.agentBook().fill(taskID, agents)
}

// PutAgent stores one full SubAgent snapshot (spawn/retry ack).
func (h *Hub) PutAgent(taskID string, agent json.RawMessage) {
	h.agentBook().fill(taskID, []json.RawMessage{agent})
}

// noteAgentEvent folds one relayed agent_* event into the book.
func (h *Hub) noteAgentEvent(taskID, kind string, payload json.RawMessage) {
	h.agentBook().note(taskID, kind, payload)
}

// CodeProviderSideTools is the agent_finished error_code of a helper whose
// model "ran" tools at its gateway (hosted bash) instead of calling ours.
const CodeProviderSideTools = "provider_side_tools"

// toolMarker is the optional store method that records such a model
// (store.Store / pg.Store MarkToolsUnreliable; read by orch Auto).
type toolMarker interface {
	MarkToolsUnreliable(ctx context.Context, userID, secretID, model, reason string) error
}

// noteToolSignal records an "unreliable tools" mark for the exact model of an
// agent_finished event carrying error_code provider_side_tools. The key is the
// event's secret_id, else the task's key when the model is the task's own,
// else "" (that exact model id on any key).
func (h *Hub) noteToolSignal(ctx context.Context, userID string, task contracts.Task, payload json.RawMessage) {
	var in struct {
		AgentID   string `json:"agent_id"`
		ErrorCode string `json:"error_code"`
		Model     string `json:"model"`
		SecretID  string `json:"secret_id"`
	}
	if json.Unmarshal(payload, &in) != nil || in.ErrorCode != CodeProviderSideTools {
		return
	}
	mk, ok := h.st.(toolMarker)
	if !ok {
		return
	}
	model := in.Model
	if model == "" {
		model = h.agentBook().modelOf(task.ID, in.AgentID)
	}
	if model == "" || len(model) > 256 {
		return
	}
	secret := in.SecretID
	if secret == "" && model == task.Model {
		secret = task.ModelSecretID
	}
	if err := mk.MarkToolsUnreliable(ctx, userID, secret, model, in.ErrorCode); err != nil {
		log.Printf("linkhub: record tool mark: %v", err)
	}
}

// modelOf is the model of an agent snapshot in the book ("" when unknown).
func (b *AgentBook) modelOf(taskID, agentID string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.tasks[taskID]
	if t == nil || t.agents[agentID] == nil {
		return ""
	}
	var m string
	_ = json.Unmarshal(t.agents[agentID].fields["model"], &m)
	return m
}

// ---- book internals ----

func (b *AgentBook) list(taskID string) ([]json.RawMessage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.getLocked(taskID)
	if t == nil {
		return nil, false
	}
	out := make([]json.RawMessage, 0, len(t.order))
	for _, id := range t.order {
		if r := t.agents[id]; r != nil {
			if raw, err := json.Marshal(r.fields); err == nil {
				out = append(out, raw)
			}
		}
	}
	return out, true
}

func (b *AgentBook) paused(taskID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.getLocked(taskID)
	return t != nil && t.allPaused
}

func (b *AgentBook) setPaused(taskID string, on bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.ensureLocked(taskID); t != nil {
		t.allPaused = on
	}
}

func (b *AgentBook) fill(taskID string, agents []json.RawMessage) {
	b.mu.Lock()
	defer b.mu.Unlock()
	t := b.ensureLocked(taskID)
	if t == nil {
		return
	}
	for _, raw := range agents {
		f := decodeFields(raw)
		if f == nil {
			continue
		}
		b.putLocked(t, idOf(f), f, true)
	}
	b.refreshDoneLocked(t)
	b.trimLocked()
}

func (b *AgentBook) note(taskID, kind string, payload json.RawMessage) {
	var in struct {
		AgentID string                     `json:"agent_id"`
		Agent   json.RawMessage            `json:"agent"`
		Patch   map[string]json.RawMessage `json:"patch"`
		Step    struct {
			Title string `json:"title"`
			State string `json:"state"`
		} `json:"step"`
	}
	if json.Unmarshal(payload, &in) != nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch kind {
	case wire.KindAgentSpawned:
		f := decodeFields(in.Agent)
		if f == nil {
			return
		}
		t := b.ensureLocked(taskID)
		if t == nil {
			return
		}
		b.putLocked(t, idOf(f), f, true)
		b.refreshDoneLocked(t)
	case wire.KindAgentUpdated:
		if !wire.AgentIDPattern.MatchString(in.AgentID) || len(in.Patch) == 0 {
			return
		}
		t := b.ensureLocked(taskID)
		if t == nil {
			return
		}
		// An update for an unknown agent creates a minimal row (contract section 7 rule).
		b.putLocked(t, in.AgentID, in.Patch, false)
		b.refreshDoneLocked(t)
	case wire.KindAgentStep:
		t := b.getLocked(taskID)
		if t == nil || t.agents[in.AgentID] == nil {
			return
		}
		r := t.agents[in.AgentID]
		cur := ""
		_ = json.Unmarshal(r.fields["current_step"], &cur)
		title := clip(in.Step.Title, 200)
		switch {
		case in.Step.State == "running":
			cur = title
		case cur == title:
			cur = ""
		default:
			return
		}
		b.putLocked(t, in.AgentID, map[string]json.RawMessage{"current_step": mustRaw(cur)}, false)
	case wire.KindAgentFinished:
		if !wire.AgentIDPattern.MatchString(in.AgentID) {
			return
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(payload, &m) != nil {
			return
		}
		patch := map[string]json.RawMessage{}
		for _, k := range []string{"status", "summary", "error", "ended_at", "tokens_in", "tokens_out", "cost_usd", "files"} {
			if v, ok := m[k]; ok {
				patch[k] = v
			}
		}
		var st string
		_ = json.Unmarshal(patch["status"], &st)
		if st != "done" && st != "failed" && st != "stopped" {
			return
		}
		patch["current_step"] = mustRaw("")
		patch["pending_approval"] = json.RawMessage("null")
		patch["can"] = mustRaw([]string{"retry"})
		t := b.ensureLocked(taskID)
		if t == nil {
			return
		}
		b.putLocked(t, in.AgentID, patch, false)
		b.refreshDoneLocked(t)
	default:
		return // agent_message: nothing to keep on the hub
	}
	b.trimLocked()
}

// getLocked returns the task entry (touching its LRU slot) or nil; an entry
// whose agents all finished more than agentBookKeepDone ago is dropped.
func (b *AgentBook) getLocked(taskID string) *taskAgents {
	t := b.tasks[taskID]
	if t == nil {
		return nil
	}
	if expiredAt(t, b.now()) {
		b.dropLocked(t)
		return nil
	}
	b.lru.MoveToFront(t.elem)
	return t
}

func (b *AgentBook) ensureLocked(taskID string) *taskAgents {
	if taskID == "" || len(taskID) > 128 {
		return nil
	}
	if t := b.getLocked(taskID); t != nil {
		return t
	}
	t := &taskAgents{id: taskID, agents: map[string]*agentRow{}}
	t.elem = b.lru.PushFront(taskID)
	b.tasks[taskID] = t
	b.trimLocked()
	return t
}

func (b *AgentBook) dropLocked(t *taskAgents) {
	b.lru.Remove(t.elem)
	delete(b.tasks, t.id)
	b.bytes -= t.bytes
}

// trimLocked enforces the task count and total byte caps (least recently
// used first) and drops expired finished tasks at the back of the LRU.
func (b *AgentBook) trimLocked() {
	now := b.now()
	for e := b.lru.Back(); e != nil; e = b.lru.Back() {
		t := b.tasks[e.Value.(string)]
		if t == nil {
			b.lru.Remove(e)
			continue
		}
		over := len(b.tasks) > agentBookMaxTasks || b.bytes > agentBookMaxBytes
		if !over && !expiredAt(t, now) {
			return
		}
		b.dropLocked(t)
	}
}

func expiredAt(t *taskAgents, now time.Time) bool {
	return t != nil && !t.doneAt.IsZero() && now.Sub(t.doneAt) > agentBookKeepDone
}

// putLocked replaces (full=true) or merges a snapshot. New agents beyond the
// per-task cap evict the oldest finished agent; if none is finished they are
// ignored. Oversized snapshots are not stored.
func (b *AgentBook) putLocked(t *taskAgents, id string, f map[string]json.RawMessage, full bool) {
	if !wire.AgentIDPattern.MatchString(id) {
		return
	}
	r := t.agents[id]
	if r == nil {
		if len(t.agents) >= agentBookMaxPerTask && !b.evictFinishedLocked(t) {
			return
		}
		r = &agentRow{fields: map[string]json.RawMessage{}}
		t.agents[id] = r
		t.order = append(t.order, id)
	}
	next := map[string]json.RawMessage{}
	if !full {
		for k, v := range r.fields {
			next[k] = v
		}
	}
	for k, v := range f {
		switch k {
		case "id", "task_id":
			continue
		case "steps":
			continue // never kept on the hub
		case "summary", "output", "error":
			var s string
			if json.Unmarshal(v, &s) == nil {
				v = mustRaw(tail(s, agentTextFieldMax, k == "output"))
			}
		}
		next[k] = v
	}
	next["id"] = mustRaw(id)
	next["task_id"] = mustRaw(t.id)
	next["steps"] = json.RawMessage("[]")
	if _, ok := next["output"]; !ok {
		next["output"] = mustRaw("")
	}
	size := 0
	for k, v := range next {
		size += len(k) + len(v) + 4
	}
	if size > agentSnapshotMax {
		if len(r.fields) == 0 {
			b.removeAgentLocked(t, id)
		}
		return
	}
	r.fields = next
	b.bytes += size - r.size
	t.bytes += size - r.size
	r.size = size
}

func (b *AgentBook) removeAgentLocked(t *taskAgents, id string) {
	r := t.agents[id]
	if r == nil {
		return
	}
	b.bytes -= r.size
	t.bytes -= r.size
	delete(t.agents, id)
	for i, x := range t.order {
		if x == id {
			t.order = append(t.order[:i], t.order[i+1:]...)
			break
		}
	}
}

func (b *AgentBook) evictFinishedLocked(t *taskAgents) bool {
	for _, id := range t.order {
		if isFinal(t.agents[id]) {
			b.removeAgentLocked(t, id)
			return true
		}
	}
	return false
}

func (b *AgentBook) refreshDoneLocked(t *taskAgents) {
	if len(t.agents) == 0 {
		t.doneAt = time.Time{}
		return
	}
	for _, r := range t.agents {
		if !isFinal(r) {
			t.doneAt = time.Time{}
			return
		}
	}
	if t.doneAt.IsZero() {
		t.doneAt = b.now()
	}
}

func isFinal(r *agentRow) bool {
	if r == nil {
		return false
	}
	var st string
	_ = json.Unmarshal(r.fields["status"], &st)
	return st == "done" || st == "failed" || st == "stopped"
}

func decodeFields(raw json.RawMessage) map[string]json.RawMessage {
	if len(raw) == 0 || len(raw) > agentSnapshotMax*4 {
		return nil
	}
	var f map[string]json.RawMessage
	if json.Unmarshal(raw, &f) != nil || f == nil {
		return nil
	}
	return f
}

func idOf(f map[string]json.RawMessage) string {
	var id string
	_ = json.Unmarshal(f["id"], &id)
	return id
}

func mustRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// tail keeps at most n runes of s: the end when keepEnd (streamed output),
// otherwise the start.
func tail(s string, n int, keepEnd bool) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if keepEnd {
		return string(r[len(r)-n:])
	}
	return string(r[:n])
}
