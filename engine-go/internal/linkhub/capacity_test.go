package linkhub

import (
	"encoding/json"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// Heartbeat capacity (contract 6.1): kept in memory from hello and every resources frame,
// clamped, shown on the node JSON, and dropped when the node goes offline.
func TestHeartbeatCapacityKeptAndClearedOnDisconnect(t *testing.T) {
	f := newFixture(t, newStore(t))
	ts := f.serve(t)
	ws := dial(t, ts)
	sendFrame(t, ws, wire.FrameHello, map[string]any{
		"link_version": "1.5.0",
		"resources": map[string]any{"cpu_pct": 1, "capacity": map[string]any{
			"max_runs": 24, "running": 3, "queued": 1, "max_helpers": 256, "helpers_running": 9}},
	})
	waitFor(t, "hello capacity", func() bool { _, ok := f.hub.Capacity(f.node.ID); return ok })
	c, _ := f.hub.Capacity(f.node.ID)
	if c != (contracts.NodeCapacity{MaxRuns: 24, Running: 3, Queued: 1, MaxHelpers: 256, HelpersRunning: 9}) || c.FreeRuns() != 20 {
		t.Fatalf("capacity = %+v free %d", c, c.FreeRuns())
	}
	// Resources frames are store-throttled, but capacity is kept from every one; bad numbers clamp.
	sendFrame(t, ws, wire.FrameResources, map[string]any{"capacity": map[string]any{
		"max_runs": 24, "running": 24, "queued": -5, "max_helpers": 1 << 30}})
	waitFor(t, "resources capacity", func() bool { c, _ := f.hub.Capacity(f.node.ID); return c.Running == 24 })
	c, _ = f.hub.Capacity(f.node.ID)
	if c.Queued != 0 || c.MaxHelpers != maxCapacityCount || c.FreeRuns() != 0 {
		t.Fatalf("clamped capacity = %+v", c)
	}
	// The node JSON carries it.
	n, _ := f.st.GetNode(t.Context(), f.user.ID, f.node.ID)
	n.Capacity = &c
	b, _ := json.Marshal(wire.NodeOf(n))
	var v struct {
		Capacity *struct {
			MaxRuns int `json:"max_runs"`
			Running int `json:"running"`
		} `json:"capacity"`
	}
	if json.Unmarshal(b, &v) != nil || v.Capacity == nil || v.Capacity.MaxRuns != 24 || v.Capacity.Running != 24 {
		t.Fatalf("node json = %s", b)
	}
	n.Capacity = nil
	v.Capacity = nil
	if b, _ := json.Marshal(wire.NodeOf(n)); json.Unmarshal(b, &v) != nil || v.Capacity != nil {
		t.Fatalf("node json without capacity = %s", b)
	}
	// An old link (no capacity) leaves the last report alone; a disconnect clears it.
	sendFrame(t, ws, wire.FrameResources, map[string]any{"cpu_pct": 2})
	ws.CloseNow()
	waitFor(t, "capacity cleared", func() bool { _, ok := f.hub.Capacity(f.node.ID); return !ok })
}
