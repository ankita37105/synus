package linkhub

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/wire"
)

func deltaFrame(taskID, msg, text string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"task_id": taskID, "kind": wire.KindDelta,
		"payload": map[string]string{"message_id": msg, "text": text}})
	return b
}

func eventFrame(taskID, kind string, payload any) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"task_id": taskID, "kind": kind, "payload": payload})
	return b
}

// Deltas coalesce into one event, and a following event (task_update) flushes them first.
func TestDeltaCoalesceOrderAndFlush(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, err := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	old := deltaFlushEvery
	deltaFlushEvery = 1 << 40 // never fire the timer; flush must come from the next event
	defer func() { deltaFlushEvery = old }()

	for i := 0; i < 50; i++ {
		f.hub.handleEvent(ctx, c, deltaFrame(task.ID, "m1", fmt.Sprintf("a%d ", i)))
	}
	f.hub.handleEvent(ctx, c, deltaFrame(task.ID, "m2", "second"))
	f.hub.handleEvent(ctx, c, eventFrame(task.ID, wire.KindTaskUpdate, map[string]string{"status": contracts.TaskDone}))

	var kinds, texts []string
	for len(f.evs) > 0 {
		e := <-f.evs
		kinds = append(kinds, e.Kind)
		if e.Kind == wire.KindDelta {
			var d struct{ Text string }
			_ = json.Unmarshal(e.Payload, &d)
			texts = append(texts, d.Text)
		}
	}
	if len(texts) != 2 {
		t.Fatalf("want 2 coalesced delta events, got %d (%v)", len(texts), kinds)
	}
	var want strings.Builder
	for i := 0; i < 50; i++ {
		fmt.Fprintf(&want, "a%d ", i)
	}
	if texts[0] != want.String() || texts[1] != "second" {
		t.Fatalf("text order/content wrong: %q / %q", texts[0], texts[1])
	}
	if last := kinds[len(kinds)-1]; last != wire.KindTaskUpdate {
		t.Fatalf("task_update must come after the flushed deltas, kinds=%v", kinds)
	}
}

func TestDeltaTaskCacheAndForeignTask(t *testing.T) {
	f := newFixture(t, newStore(t))
	ctx := context.Background()
	th, _ := f.st.CreateThread(ctx, f.user.ID, contracts.Thread{Title: "t"})
	task, _ := f.st.CreateTask(ctx, contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID, Title: "t"})
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	if _, err := f.hub.deltaTask(ctx, c, task.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.tcache[task.ID]; !ok {
		t.Fatal("task not cached")
	}
	c.forgetTask(task.ID)
	if _, ok := c.tcache[task.ID]; ok {
		t.Fatal("forgetTask did not invalidate")
	}
	other := &conn{hub: f.hub, userID: f.user.ID, nodeID: "someone-else", acks: map[string]chan Ack{}}
	f.hub.handleEvent(ctx, other, deltaFrame(task.ID, "m1", "x"))
	other.dmu.Lock()
	n := len(other.pend)
	other.dmu.Unlock()
	if n != 0 {
		t.Fatal("foreign node's delta was accepted")
	}
}

func BenchmarkDeltaIngest(b *testing.B) {
	st, err := store.New(benchDir(b), []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		b.Fatal(err)
	}
	ctx := context.Background()
	u, _ := st.CreateUser(ctx, "u@x.io", "U", "h")
	n, _ := st.CreateNode(ctx, contracts.Node{UserID: u.ID, Name: "n", Status: contracts.NodeStatusOffline, PubKey: "pk"})
	h := New(st, Options{PingEvery: time.Hour})
	defer h.Close()
	th, _ := st.CreateThread(ctx, u.ID, contracts.Thread{Title: "t"})
	task, _ := st.CreateTask(ctx, contracts.Task{UserID: u.ID, ThreadID: th.ID, NodeID: n.ID, Title: "t"})
	c := &conn{hub: h, userID: u.ID, nodeID: n.ID, acks: map[string]chan Ack{}}
	frame := deltaFrame(task.ID, "m1", "tok ")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.handleEvent(ctx, c, frame)
	}
	h.flushDeltas(ctx, c)
}

// benchDir avoids b.TempDir, whose cleanup fails on Windows while sqlite files are still locked.
func benchDir(b *testing.B) string {
	d, err := os.MkdirTemp("", "deltabench")
	if err != nil {
		b.Fatal(err)
	}
	return d
}
