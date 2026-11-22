package linkhub

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/memory"
	"github.com/synus/hub/internal/wire"
)

// MemoryHook receives what a node reported that belongs in the user's shared
// memory (docs/autonomy-contract.md 7.2): a task summary or an accepted mission
// report. source is "task_summary" or "mission_report"; kind is the memory kind.
// text is final (memory.TaskMemoryText: title prefix, chatter dropped, capped).
// It is called on the event path and must not block (queue the work).
type MemoryHook func(ctx context.Context, userID string, t contracts.Task, source, kind, text string)

var memoryHooks sync.Map // *Hub -> MemoryHook

// SetMemoryHook installs (or, with nil, removes) the shared-memory hook.
func (h *Hub) SetMemoryHook(f MemoryHook) {
	if f == nil {
		memoryHooks.Delete(h)
		return
	}
	memoryHooks.Store(h, f)
}

func (h *Hub) memorize(ctx context.Context, userID string, t contracts.Task, source, kind, text string) {
	steps := runTools.take(t)
	v, ok := memoryHooks.Load(h)
	if !ok || text == "" {
		return
	}
	text, keep := memory.TaskMemoryText(source, t.Title, text, steps)
	if !keep {
		return
	}
	v.(MemoryHook)(ctx, userID, t, source, kind, text)
}

// memorizeReport saves an accepted mission report: report/done as a result,
// block as a note (the reason the mission stopped).
func (h *Hub) memorizeReport(ctx context.Context, userID string, t contracts.Task, payload json.RawMessage) {
	var r wire.MissionReport
	if json.Unmarshal(payload, &r) != nil {
		return
	}
	kind := "result"
	if r.Kind == "block" {
		kind = "note"
	}
	h.memorize(ctx, userID, t, "mission_report", kind, clip(r.Text, maxSummaryChars))
}

// ---- tool steps per run ----

// A task summary is only worth a memory when the run did something (a command,
// a file, a helper) or states a decision. Task.StepsDone cannot tell: it also
// counts "Thinking" steps. toolTally counts, per task, the step events that
// name a tool plus file and helper events. A task is tracked from its first
// step event of any kind, so "tracked with 0 tools" means a plain Q&A.
type toolTally struct {
	mu sync.Mutex
	m  map[string]toolCount
}

type toolCount struct {
	n    int
	seen time.Time
}

const (
	toolTallyMax = 4096           // tasks tracked at once; older entries are pruned first
	toolTallyTTL = 24 * time.Hour // a run that never reports is forgotten after this
)

var runTools = &toolTally{m: map[string]toolCount{}}

// note records one step event of a task; tool says whether it was tool work.
func (tt *toolTally) note(taskID string, tool bool) {
	if taskID == "" {
		return
	}
	now := time.Now()
	tt.mu.Lock()
	defer tt.mu.Unlock()
	c, ok := tt.m[taskID]
	if !ok && len(tt.m) >= toolTallyMax {
		tt.pruneLocked(now)
	}
	if tool {
		c.n++
	}
	c.seen = now
	tt.m[taskID] = c
}

// take returns the task's tool step count and forgets it. A task the hub did
// not track gets 0 when it made no steps at all, else memory.ToolStepsUnknown
// (the hub restarted mid-run). Several summaries of one task (a follow-up
// summary, then a mission report) all count as the same run.
func (tt *toolTally) take(t contracts.Task) int {
	tt.mu.Lock()
	c, ok := tt.m[t.ID]
	tt.mu.Unlock()
	if ok {
		return c.n
	}
	if t.StepsDone == 0 {
		return 0
	}
	return memory.ToolStepsUnknown
}

func (tt *toolTally) forget(taskID string) {
	tt.mu.Lock()
	delete(tt.m, taskID)
	tt.mu.Unlock()
}

func (tt *toolTally) pruneLocked(now time.Time) {
	for id, c := range tt.m {
		if now.Sub(c.seen) > toolTallyTTL {
			delete(tt.m, id)
		}
	}
	for id := range tt.m { // still full: drop arbitrary entries (those tasks become "unknown")
		if len(tt.m) < toolTallyMax*3/4 {
			break
		}
		delete(tt.m, id)
	}
}

// noteStepEvent feeds the tally from a node event of the task.
func noteStepEvent(taskID, kind string, payload json.RawMessage) {
	switch kind {
	case wire.KindStep:
		var s struct {
			Tool string `json:"tool"`
		}
		_ = json.Unmarshal(payload, &s)
		runTools.note(taskID, s.Tool != "")
	case wire.KindFile, wire.KindSubagentDelta, wire.KindAgentSpawned:
		runTools.note(taskID, true)
	}
}
