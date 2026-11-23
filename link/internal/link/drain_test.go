package link

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/update"
)

// drainKnobs shortens the drain timings for one test and restores them after.
func drainKnobs(t *testing.T, after time.Duration) {
	t.Helper()
	oa, oi, os_, op, oh := updateDrainAfter, updateIdleWait, drainStepWait, drainParkWait, resumePoll
	updateDrainAfter, updateIdleWait, drainStepWait, drainParkWait, resumePoll = after, 50*time.Millisecond, 20*time.Second, 20*time.Second, 20*time.Millisecond
	t.Cleanup(func() {
		updateDrainAfter, updateIdleWait, drainStepWait, drainParkWait, resumePoll = oa, oi, os_, op, oh
	})
}

type startHdr struct{ session, idem string }

// recordStarts makes the fake agent report the session and idempotency headers of every run start.
func recordStarts(e *env) chan startHdr {
	ch := make(chan startHdr, 8)
	e.agent.mu.Lock()
	e.agent.onStart = func(_ map[string]any, r *http.Request) {
		ch <- startHdr{r.Header.Get("X-Hermes-Session-Key"), r.Header.Get("Idempotency-Key")}
	}
	e.agent.mu.Unlock()
	return ch
}

// funcUpdater lets a test look at the node while the update is applied.
type funcUpdater struct {
	fn    func()
	calls int
	mu    sync.Mutex
}

func (u *funcUpdater) Apply(_ context.Context, _, v, _ string) (update.Result, error) {
	u.mu.Lock()
	u.calls++
	u.mu.Unlock()
	if u.fn != nil {
		u.fn()
	}
	return update.Result{Version: v}, nil
}

func (u *funcUpdater) count() int { u.mu.Lock(); defer u.mu.Unlock(); return u.calls }

