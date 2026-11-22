package linkhub

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// MemoryHook receives what a node reported that belongs in the user's shared
// memory (docs/autonomy-contract.md 7.2): a task summary or an accepted mission
// report. source is "task_summary" or "mission_report"; kind is the memory kind.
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
	if v, ok := memoryHooks.Load(h); ok && text != "" {
		v.(MemoryHook)(ctx, userID, t, source, kind, text)
	}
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
