package linkhub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// step_output is fanned out live with seq_id 0, never stored, task_id forced to the hub's.
func TestStepOutputIsEphemeral(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	before, _ := f.st.EventsSince(ctx, f.user.ID, 0)

	big := strings.Repeat("x", 6000) + "TAIL\n"
	f.hub.handleEvent(ctx, c, eventFrame(task.ID, wire.KindStepOutput,
		map[string]any{"step_id": "call_1", "text": big, "task_id": "spoofed", "extra": "dropped"}))

	select {
	case e := <-f.evs:
		if e.Kind != wire.KindStepOutput || e.SeqID != 0 || e.ThreadID != th.ID {
			t.Fatalf("event %+v", e)
		}
		var p map[string]string
		if err := json.Unmarshal(e.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p["task_id"] != task.ID || p["step_id"] != "call_1" || len(p) != 3 {
			t.Fatalf("payload %v", p)
		}
		if len(p["text"]) != maxLiveOutputText || !strings.HasSuffix(p["text"], "TAIL\n") {
			t.Fatalf("text not tail-capped: %d bytes", len(p["text"]))
		}
	case <-time.After(time.Second):
		t.Fatal("no live event published")
	}
	after, _ := f.st.EventsSince(ctx, f.user.ID, 0)
	if len(after) != len(before) {
		t.Fatalf("step_output was stored: %d -> %d events", len(before), len(after))
	}
}

func TestStepOutputDropsForeignFinishedAndInvalid(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	other, _ := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: "someone-else", Title: "t"})
	done, _ := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t", Status: contracts.TaskDone})
	mine, _ := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	send := func(id string, p map[string]any) { f.hub.handleEvent(ctx, c, eventFrame(id, wire.KindStepOutput, p)) }
	send(other.ID, map[string]any{"step_id": "s", "text": "a"})
	send(done.ID, map[string]any{"step_id": "s", "text": "a"})
	send(mine.ID, map[string]any{"step_id": "", "text": "a"})
	send(mine.ID, map[string]any{"step_id": strings.Repeat("s", 200), "text": "a"})
	send(mine.ID, map[string]any{"step_id": "s", "text": ""})
	if n := len(f.evs); n != 0 {
		t.Fatalf("%d events published for foreign/finished/invalid output", n)
	}
}

func TestStepOutputRateLimitedPerConn(t *testing.T) {
	c := &conn{}
	now := time.Now()
	for i := 0; i < maxLiveOutputPerSec; i++ {
		if !c.allowLiveOutput(now) {
			t.Fatalf("event %d refused inside the budget", i)
		}
	}
	if c.allowLiveOutput(now.Add(500 * time.Millisecond)) {
		t.Fatal("over budget allowed")
	}
	if !c.allowLiveOutput(now.Add(time.Second)) {
		t.Fatal("next window refused")
	}
}

func TestLiveTailRuneSafe(t *testing.T) {
	got := liveTail(strings.Repeat("é", 10), 5)
	if got != "éé" {
		t.Fatalf("got %q", got)
	}
}