// waitDraining waits until the drain of task id has been requested (the update polls every 250 ms).
func waitDraining(t *testing.T, e *env, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tk := e.h.getTask(id); tk != nil {
			tk.mu.Lock()
			d := tk.drain
			tk.mu.Unlock()
			if d {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s was never asked to drain: %s", id, e.logs.String())
}

func noStop(t *testing.T, e *env, d time.Duration, why string) {
	t.Helper()
	select {
	case id := <-e.agent.stops:
		t.Fatalf("run %s was stopped: %s", id, why)
	case <-time.After(d):
	}
}

func TestUpdateWaitsThenDrainsAndResumesOnSameSession(t *testing.T) {
	drainKnobs(t, time.Hour)
	e := newEnv(t)
	hdrs := recordStarts(e)
	var intent *resumeIntent
	up := &funcUpdater{}
	up.fn = func() { // the node while the update runs: the task is parked, not finished
		e.h.runs().mu.Lock()
		if st := e.h.runs().data.Tasks["R"]; st != nil {
			intent = st.Resume
		}
		e.h.runs().mu.Unlock()
	}
	e.h.Updater = up
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	e.hub.send(t, c, TypeRun, RunData{TaskID: "R", ThreadID: "thr", Messages: []ChatMessage{{Role: "user", Content: "long job"}}})
	b1 := <-e.agent.started
	run1 := b1["_run_id"].(string)
	first := <-hdrs
	if first.session != "thr" {
		t.Fatalf("first run session = %q", first.session)
	}
	var all []Frame

	// Under the threshold the update is refused as busy and the run is left alone.
	f := e.hub.send(t, c, TypeUpdate, UpdateData{Component: "agent", Version: "2.0.0", SHA256: strings.Repeat("a", 64)})
	seen := e.hub.waitFor(t, "busy ack", ackFor(f.ID))
	all = append(all, seen...)
	if a := rawAck(t, seen, f.ID); a["ok"] != false || a["code"] != CodeBusy || up.count() != 0 {
		t.Fatalf("expected a busy refusal: %v calls=%d", a, up.count())
	}
	noStop(t, e, 150*time.Millisecond, "before the wait threshold")

	// Past the threshold the update drains: nothing is stopped until a step ends.
	updateDrainAfter = 0
	f = e.hub.send(t, c, TypeUpdate, UpdateData{Component: "agent", Version: "2.0.0", SHA256: strings.Repeat("a", 64)})
	waitDraining(t, e, "R")
	noStop(t, e, 200*time.Millisecond, "while a step is still running")
	e.agent.emit(run1, map[string]any{"event": "tool.completed", "tool": "terminal", "tool_call_id": "c1"})
	select {
	case id := <-e.agent.stops:
		if id != run1 {
			t.Fatalf("stopped %s, want %s", id, run1)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("the run was not stopped at the step boundary: %s", e.logs.String())
	}
	e.agent.emit(run1, map[string]any{"event": "run.cancelled"})
	e.agent.close(run1)

	// The update runs while the task is parked; then the same task continues on the same session.
	b2 := <-e.agent.started
	second := <-hdrs
	if second.session != "thr" || !strings.HasPrefix(second.idem, "R:resume:") || second.idem == first.idem {
		t.Fatalf("resumed run headers: %+v (first %+v)", second, first)
	}
	if b2["input"] != resumeInput || b2["conversation_history"] != nil {
		t.Fatalf("resumed run body: %v", b2)
	}
	if up.count() != 1 {
		t.Fatalf("updater calls = %d", up.count())
	}
	if intent == nil || intent.Reason != drainReasonUpdate {
		t.Fatalf("resume intent was not persisted before the update: %+v", intent)
	}
	run2 := b2["_run_id"].(string)
	e.agent.emit(run2, map[string]any{"event": "run.completed", "output": "finished"})
	e.agent.close(run2)
	all = append(all, e.hub.waitFor(t, "task done", taskDone("R"))...)
	var sawParked, sawContinued bool
	for _, ev := range events(t, all) {
		if ev.Kind == KindTaskUpdate {
			if s, _ := ev.Payload["status"].(string); s == "stopped" || s == "failed" {
				t.Fatalf("the parked task was reported as %s", s)
			}
		}
		if ev.Kind == KindStep {
			switch ev.Payload["title"] {
			case "Updating the server, will continue":
				sawParked = true
			case "Server updated, continuing":
				sawContinued = true
			}
		}
	}
	if !sawParked || !sawContinued {
		t.Fatalf("progress events: parked=%v continued=%v", sawParked, sawContinued)
	}
	if st := e.h.runs(); func() bool { st.mu.Lock(); defer st.mu.Unlock(); _, ok := st.data.Tasks["R"]; return ok }() {
		t.Fatal("the finished task is still in runs.json")
	}
}


func TestResumeIntentSurvivesLinkRestart(t *testing.T) {
	drainKnobs(t, time.Hour)
	e := newEnv(t)
	hdrs := recordStarts(e)
	// What a previous link process left behind: a parked task with its first run's settings.
	s := e.h.runs()
	s.putTask(&savedTask{TaskID: "R9", ThreadID: "thr9", RunID: "run_old", LastSeq: 7, ReportKey: "R9.key", MessageID: "m_R9"})
	req := resumeIntent{Reason: drainReasonUpdate, Since: time.Now().Unix()}
	req.Req.Instructions, req.Req.Provider, req.Req.Model = "INSTR", "prov", "mdl"
	s.markResume("R9", &req)
	// A fresh handler reads the file (new process).
	runStores.Delete(e.h)
	e.h.ResumeRuns()
	if got := e.h.activeTasks(); len(got) != 1 || got[0] != "R9" {
		t.Fatalf("hello.active_tasks = %v", got)
	}
	b := <-e.agent.started
	h := <-hdrs
	if h.session != "thr9" || !strings.HasPrefix(h.idem, "R9:resume:") || b["input"] != resumeInput || b["instructions"] != "INSTR" || b["model"] != "mdl" {
		t.Fatalf("resumed start: %+v %v", h, b)
	}
	if tk := e.h.getTask("R9"); tk == nil || tk.reportKey != "R9.key" {
		t.Fatal("the mission report key was lost")
	}
	run := b["_run_id"].(string)
	e.agent.emit(run, map[string]any{"event": "run.completed", "output": "ok"})
	e.agent.close(run)
	deadline := time.Now().Add(5 * time.Second)
	for e.h.getTask("R9") != nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if e.h.getTask("R9") != nil {
		t.Fatal("the resumed task never finished")
	}
}

func TestModelKeyRestartDrainsAndResumes(t *testing.T) {
	drainKnobs(t, 0) // a busy node is drained as soon as a restart is pending
	e := newEnv(t)
	hdrs := recordStarts(e)
	svc := &fakeServices{}
	e.h.Services = svc
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, RunData{TaskID: "R", ThreadID: "thr", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	b1 := <-e.agent.started
	run1 := b1["_run_id"].(string)
	<-hdrs

	f := e.hub.send(t, c, TypePushSecret, PushSecretData{
		SecretID: "s1", Kind: "model", Label: "L", Meta: json.RawMessage(`{"provider":"groq"}`), Sealed: modelEnv(t, e.kp, "s1", "groq", "key-s1", nil),
	})
	e.hub.waitFor(t, "ack", ackFor(f.ID))
	waitDraining(t, e, "R")
	noStop(t, e, 200*time.Millisecond, "while a step is still running")
	if svc.restarted.Load() != 0 {
		t.Fatal("restarted the agent under a running task")
	}
	e.agent.emit(run1, map[string]any{"event": "tool.completed", "tool": "terminal", "tool_call_id": "c1"})
	select {
	case <-e.agent.stops:
	case <-time.After(5 * time.Second):
		t.Fatal("the run was not stopped for the restart")
	}
	e.agent.emit(run1, map[string]any{"event": "run.cancelled"})
	e.agent.close(run1)

	b2 := <-e.agent.started
	h2 := <-hdrs
	if svc.restarted.Load() != 1 || h2.session != "thr" || b2["input"] != resumeInput {
		t.Fatalf("restarts=%d resumed=%+v %v", svc.restarted.Load(), h2, b2)
	}
	run2 := b2["_run_id"].(string)
	e.agent.emit(run2, map[string]any{"event": "run.completed", "output": "done"})
	e.agent.close(run2)
	seen := e.hub.waitFor(t, "task done", taskDone("R"))
	for _, ev := range events(t, seen) {
		if s, _ := ev.Payload["status"].(string); ev.Kind == KindTaskUpdate && (s == "stopped" || s == "failed") {
			t.Fatalf("task reported as %s", s)
		}
	}
}

func TestUserStopOfParkedTaskEndsIt(t *testing.T) {
	drainKnobs(t, time.Hour)
	e := newEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, RunData{TaskID: "R", ThreadID: "thr", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	b1 := <-e.agent.started
	tk := e.h.getTask("R")
	for tk == nil {
		time.Sleep(10 * time.Millisecond)
		tk = e.h.getTask("R")
	}
	if e.h.waitRunID(tk, 5*time.Second) == "" {
		t.Fatal("no run id")
	}
	e.h.requestDrain(tk, drainReasonUpdate)
	e.agent.emit(b1["_run_id"].(string), map[string]any{"event": "tool.completed", "tool": "terminal", "tool_call_id": "c1"})
	<-e.agent.stops
	e.agent.emit(b1["_run_id"].(string), map[string]any{"event": "run.cancelled"})
	e.agent.close(b1["_run_id"].(string))
	deadline := time.Now().Add(5 * time.Second)
	for !tk.resuming.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !tk.resuming.Load() {
		t.Fatal("task was not parked")
	}
	f := e.hub.send(t, c, TypeStop, StopData{TaskID: "R"})
	seen := e.hub.waitFor(t, "stopped", taskDone("R"))
	if a := rawAck(t, seen, f.ID); a != nil && a["ok"] != true {
		t.Fatalf("stop ack: %v", a)
	}
	if e.h.getTask("R") != nil {
		t.Fatal("the stopped task is still tracked")
	}
}
