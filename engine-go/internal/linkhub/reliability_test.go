package linkhub

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func (f *fixture) taskAt(t *testing.T, status, project string, started time.Time) contracts.Task {
	t.Helper()
	th, err := f.st.CreateThread(context.Background(), f.user.ID, contracts.Thread{Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := f.st.CreateTask(context.Background(), contracts.Task{UserID: f.user.ID, ThreadID: th.ID, NodeID: f.node.ID,
		Status: status, ProjectID: project, Title: "w", StartedAt: started})
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func sendFrame(t *testing.T, ws *websocket.Conn, typ string, data map[string]any) {
	t.Helper()
	d, _ := json.Marshal(data)
	b, _ := json.Marshal(wire.Frame{Type: typ, ID: "f1", Data: d})
	if err := ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		t.Fatal(err)
	}
}

func TestHelloReconcilesActiveTasks(t *testing.T) {
	f := newFixture(t, newStore(t))
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	old := time.Now().Add(-time.Hour)
	alive := f.taskAt(t, contracts.TaskRunning, "", old)
	lost := f.taskAt(t, contracts.TaskRunning, "", old)
	lostWait := f.taskAt(t, contracts.TaskWaiting, "", old)
	lostQueued := f.taskAt(t, contracts.TaskQueued, "", old)
	lockQueued := f.taskAt(t, contracts.TaskQueued, "proj", old) // waits for the project lock: not dispatched
	fresh := f.taskAt(t, contracts.TaskRunning, "", time.Now())  // just handed over
	ts := f.serve(t)

	ws := dial(t, ts)
	defer ws.CloseNow()
	sendFrame(t, ws, wire.FrameHello, map[string]any{"protocol": 2, "caps": []string{wire.CapReattach}, "active_tasks": []string{alive.ID}})
	for _, id := range []string{lost.ID, lostWait.ID, lostQueued.ID} {
		id := id
		waitFor(t, "task failed", func() bool { _, ok := orch.get(id); return ok })
	}
	time.Sleep(100 * time.Millisecond)
	for name, id := range map[string]string{"alive": alive.ID, "lock-queued": lockQueued.ID, "fresh": fresh.ID} {
		if _, ok := orch.get(id); ok {
			t.Fatalf("%s task was failed", name)
		}
	}
}

func TestHelloWithoutReattachCapDoesNotFailTasks(t *testing.T) {
	f := newFixture(t, newStore(t))
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	task := f.taskAt(t, contracts.TaskRunning, "", time.Now().Add(-time.Hour))
	ts := f.serve(t)
	ws := dial(t, ts)
	defer ws.CloseNow()
	sendFrame(t, ws, wire.FrameHello, map[string]any{"agent_version": "1.0"})
	time.Sleep(300 * time.Millisecond)
	if _, ok := orch.get(task.ID); ok {
		t.Fatal("task failed for a link without the reattach capability")
	}
}

func TestHelloStoresLinkVersionUpdateFailedAndAgentOK(t *testing.T) {
	f := newFixture(t, newStore(t))
	ts := f.serve(t)
	ws := dial(t, ts)
	defer ws.CloseNow()
	sendFrame(t, ws, wire.FrameHello, map[string]any{
		"link_version": "1.4.0", "protocol": 2, "caps": []string{"steer", "files"}, "arch": "arm64",
		"update_failed": map[string]string{"agent": "0.9.9"},
		"resources":     map[string]any{"cpu_pct": 3, "mem_total_mb": 1024, "agent_ok": false},
	})
	get := func() contracts.Node {
		n, _ := f.st.GetNode(context.Background(), f.user.ID, f.node.ID)
		return n
	}
	waitFor(t, "hello stored", func() bool { return get().LinkVersion == "1.4.0" })
	n := get()
	if n.UpdateFailed["agent"] != "0.9.9" || n.Arch != "arm64" || len(n.Caps) != 2 {
		t.Fatalf("node = %+v", n)
	}
	if n.AgentOK == nil || *n.AgentOK {
		t.Fatalf("agent_ok = %v, want false", n.AgentOK)
	}
	sendFrame(t, ws, wire.FrameResources, map[string]any{"cpu_pct": 1, "agent_ok": true})
	waitFor(t, "agent_ok true", func() bool { a := get().AgentOK; return a != nil && *a })
}

func TestUpdatingNodeStaysUpdatingOnReconnectAndHello(t *testing.T) {
	f := newFixture(t, newStore(t))
	up := contracts.NodeStatusUpdating
	if _, err := f.st.UpdateNode(context.Background(), f.user.ID, f.node.ID, contracts.NodePatch{Status: &up}); err != nil {
		t.Fatal(err)
	}
	ts := f.serve(t)
	ws := dial(t, ts)
	defer ws.CloseNow()
	waitFor(t, "connected", func() bool { return f.hub.IsOnline(f.node.ID) })
	sendFrame(t, ws, wire.FrameHello, map[string]any{"link_version": "1.5.0"})
	waitFor(t, "hello stored", func() bool {
		n, _ := f.st.GetNode(context.Background(), f.user.ID, f.node.ID)
		return n.LinkVersion == "1.5.0"
	})
	if s := f.status(t); s != contracts.NodeStatusUpdating {
		t.Fatalf("status = %q, want updating until the update finishes", s)
	}
}

// countingStore records the events appended to the sync log.
type countingStore struct {
	contracts.Store
	mu     sync.Mutex
	deltas int
	text   strings.Builder
	last   []contracts.SyncEvent
}

func (s *countingStore) AppendEvent(ctx context.Context, userID string, e contracts.SyncEvent) (int64, error) {
	s.mu.Lock()
	s.last = append(s.last, e)
	if e.Kind == wire.KindDelta {
		s.deltas++
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(e.Payload, &p)
		s.text.WriteString(p.Text)
	}
	s.mu.Unlock()
	return s.Store.AppendEvent(ctx, userID, e)
}

func event(taskID, kind string, payload map[string]any) json.RawMessage {
	payload["task_id"] = taskID
	d, _ := json.Marshal(map[string]any{"task_id": taskID, "kind": kind, "payload": payload})
	return d
}

func TestDeltasAreCoalescedIntoFewWrites(t *testing.T) {
	cs := &countingStore{Store: newStore(t)}
	f := newFixture(t, cs)
	task := f.taskAt(t, contracts.TaskRunning, "", time.Now())
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	const n = 200
	var want strings.Builder
	for i := 0; i < n; i++ {
		tok := "t" + string(rune('a'+i%26)) + " "
		want.WriteString(tok)
		f.hub.handleEvent(context.Background(), c, event(task.ID, "delta", map[string]any{"message_id": "m1", "text": tok}))
	}
	// A non-delta event flushes the pending text first and keeps the order.
	f.hub.handleEvent(context.Background(), c, event(task.ID, "step", map[string]any{"state": "start"}))
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.deltas == 0 || cs.deltas > n/5 {
		t.Fatalf("%d deltas became %d writes, want 1..%d", n, cs.deltas, n/5)
	}
	if cs.text.String() != want.String() {
		t.Fatal("coalesced text differs from the streamed text")
	}
	if k := cs.last[len(cs.last)-1].Kind; k != wire.KindStep {
		t.Fatalf("last event = %s, want step after the flushed deltas", k)
	}
}

func TestDeltaTimerFlushesIdleBuffer(t *testing.T) {
	cs := &countingStore{Store: newStore(t)}
	f := newFixture(t, cs)
	task := f.taskAt(t, contracts.TaskRunning, "", time.Now())
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	f.hub.handleEvent(context.Background(), c, event(task.ID, "delta", map[string]any{"message_id": "m1", "text": "hi"}))
	waitFor(t, "timer flush", func() bool { cs.mu.Lock(); defer cs.mu.Unlock(); return cs.deltas == 1 })
}

func TestOversizedEventGetsANotice(t *testing.T) {
	cs := &countingStore{Store: newStore(t)}
	f := newFixture(t, cs)
	task := f.taskAt(t, contracts.TaskRunning, "", time.Now())
	c := &conn{hub: f.hub, userID: f.user.ID, nodeID: f.node.ID, acks: map[string]chan Ack{}}
	f.hub.handleEvent(context.Background(), c, event(task.ID, "message", map[string]any{"content": strings.Repeat("x", maxEventPayload+10)}))
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if cs.deltas != 1 || !strings.Contains(cs.text.String(), "too large") {
		t.Fatalf("expected one notice delta, got %d: %q", cs.deltas, cs.text.String())
	}
}

func TestHelloWithoutActiveTasksFieldDoesNotFailTasks(t *testing.T) {
	f := newFixture(t, newStore(t))
	orch := &fakeOrch{}
	f.hub.SetHandler(orch)
	task := f.taskAt(t, contracts.TaskRunning, "", time.Now().Add(-time.Hour))
	ts := f.serve(t)
	ws := dial(t, ts)
	defer ws.CloseNow()
	sendFrame(t, ws, wire.FrameHello, map[string]any{"protocol": 2, "caps": []string{wire.CapReattach}})
	time.Sleep(300 * time.Millisecond)
	if _, ok := orch.get(task.ID); ok {
		t.Fatal("task failed although the hello carried no active_tasks")
	}
}

func TestHelloStopsFinishedTaskNodeStillRuns(t *testing.T) {
	f := newFixture(t, newStore(t))
	f.hub.SetHandler(&fakeOrch{})
	done := f.taskAt(t, contracts.TaskDone, "", time.Now().Add(-time.Hour))
	ts := f.serve(t)
	ws := dial(t, ts)
	defer ws.CloseNow()
	sendFrame(t, ws, wire.FrameHello, map[string]any{"protocol": 2, "caps": []string{wire.CapReattach}, "active_tasks": []string{done.ID}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("no stop frame: %v", err)
		}
		var fr wire.Frame
		if json.Unmarshal(b, &fr) == nil && fr.Type == wire.FrameStop {
			var sd wire.StopData
			_ = json.Unmarshal(fr.Data, &sd)
			if sd.TaskID != done.ID {
				t.Fatalf("stop for %s", sd.TaskID)
			}
			return
		}
	}
}
