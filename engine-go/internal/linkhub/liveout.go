package linkhub

// Live command output (wire.CapLiveOutput). A link that announced the cap, on a run frame with
// live_output set, sends step_output {task_id, step_id, text} while a command runs (coalesced on
// the agent and the link to ~2 per second per step, <= 4 KB each, secrets already redacted by
// the agent the same way as a step's final preview). The hub only fans it out to the user's
// open browsers: no store write, no seq_id (0), no replay. The step's end event still carries
// the final output and the browser replaces the live text with it.

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

const (
	maxLiveOutputText    = 4 << 10 // one chunk as sent to the browser (newest part kept)
	maxLiveOutputPayload = 32 << 10
	maxLiveOutputPerSec  = 40 // per node connection, across all its runs and steps
	maxLiveStepID        = 128
)

func (h *Hub) handleStepOutput(ctx context.Context, c *conn, in eventIn) {
	if h.opt.Publish == nil || len(in.Payload) > maxLiveOutputPayload || !c.allowLiveOutput(time.Now()) {
		return
	}
	var p struct {
		StepID string `json:"step_id"`
		Text   string `json:"text"`
	}
	if json.Unmarshal(in.Payload, &p) != nil || p.StepID == "" || len(p.StepID) > maxLiveStepID || p.Text == "" {
		return
	}
	task, err := h.deltaTask(ctx, c, in.TaskID) // cached ownership lookup, no store hit per chunk
	if err != nil || task.NodeID != c.nodeID || contracts.TaskTerminal(task.Status) {
		return
	}
	raw, err := json.Marshal(map[string]string{
		"task_id": task.ID, "step_id": p.StepID, "text": liveTail(p.Text, maxLiveOutputText),
	})
	if err != nil {
		return
	}
	h.opt.Publish(c.userID, contracts.SyncEvent{
		ThreadID: task.ThreadID, Kind: wire.KindStepOutput, Payload: raw, CreatedAt: time.Now().UTC(),
	})
}

// allowLiveOutput is a fixed one-second window per connection: a misbehaving node cannot turn
// live output into a flood of fan-out work.
func (c *conn) allowLiveOutput(now time.Time) bool {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	if now.Sub(c.liveAt) >= time.Second {
		c.liveAt, c.liveN = now, 0
	}
	if c.liveN >= maxLiveOutputPerSec {
		return false
	}
	c.liveN++
	return true
}

// liveTail keeps at most n bytes of s from its end, starting on a rune boundary, valid UTF-8.
func liveTail(s string, n int) string {
	if len(s) > n {
		s = s[len(s)-n:]
		for len(s) > 0 && !utf8.RuneStart(s[0]) {
			s = s[1:]
		}
	}
	return strings.ToValidUTF8(s, "�")
}
