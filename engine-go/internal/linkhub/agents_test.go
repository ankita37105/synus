package linkhub

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/wire"
)

func agentRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func agentFields(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func spawnPayload(t *testing.T, id, status string) json.RawMessage {
	return agentRaw(t, map[string]any{"task_id": "x", "agent": map[string]any{
		"id": id, "task_id": "forged", "name": "Agent 1", "goal": "crawl", "status": status,
		"steps": []any{map[string]any{"step_id": "s1"}}, "output": "", "can": []string{"pause", "stop"},
	}})
}

func TestAgentBookEventsMerge(t *testing.T) {
	h := New(nil, Options{})
	defer h.Close()
	if _, ok := h.Agents("t1"); ok {
		t.Fatal("unknown task must report ok=false")
	}
	h.noteAgentEvent("t1", wire.KindAgentSpawned, spawnPayload(t, "a1", "queued"))
	h.noteAgentEvent("t1", wire.KindAgentSpawned, spawnPayload(t, "a2", "running"))
	h.noteAgentEvent("t1", wire.KindAgentUpdated, agentRaw(t, map[string]any{"agent_id": "a1", "patch": map[string]any{"status": "running", "tokens_in": 12}}))
	h.noteAgentEvent("t1", wire.KindAgentStep, agentRaw(t, map[string]any{"agent_id": "a1", "step": map[string]any{"step_id": "s1", "title": "web_fetch abc.com", "state": "running"}}))
	h.noteAgentEvent("t1", wire.KindAgentMessage, agentRaw(t, map[string]any{"agent_id": "a1", "line": map[string]any{"role": "agent", "text": "hi"}}))

	list, ok := h.Agents("t1")
	if !ok || len(list) != 2 {
		t.Fatalf("list = %v ok=%v", list, ok)
	}
	a1 := agentFields(t, list[0])
	if a1["id"] != "a1" || a1["task_id"] != "t1" || a1["status"] != "running" || a1["tokens_in"] != float64(12) ||
		a1["current_step"] != "web_fetch abc.com" || a1["name"] != "Agent 1" {
		t.Fatalf("a1 = %v", a1)
	}
	if steps, _ := a1["steps"].([]any); len(steps) != 0 {
		t.Fatalf("steps must not be kept on the hub: %v", a1["steps"])
	}
	// step end clears the current step
	h.noteAgentEvent("t1", wire.KindAgentStep, agentRaw(t, map[string]any{"agent_id": "a1", "step": map[string]any{"step_id": "s1", "title": "web_fetch abc.com", "state": "done"}}))
	h.noteAgentEvent("t1", wire.KindAgentFinished, agentRaw(t, map[string]any{
		"agent_id": "a1", "status": "done", "summary": "found 3 issues", "ended_at": 99, "tokens_in": 40, "tokens_out": 7,
		"files": []any{map[string]any{"path": "seo/audit.md", "action": "written"}},
	}))
	list, _ = h.Agents("t1")
	a1 = agentFields(t, list[0])
	if a1["status"] != "done" || a1["summary"] != "found 3 issues" || a1["current_step"] != "" || a1["tokens_in"] != float64(40) ||
		a1["pending_approval"] != nil || fmt.Sprint(a1["can"]) != "[retry]" || len(a1["files"].([]any)) != 1 {
		t.Fatalf("finished a1 = %v", a1)
	}
	// update for an unknown agent makes a minimal row; bad ids and bad statuses are ignored
	h.noteAgentEvent("t1", wire.KindAgentUpdated, agentRaw(t, map[string]any{"agent_id": "a3", "patch": map[string]any{"status": "waiting", "pending_approval": "ap1"}}))
	h.noteAgentEvent("t1", wire.KindAgentUpdated, agentRaw(t, map[string]any{"agent_id": "bad id!", "patch": map[string]any{"status": "running"}}))
	h.noteAgentEvent("t1", wire.KindAgentFinished, agentRaw(t, map[string]any{"agent_id": "a2", "status": "weird"}))
	h.noteAgentEvent("t1", wire.KindAgentStep, agentRaw(t, map[string]any{"agent_id": "nobody", "step": map[string]any{"title": "x", "state": "running"}}))
	list, _ = h.Agents("t1")
	if len(list) != 3 {
		t.Fatalf("want 3 agents, got %d", len(list))
	}
	if a3 := agentFields(t, list[2]); a3["id"] != "a3" || a3["status"] != "waiting" || a3["pending_approval"] != "ap1" || a3["task_id"] != "t1" {
		t.Fatalf("a3 = %v", a3)
	}
	if a2 := agentFields(t, list[1]); a2["status"] != "running" {
		t.Fatalf("a2 = %v", a2)
	}
}

func TestAgentBookFillPauseAndCaps(t *testing.T) {
	h := New(nil, Options{})
	defer h.Close()
	h.FillAgents("t2", nil)
	if l, ok := h.Agents("t2"); !ok || len(l) != 0 {
		t.Fatalf("empty fill must mark the task known: %v %v", l, ok)
	}
	h.SetAgentsPaused("t2", true)
	if !h.AgentsPaused("t2") || h.AgentsPaused("t3") {
		t.Fatal("pause-all state")
	}
	// per-task cap: a 65th open agent is ignored, but it evicts a finished one if there is one
	for i := 0; i < agentBookMaxPerTask+1; i++ {
		h.PutAgent("t2", agentRaw(t, map[string]any{"id": fmt.Sprintf("a%d", i), "status": "running"}))
	}
	if l, _ := h.Agents("t2"); len(l) != agentBookMaxPerTask {
		t.Fatalf("cap: %d", len(l))
	}
	h.noteAgentEvent("t2", wire.KindAgentFinished, agentRaw(t, map[string]any{"agent_id": "a3", "status": "failed"}))
	h.PutAgent("t2", agentRaw(t, map[string]any{"id": "late", "status": "running"}))
	l, _ := h.Agents("t2")
	if len(l) != agentBookMaxPerTask || agentFields(t, l[len(l)-1])["id"] != "late" {
		t.Fatalf("finished agent should make room: %d", len(l))
	}
	for _, raw := range l {
		if agentFields(t, raw)["id"] == "a3" {
			t.Fatal("a3 should be evicted")
		}
	}
	// oversized snapshots are not stored; long output keeps its end
	h.PutAgent("t2", agentRaw(t, map[string]any{"id": "big", "goal": strings.Repeat("g", agentSnapshotMax)}))
	h.PutAgent("t4", agentRaw(t, map[string]any{"id": "o", "output": strings.Repeat("a", 5000) + "END"}))
	l4, _ := h.Agents("t4")
	if out := agentFields(t, l4[0])["output"].(string); !strings.HasSuffix(out, "END") || len([]rune(out)) != agentTextFieldMax {
		t.Fatalf("output tail len %d", len(out))
	}
	for _, raw := range func() []json.RawMessage { l, _ := h.Agents("t2"); return l }() {
		if agentFields(t, raw)["id"] == "big" {
			t.Fatal("oversized snapshot stored")
		}
	}
}

func TestAgentBookExpiryAndLRU(t *testing.T) {
	b := newAgentBook()
	now := time.Unix(1_000_000, 0)
	b.now = func() time.Time { return now }
	b.fill("done-task", []json.RawMessage{json.RawMessage(`{"id":"a","status":"done"}`)})
	b.fill("open-task", []json.RawMessage{json.RawMessage(`{"id":"a","status":"running"}`)})
	now = now.Add(agentBookKeepDone + time.Minute)
	if _, ok := b.list("done-task"); ok {
		t.Fatal("finished task should expire after 24h")
	}
	if _, ok := b.list("open-task"); !ok {
		t.Fatal("open task must stay")
	}
	// LRU: task count cap
	for i := 0; i < agentBookMaxTasks+10; i++ {
		b.fill(fmt.Sprintf("t%d", i), nil)
	}
	b.mu.Lock()
	n := len(b.tasks)
	_, oldest := b.tasks["t0"]
	_, newest := b.tasks[fmt.Sprintf("t%d", agentBookMaxTasks+9)]
	bytes := b.bytes
	b.mu.Unlock()
	if n != agentBookMaxTasks || oldest || !newest {
		t.Fatalf("lru: n=%d oldest=%v newest=%v", n, oldest, newest)
	}
	if bytes < 0 {
		t.Fatalf("byte accounting went negative: %d", bytes)
	}
	// ids that do not match the pattern never enter the book
	b.fill("x", []json.RawMessage{json.RawMessage(`{"id":"../../etc","status":"running"}`), json.RawMessage(`not json`)})
	if l, _ := b.list("x"); len(l) != 0 {
		t.Fatalf("bad ids stored: %v", l)
	}
}
