package link

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

// capGate sits between the link and the fake agent and answers POST /v1/runs with the agent's
// real "at capacity" 429 until slots are allowed.
type capGate struct {
	mu       sync.Mutex
	allow    int
	attempts []string // Idempotency-Key (task id) of every start attempt, in order
	admitted []string
}

func (g *capGate) setAllow(n int) {
	g.mu.Lock()
	g.allow = n
	g.mu.Unlock()
}

func (g *capGate) snapshot() (attempts, admitted []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.attempts...), append([]string(nil), g.admitted...)
}

func withCapGate(t *testing.T, e *env) *capGate {
	t.Helper()
	target, _ := url.Parse(e.agent.srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	g := &capGate{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/runs" {
			key := r.Header.Get("Idempotency-Key")
			g.mu.Lock()
			g.attempts = append(g.attempts, key)
			ok := g.allow > 0
			if ok {
				g.allow--
				g.admitted = append(g.admitted, key)
			}
			g.mu.Unlock()
			if !ok {
				w.Header().Set("Retry-After", "1")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":{"message":"Too many concurrent runs (max 24)","type":"rate_limit_error","code":"rate_limit_exceeded"}}`))
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	// This cleanup runs before newEnv cancels the handler, so runs may still be streaming through
	// the proxy; Close alone would wait on those connections forever. Drop them first.
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	e.h.Agent.BaseURL = srv.URL
	return g
}

func rawAck(t *testing.T, fs []Frame, id string) map[string]any {
	t.Helper()
	for _, f := range fs {
		if ackFor(id)(f) {
			var m map[string]any
			_ = json.Unmarshal(f.Data, &m)
			return m
		}
	}
	t.Fatalf("no ack for %s", id)
	return nil
}

func taskStatus(taskID, status string) func(Frame) bool {
	return func(f Frame) bool {
		if f.Type != TypeEvent {
			return false
		}
		var e evt
		_ = json.Unmarshal(f.Data, &e)
		return e.Kind == KindTaskUpdate && e.TaskID == taskID && e.Payload["status"] == status
	}
}

func TestRunQueuedAtCapacityThenStarts(t *testing.T) {
	t.Setenv(RunQueueRetryEnv, "50ms")
	e := newEnv(t)
	g := withCapGate(t, e)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	f := e.hub.send(t, c, TypeRun, RunData{TaskID: "Q1", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "go Q1"}}})
	seen := e.hub.waitFor(t, "queued ack", ackFor(f.ID))
	a := rawAck(t, seen, f.ID)
	if a["ok"] != true || a["queued"] != true || a["queue_position"] != float64(1) {
		t.Fatalf("a run at capacity must be acked as queued: %v", a)
	}
	var queued map[string]any
	for _, ev := range events(t, seen) {
		if ev.Kind == KindTaskUpdate && ev.Payload["status"] == "queued" {
			queued = ev.Payload
		}
		if ev.Kind == KindTaskUpdate && ev.Payload["status"] == "failed" {
			t.Fatalf("a 429 must never fail the task: %v", ev.Payload)
		}
	}
	if queued == nil || !strings.HasPrefix(queued["status_text"].(string), "Waiting for a free slot on ") {
		t.Fatalf("queued task_update with status text expected: %s", summarize(seen))
	}
	if cp := e.h.Capacity(); cp.Queued != 1 || cp.MaxRuns != 24 || cp.Running != 0 {
		t.Fatalf("capacity while queued: %+v", cp)
	}

	g.setAllow(1)
	b := <-e.agent.started
	if b["input"] == nil || !strings.Contains(b["input"].(string), "go Q1") {
		t.Fatalf("queued run must start with its own request: %v", b)
	}
	e.hub.waitFor(t, "running", taskStatus("Q1", "running"))
	if cp := e.h.Capacity(); cp.Queued != 0 || cp.Running != 1 {
		t.Fatalf("capacity while running: %+v", cp)
	}
	rid := b["_run_id"].(string)
	e.agent.emit(rid, map[string]any{"event": "run.completed", "output": "ok"})
	e.agent.close(rid)
	done := e.hub.waitFor(t, "done", taskDone("Q1"))
	if ev := events(t, done); ev[len(ev)-1].Payload["status"] != "done" {
		t.Fatalf("%v", ev[len(ev)-1].Payload)
	}
	for _, fr := range done {
		if ackFor(f.ID)(fr) {
			t.Fatal("a queued run frame must be acked only once")
		}
	}
}

func TestRunQueueIsFIFOAndNewRunsDoNotOvertake(t *testing.T) {
	t.Setenv(RunQueueRetryEnv, "50ms")
	e := newEnv(t)
	g := withCapGate(t, e)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	for i, id := range []string{"A", "B", "C"} {
		f := e.hub.send(t, c, TypeRun, RunData{TaskID: id, ThreadID: "t-" + id, Messages: []ChatMessage{{Role: "user", Content: "go " + id}}})
		seen := e.hub.waitFor(t, "queued ack "+id, ackFor(f.ID))
		if a := rawAck(t, seen, f.ID); a["queued"] != true || a["queue_position"] != float64(i+1) {
			t.Fatalf("%s: %v", id, a)
		}
	}
	attempts, _ := g.snapshot()
	for _, k := range attempts {
		if k != "A" {
			t.Fatalf("runs behind the head must not try the agent first: %v", attempts)
		}
	}
	g.setAllow(3)
	var order []string
	for i := 0; i < 3; i++ {
		select {
		case b := <-e.agent.started:
			order = append(order, strings.TrimPrefix(b["input"].(string), "go "))
		case <-time.After(5 * time.Second):
			t.Fatalf("queued runs did not start: %v", order)
		}
	}
	if _, admitted := g.snapshot(); strings.Join(admitted, ",") != "A,B,C" {
		t.Fatalf("queue order: %v", admitted)
	}
}

func TestRunQueueStopWhileWaiting(t *testing.T) {
	t.Setenv(RunQueueRetryEnv, "50ms")
	e := newEnv(t)
	g := withCapGate(t, e)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	f := e.hub.send(t, c, TypeRun, RunData{TaskID: "S", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	e.hub.waitFor(t, "queued ack", ackFor(f.ID))
	e.hub.send(t, c, TypeStop, StopData{TaskID: "S"})
	seen := e.hub.waitFor(t, "stopped", taskDone("S"))
	if ev := events(t, seen); ev[len(ev)-1].Payload["status"] != "stopped" {
		t.Fatalf("%v", ev[len(ev)-1].Payload)
	}
	g.setAllow(1)
	select {
	case b := <-e.agent.started:
		t.Fatalf("a stopped queued run must never start: %v", b)
	case <-time.After(300 * time.Millisecond):
	}
	if cp := e.h.Capacity(); cp.Queued != 0 {
		t.Fatalf("%+v", cp)
	}
}

func TestRunQueueGivesUpAfterMaxWait(t *testing.T) {
	t.Setenv(RunQueueRetryEnv, "50ms")
	t.Setenv(RunQueueMaxWaitEnv, "300ms")
	e := newEnv(t)
	withCapGate(t, e)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	e.hub.send(t, c, TypeRun, RunData{TaskID: "X", ThreadID: "t", Messages: []ChatMessage{{Role: "user", Content: "x"}}})
	seen := e.hub.waitFor(t, "gave up", taskDone("X"))
	last := events(t, seen)[len(events(t, seen))-1].Payload
	msg, _ := last["error"].(string)
	if last["status"] != "failed" || !strings.Contains(msg, "no free slot on") || !strings.Contains(msg, "24 runs") {
		t.Fatalf("clear give-up failure expected: %v", last)
	}
}

func TestHermesIsBusy(t *testing.T) {
	cases := []struct {
		err  error
		busy bool
		max  int
	}{
		{&hermes.APIError{Status: 429, Code: "rate_limit_exceeded", Message: "Too many concurrent runs (max 24)"}, true, 24},
		{&hermes.APIError{Status: 503, Code: "gateway_draining", Message: "Gateway is draining existing work; retry shortly."}, true, 0},
		{&hermes.APIError{Status: 503, Message: "agent is busy"}, true, 0},
		{&hermes.APIError{Status: 401, Code: "invalid_api_key", Message: "bad key"}, false, 0},
		{&hermes.APIError{Status: 503, Code: "platform_unavailable", Message: "Platform adapter is not connected"}, false, 0},
		{errors.New("connection refused"), false, 0},
	}
	for i, c := range cases {
		if got := hermes.IsBusy(c.err); got != c.busy {
			t.Errorf("%d: IsBusy=%v want %v (%v)", i, got, c.busy, c.err)
		}
		if got := hermes.MaxRunsFrom(c.err); got != c.max {
			t.Errorf("%d: MaxRunsFrom=%d want %d", i, got, c.max)
		}
	}
}

func TestCapacityReadsAgentConfig(t *testing.T) {
	home := t.TempDir()
	writeFile(t, home+"/config.yaml", "gateway:\n  api_server:\n    max_concurrent_runs: 32\n")
	h := &Handler{Home: home}
	if cp := h.Capacity(); cp.MaxRuns != 32 || cp.Running != 0 || cp.Queued != 0 ||
		cp.MaxHelpers != maxAgentsPerTask || cp.HelpersRunning != 0 {
		t.Fatalf("%+v", cp)
	}
	raw, _ := json.Marshal(h.Capacity())
	for _, k := range []string{`"max_runs"`, `"running"`, `"queued"`, `"max_helpers"`, `"helpers_running"`} {
		if !strings.Contains(string(raw), k) {
			t.Fatalf("capacity json missing %s: %s", k, raw)
		}
	}
	h2 := &Handler{Home: t.TempDir()}
	t.Setenv(AgentMaxRunsEnv, "7")
	if cp := h2.Capacity(); cp.MaxRuns != 7 {
		t.Fatalf("env fallback: %+v", cp)
	}
}
