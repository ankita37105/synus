package link

// Live command output (CapLiveOutput). The agent sends "tool.output" run events while a terminal
// command runs (already coalesced and secret-redacted by the agent's /v1/runs stream). The link
// forwards them as KindStepOutput {step_id, text} events, at most one per step per
// liveOutputEvery, each at most liveOutputChunk bytes (a burst keeps its newest part). They are
// ephemeral: only sent while the hub connection is up and nothing is queued (never buffered for
// a reconnect, never spooled), and only to a hub that asked for them (run.live_output). The
// final step output still arrives with the step's end event, which replaces the live text, so
// anything pending for a step is dropped when that step ends.

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/synus/link/internal/hermes"
)

// KindStepOutput is a live output delta of a running step: {task_id, step_id, text}.
const KindStepOutput = "step_output"

var (
	liveOutputEvery = 500 * time.Millisecond
	liveOutputChunk = 4 << 10
)

// liveOut is one task's pending live output, per step in arrival order.
type liveOut struct {
	mu    sync.Mutex
	order []string
	buf   map[string]*strings.Builder
	last  map[string]time.Time
	timer *time.Timer
	done  bool
}

var liveOuts sync.Map // *taskState -> *liveOut

func (h *Handler) liveOutFor(t *taskState) *liveOut {
	if v, ok := liveOuts.Load(t); ok {
		return v.(*liveOut)
	}
	v, _ := liveOuts.LoadOrStore(t, &liveOut{buf: map[string]*strings.Builder{}, last: map[string]time.Time{}})
	return v.(*liveOut)
}

// onToolOutput handles one "tool.output" agent event.
func (h *Handler) onToolOutput(t *taskState, ev hermes.Event) {
	if !h.liveOutput.Load() {
		return // the hub did not ask for live output (old hub): drop it
	}
	text := ev.Str("delta")
	if text == "" {
		return
	}
	id := stepID(ev)
	lo := h.liveOutFor(t)
	lo.mu.Lock()
	if lo.done {
		lo.mu.Unlock()
		return
	}
	b := lo.buf[id]
	if b == nil {
		b = &strings.Builder{}
		lo.buf[id] = b
		lo.order = append(lo.order, id)
	}
	b.WriteString(text)
	if b.Len() > 4*liveOutputChunk { // only the newest part is ever sent
		keep := tailBytes(b.String(), 2*liveOutputChunk)
		b.Reset()
		b.WriteString(keep)
	}
	wait := liveOutputEvery - time.Since(lo.last[id])
	if wait <= 0 && lo.timer == nil {
		out := lo.takeLocked(id)
		lo.mu.Unlock()
		h.sendLiveOutput(t, out...)
		return
	}
	if lo.timer == nil {
		if wait < 0 {
			wait = 0
		}
		lo.timer = time.AfterFunc(wait, func() { h.flushLiveOutput(t, lo) })
	}
	lo.mu.Unlock()
}

type liveChunk struct{ stepID, text string }

// takeLocked removes and returns the step's pending text (capped), marking it sent now.
func (lo *liveOut) takeLocked(id string) []liveChunk {
	b := lo.buf[id]
	if b == nil || b.Len() == 0 {
		return nil
	}
	text := tailBytes(b.String(), liveOutputChunk)
	b.Reset()
	lo.last[id] = time.Now()
	return []liveChunk{{id, text}}
}

func (h *Handler) flushLiveOutput(t *taskState, lo *liveOut) {
	lo.mu.Lock()
	lo.timer = nil
	if lo.done {
		lo.mu.Unlock()
		return
	}
	var out []liveChunk
	var next time.Duration
	for _, id := range lo.order {
		if lo.buf[id] == nil || lo.buf[id].Len() == 0 {
			continue
		}
		if w := liveOutputEvery - time.Since(lo.last[id]); w > 0 {
			if next == 0 || w < next {
				next = w
			}
			continue
		}
		out = append(out, lo.takeLocked(id)...)
	}
	if next > 0 {
		lo.timer = time.AfterFunc(next, func() { h.flushLiveOutput(t, lo) })
	}
	lo.mu.Unlock()
	h.sendLiveOutput(t, out...)
}

// endLiveStep drops what is pending for a step that ended: its final output replaces it.
func (h *Handler) endLiveStep(t *taskState, id string) {
	v, ok := liveOuts.Load(t)
	if !ok {
		return
	}
	lo := v.(*liveOut)
	lo.mu.Lock()
	delete(lo.buf, id)
	delete(lo.last, id)
	for i, x := range lo.order {
		if x == id {
			lo.order = append(lo.order[:i], lo.order[i+1:]...)
			break
		}
	}
	lo.mu.Unlock()
}

// forgetLiveOutput stops a task's live output for good.
func forgetLiveOutput(t *taskState) {
	v, ok := liveOuts.LoadAndDelete(t)
	if !ok {
		return
	}
	lo := v.(*liveOut)
	lo.mu.Lock()
	lo.done = true
	if lo.timer != nil {
		lo.timer.Stop()
		lo.timer = nil
	}
	lo.buf = map[string]*strings.Builder{}
	lo.order = nil
	lo.mu.Unlock()
}

// sendLiveOutput sends chunks only over a live connection with nothing queued: a live view has
// no use for stale output, and it must never crowd real events out of the reconnect buffer.
func (h *Handler) sendLiveOutput(t *taskState, chunks ...liveChunk) {
	for _, c := range chunks {
		h.mu.Lock()
		queued := len(h.pending) > 0
		h.mu.Unlock()
		if queued {
			return
		}
		h.send(TypeEvent, event(t, KindStepOutput, map[string]any{"step_id": c.stepID, "text": c.text}))
	}
}

// tailBytes keeps at most n bytes of s from its end, starting on a rune (and, when one is near,
// a line) boundary.
func tailBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 && i < len(s)-1 && i < 512 {
		s = s[i+1:]
	}
	return s
}
