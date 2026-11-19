package update

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/synus/link/internal/hermes"
)

// fakeAgent is a minimal /v1/runs agent for the smoke run.
type fakeAgent struct {
	modelStatus string // readiness.checks.model.status ("" = not reported)
	startStatus int    // non-202 answer to POST /v1/runs
	startCode   string
	startMsg    string
	events      []map[string]any // SSE frames sent, then the stream closes
	hold        bool             // keep the stream open (no frames) until the client goes away
	status      string           // GET /v1/runs/{id} status
	statusErr   string
	starts      atomic.Int32
	stops       atomic.Int32
}

func (a *fakeAgent) server(t *testing.T) *hermes.Client {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/detailed", func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{"pid": 7}
		if a.modelStatus != "" {
			body["readiness"] = map[string]any{"checks": map[string]any{"model": map[string]any{"status": a.modelStatus}}}
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	mux.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, r *http.Request) {
		a.starts.Add(1)
		var rr map[string]any
		_ = json.NewDecoder(r.Body).Decode(&rr)
		if rr["input"] == "" || rr["instructions"] == "" {
			t.Errorf("smoke run without input/instructions: %v", rr)
		}
		if a.startStatus != 0 {
			w.WriteHeader(a.startStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": a.startMsg, "code": a.startCode}})
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"run_1","status":"queued"}`))
	})
	mux.HandleFunc("GET /v1/runs/run_1/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		for i, ev := range a.events {
			ev["seq"] = i
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "id: %d\ndata: %s\n\n", i, b)
		}
		w.(http.Flusher).Flush()
		if a.hold {
			<-r.Context().Done()
		}
	})
	mux.HandleFunc("GET /v1/runs/run_1", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": a.status, "error": a.statusErr})
	})
	mux.HandleFunc("POST /v1/runs/run_1/stop", func(w http.ResponseWriter, r *http.Request) {
		a.stops.Add(1)
		_, _ = w.Write([]byte(`{}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &hermes.Client{BaseURL: srv.URL, Key: func() string { return "k" }}
}

func ev(name string, kv ...string) map[string]any {
	m := map[string]any{"event": name, "run_id": "run_1"}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestAgentSmoke(t *testing.T) {
	cases := map[string]struct {
		agent  *fakeAgent
		status string
		starts int32
		stops  int32
	}{
		"completed": {agent: &fakeAgent{modelStatus: "ok", events: []map[string]any{
			ev("run.started"), ev("message.delta", "delta", "OK"), ev("run.completed", "output", "OK")}},
			status: SmokePassed, starts: 1},
		"old agent without readiness completes": {agent: &fakeAgent{events: []map[string]any{ev("run.completed")}},
			status: SmokePassed, starts: 1},
		"no model configured is skipped without a run": {agent: &fakeAgent{modelStatus: "degraded"},
			status: SmokeSkipped, starts: 0},
		"missing key is skipped": {agent: &fakeAgent{events: []map[string]any{
			ev("run.failed", "error", "Provider 'openrouter' is set in config.yaml but no API key was found")}},
			status: SmokeSkipped, starts: 1},
		"rate limit is skipped": {agent: &fakeAgent{events: []map[string]any{
			ev("run.failed", "error", "HTTP 429: rate limit exceeded")}},
			status: SmokeSkipped, starts: 1},
		"import error fails": {agent: &fakeAgent{events: []map[string]any{
			ev("run.failed", "error", "ModuleNotFoundError: No module named 'openai' (provider client)")}},
			status: SmokeFailed, starts: 1},
		"unknown run failure fails": {agent: &fakeAgent{events: []map[string]any{
			ev("run.failed", "error", "something broke")}},
			status: SmokeFailed, starts: 1},
		"admission 500 fails": {agent: &fakeAgent{startStatus: 500, startMsg: "internal"},
			status: SmokeFailed, starts: 1},
		"admission missing_model is skipped": {agent: &fakeAgent{startStatus: 400, startCode: "missing_model", startMsg: "x"},
			status: SmokeSkipped, starts: 1},
		"no runs api is skipped": {agent: &fakeAgent{startStatus: 404, startMsg: "not found"},
			status: SmokeSkipped, starts: 1},
		"busy agent is skipped": {agent: &fakeAgent{startStatus: 429, startMsg: "too many"},
			status: SmokeSkipped, starts: 1},
		"stream closes early, status completed": {agent: &fakeAgent{events: []map[string]any{ev("run.started")}, status: "completed"},
			status: SmokePassed, starts: 1},
		"stream closes early, status failed with provider error": {agent: &fakeAgent{status: "failed", statusErr: "authentication failed"},
			status: SmokeSkipped, starts: 1},
		"tool approval passes and stops the run": {agent: &fakeAgent{events: []map[string]any{
			ev("run.started"), ev("approval.request")}, hold: true},
			status: SmokePassed, starts: 1, stops: 1},
		"running at the deadline is skipped": {agent: &fakeAgent{events: []map[string]any{ev("run.started")}, hold: true, status: "running"},
			status: SmokeSkipped, starts: 1, stops: 1},
		"never picked up fails": {agent: &fakeAgent{hold: true, status: "queued"},
			status: SmokeFailed, starts: 1, stops: 1},
		"interrupted is skipped": {agent: &fakeAgent{events: []map[string]any{ev("run.interrupted")}},
			status: SmokeSkipped, starts: 1},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			a := c.agent
			cl := a.server(t)
			r := AgentSmoke(context.Background(), cl, 1500*time.Millisecond)
			if r.Status != c.status {
				t.Fatalf("status %q (%s: %v), want %q", r.Status, r.Reason, r.Cause, c.status)
			}
			if r.Reason == "" {
				t.Fatal("no reason")
			}
			if got := a.starts.Load(); got != c.starts {
				t.Fatalf("starts %d, want %d", got, c.starts)
			}
			if got := a.stops.Load(); got != c.stops {
				t.Fatalf("stops %d, want %d", got, c.stops)
			}
		})
	}
}

func TestAgentSmokeReasonIsPublic(t *testing.T) {
	a := fakeAgent{events: []map[string]any{ev("run.failed", "error", "Traceback /opt/synus/agent/secret.py line 3")}}
	r := AgentSmoke(context.Background(), a.server(t), time.Second)
	if r.Status != SmokeFailed || strings.Contains(r.Reason, "/opt") || strings.Contains(r.Reason, "Traceback") {
		t.Fatalf("%+v", r)
	}
}

func TestAgentSmokeDisabled(t *testing.T) {
	t.Setenv("SYNUS_AGENT_SMOKE", "off")
	a := fakeAgent{}
	if r := AgentSmoke(context.Background(), a.server(t), time.Second); r.Status != SmokeSkipped || a.starts.Load() != 0 {
		t.Fatalf("%+v", r)
	}
}

// smokeEnv is a fakeEnv whose versions answer the smoke run with a fixed result.
type smokeEnv struct {
	*fakeEnv
	results map[string]SmokeResult
}

func (s *smokeEnv) Smoke(context.Context) SmokeResult {
	s.rec("smoke@" + s.current)
	return s.results[s.current]
}

func TestApplySmokeFailureRollsBack(t *testing.T) {
	e := &smokeEnv{fakeEnv: newFake("1.0.0"), results: map[string]SmokeResult{
		"1.0.1": {Status: SmokeFailed, Reason: "the test run failed with an agent error"}}}
	e.bundle = goodSHA
	e.healthy["1.0.0"], e.healthy["1.0.1"] = true, true
	u := newUpdater(e.fakeEnv)
	u.Env = e
	res, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA)
	var ue *Error
	if err == nil || !asErr(err, &ue) || ue.Code != "health_failed_rolled_back" || !res.RolledBack || e.current != "1.0.0" {
		t.Fatalf("%+v %v", res, err)
	}
	if res.Smoke == nil || res.Smoke.Status != SmokeFailed {
		t.Fatalf("smoke not reported: %+v", res.Smoke)
	}
	// The rolled-back version is not smoke-tested again (health checks only).
	n := 0
	for _, c := range e.calls {
		if strings.HasPrefix(c, "smoke@") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("smoke calls %d: %v", n, e.calls)
	}
}

func TestApplySmokeSkippedKeepsUpdate(t *testing.T) {
	e := &smokeEnv{fakeEnv: newFake("1.0.0"), results: map[string]SmokeResult{
		"1.0.1": {Status: SmokeSkipped, Reason: "no model configured"}}}
	e.bundle = goodSHA
	e.healthy["1.0.1"] = true
	u := newUpdater(e.fakeEnv)
	u.Env = e
	res, err := u.Apply(context.Background(), "agent", "1.0.1", goodSHA)
	if err != nil || res.RolledBack || e.current != "1.0.1" || res.Smoke == nil || res.Smoke.Status != SmokeSkipped {
		t.Fatalf("%+v %v", res, err)
	}
}

func asErr(err error, target **Error) bool {
	for err != nil {
		if e, ok := err.(*Error); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
