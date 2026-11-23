package link

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/link/internal/envelope"
	"github.com/synus/link/internal/hermes"
)

// replayAgent is a fake Hermes api_server that keeps each run's event log, so a stream can
// be re-attached with Last-Event-ID the way the real agent allows. It records the headers
// and bodies of every control call.
type replayAgent struct {
	srv *httptest.Server
	mu  sync.Mutex
	// per run
	events map[string][]map[string]any
	closed map[string]bool
	// recorded calls
	starts   []startCall
	calls    []ctlCall
	steerErr int // status to answer /steer with (0 = 200)
	nextRun  int
	idem     map[string]string // Idempotency-Key -> run id
	streams  int               // number of event streams opened
	lastIDs  []string          // Last-Event-ID of each stream
	gone     bool              // runs answer 404 (the agent forgot them)
}

type startCall struct {
	Body       map[string]any
	SessionKey string
	IdemKey    string
	RunID      string
}

type ctlCall struct {
	Route string
	RunID string
	Body  map[string]any
}

func newReplayAgent(t *testing.T) *replayAgent {
	a := &replayAgent{events: map[string][]map[string]any{}, closed: map[string]bool{}, idem: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(`{"status":"ok"}`)) })
	mux.HandleFunc("POST /v1/runs", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		key := r.Header.Get("Idempotency-Key")
		if id, ok := a.idem[key]; ok && key != "" {
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"run_id":"` + id + `","status":"started","replayed":true}`))
			return
		}
		a.nextRun++
		id := fmt.Sprintf("run_%d", a.nextRun)
		if key != "" {
			a.idem[key] = id
		}
		a.starts = append(a.starts, startCall{Body: body, SessionKey: r.Header.Get("X-Hermes-Session-Key"), IdemKey: key, RunID: id})
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"run_id":"` + id + `","status":"started","replayed":false}`))
	})
	mux.HandleFunc("GET /v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.gone {
			http.Error(w, `{"error":{"message":"not found","code":"run_not_found"}}`, http.StatusNotFound)
			return
		}
		st := "running"
		out := ""
		evs := a.events[id]
		if len(evs) > 0 {
			switch evs[len(evs)-1]["event"] {
			case "run.completed":
				st = "completed"
				out, _ = evs[len(evs)-1]["output"].(string)
			case "run.failed":
				st = "failed"
			}
		}
		b, _ := json.Marshal(map[string]any{"run_id": id, "status": st, "output": out, "execution_generation": 3, "pending_controls": []any{}})
		_, _ = w.Write(b)
	})
	mux.HandleFunc("GET /v1/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		a.mu.Lock()
		if a.gone {
			a.mu.Unlock()
			http.Error(w, `{"error":{"message":"not found","code":"run_not_found"}}`, http.StatusNotFound)
			return
		}
		a.streams++
		last := -1
		if v := r.Header.Get("Last-Event-ID"); v != "" {
			last, _ = strconv.Atoi(v)
		}
		a.lastIDs = append(a.lastIDs, r.Header.Get("Last-Event-ID"))
		a.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		_, _ = w.Write([]byte(": open\n\n"))
		fl.Flush()
		for {
			a.mu.Lock()
			evs := a.events[id]
			var batch []map[string]any
			for i := last + 1; i < len(evs); i++ {
				batch = append(batch, evs[i])
			}
			closed := a.closed[id]
			a.mu.Unlock()
			for _, ev := range batch {
				b, _ := json.Marshal(ev)
				fmt.Fprintf(w, "id: %d\ndata: %s\n\n", int(ev["seq"].(int)), b)
				last = ev["seq"].(int)
			}
			fl.Flush()
			if closed && len(batch) == 0 {
				_, _ = w.Write([]byte(": stream closed\n\n"))
				fl.Flush()
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(15 * time.Millisecond):
			}
		}
	})
	record := func(route string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			a.mu.Lock()
			a.calls = append(a.calls, ctlCall{Route: route, RunID: r.PathValue("id"), Body: body})
			code := 200
			if route == "steer" && a.steerErr != 0 {
				code = a.steerErr
			}
			a.mu.Unlock()
			if code != 200 {
				http.Error(w, `{"error":{"message":"Run is not currently accepting steer input","code":"run_not_accepting_steer"}}`, code)
				return
			}
			_, _ = w.Write([]byte(`{"status":"resolved","accepted":true}`))
		}
	}
	mux.HandleFunc("POST /v1/runs/{id}/steer", record("steer"))
	mux.HandleFunc("POST /v1/runs/{id}/clarify", record("clarify"))
	mux.HandleFunc("POST /v1/runs/{id}/approval", record("approval"))
	mux.HandleFunc("POST /v1/runs/{id}/stop", record("stop"))
	a.srv = httptest.NewServer(mux)
	t.Cleanup(a.srv.Close)
	return a
}

func (a *replayAgent) emit(runID string, ev map[string]any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	ev["seq"] = len(a.events[runID])
	ev["run_id"] = runID
	a.events[runID] = append(a.events[runID], ev)
}

func (a *replayAgent) closeRun(runID string) {
	a.mu.Lock()
	a.closed[runID] = true
	a.mu.Unlock()
}

func (a *replayAgent) client() *hermes.Client {
	return &hermes.Client{BaseURL: a.srv.URL, Key: func() string { return "k" }}
}

func (a *replayAgent) waitStart(t *testing.T, n int) startCall {
	t.Helper()
	for i := 0; i < 400; i++ {
		a.mu.Lock()
		if len(a.starts) >= n {
			s := a.starts[n-1]
			a.mu.Unlock()
			return s
		}
		a.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("agent never got run start #%d", n)
	return startCall{}
}

func (a *replayAgent) waitCall(t *testing.T, route string) ctlCall {
	t.Helper()
	for i := 0; i < 400; i++ {
		a.mu.Lock()
		for _, c := range a.calls {
			if c.Route == route {
				a.mu.Unlock()
				return c
			}
		}
		a.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("agent never got a %s call", route)
	return ctlCall{}
}

// newReplayEnv is newEnv with the replay agent.
func newReplayEnv(t *testing.T) (*env, *replayAgent) {
	e := newEnv(t)
	ra := newReplayAgent(t)
	e.h.Agent = ra.client()
	// Registered after the server's own cleanup, so it runs first: end every stream.
	t.Cleanup(func() {
		ra.mu.Lock()
		for id := range ra.events {
			ra.closed[id] = true
		}
		for i := 1; i <= ra.nextRun; i++ {
			ra.closed[fmt.Sprintf("run_%d", i)] = true
		}
		ra.mu.Unlock()
	})
	return e, ra
}

func runData(task, thread string, msgs ...ChatMessage) RunData {
	return RunData{TaskID: task, ThreadID: thread, Mode: "fast", Messages: msgs}
}

func userMsg(s string) ChatMessage { return ChatMessage{Role: "user", Content: s} }

func TestRunSendsSessionKeyAndIdempotencyAndOnlyNewInputOnFollowUp(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	e.hub.send(t, c, TypeRun, runData("t1", "thr-A", userMsg("first")))
	s1 := ra.waitStart(t, 1)
	if s1.SessionKey != "thr-A" || s1.IdemKey != "t1" {
		t.Fatalf("headers: %+v", s1)
	}
	ra.emit(s1.RunID, map[string]any{"event": "run.completed", "output": "ok"})
	ra.closeRun(s1.RunID)
	e.hub.waitFor(t, "t1 done", taskDone("t1"))

	// Follow-up on the same thread: the agent has the session, so history is not resent.
	e.hub.send(t, c, TypeRun, runData("t2", "thr-A", userMsg("first"), ChatMessage{Role: "assistant", Content: "ok"}, userMsg("second")))
	s2 := ra.waitStart(t, 2)
	if _, has := s2.Body["conversation_history"]; has {
		t.Fatalf("follow-up resent history: %v", s2.Body)
	}
	if !strings.HasSuffix(s2.Body["input"].(string), "second") || s2.SessionKey != "thr-A" || s2.IdemKey != "t2" {
		t.Fatalf("follow-up: %+v", s2)
	}
	ra.emit(s2.RunID, map[string]any{"event": "run.completed", "output": "ok2"})
	ra.closeRun(s2.RunID)
	e.hub.waitFor(t, "t2 done", taskDone("t2"))

	// A different thread still gets its history.
	e.hub.send(t, c, TypeRun, runData("t3", "thr-B", userMsg("x"), ChatMessage{Role: "assistant", Content: "y"}, userMsg("z")))
	s3 := ra.waitStart(t, 3)
	if h, _ := s3.Body["conversation_history"].([]any); len(h) != 2 {
		t.Fatalf("new thread history: %v", s3.Body)
	}
}

func TestSteerFrame(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	hello := e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	if !strings.Contains(string(hello[len(hello)-1].Data), `"steer"`) {
		t.Fatalf("hello caps lack steer: %s", hello[len(hello)-1].Data)
	}
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("go")))
	s := ra.waitStart(t, 1)

	fr := e.hub.send(t, c, TypeSteer, SteerData{TaskID: "t1", MessageID: "m9", Text: "also say hi"})
	ack := lastAck(t, e.hub.waitFor(t, "steer ack", ackFor(fr.ID)))
	if !ack.OK {
		t.Fatalf("steer ack: %+v", ack)
	}
	call := ra.waitCall(t, "steer")
	if call.RunID != s.RunID || call.Body["input"] != "also say hi" {
		t.Fatalf("steer call: %+v", call)
	}
	// The agent's run.steered event shows up as a step.
	ra.emit(s.RunID, map[string]any{"event": "run.steered", "accepted": true})
	seen := e.hub.waitFor(t, "steer step", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), "Your message reached the agent")
	})
	_ = seen
	if call.Body["message_id"] != "m9" {
		t.Fatalf("steer call lacks message_id: %+v", call.Body)
	}
	// steer.delivered becomes a steer_read event for the hub.
	ra.emit(s.RunID, map[string]any{"event": "steer.delivered", "message_ids": []string{"m9"}, "at": 1794487300123})
	sr := e.hub.waitFor(t, "steer_read", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), KindSteerRead)
	})
	ev := events(t, sr)
	last := ev[len(ev)-1]
	if last.Kind != KindSteerRead || last.TaskID != "t1" || last.Payload["at"] != float64(1794487300123) {
		t.Fatalf("steer_read: %+v", last)
	}
	if ids, _ := last.Payload["message_ids"].([]any); len(ids) != 1 || ids[0] != "m9" {
		t.Fatalf("steer_read ids: %+v", last.Payload)
	}

	// Unknown task: not_running.
	fr = e.hub.send(t, c, TypeSteer, SteerData{TaskID: "nope", Text: "x"})
	f := findFrame(t, e.hub.waitFor(t, "steer nope", ackFor(fr.ID)), ackFor(fr.ID))
	if !strings.Contains(string(f.Data), `"code":"not_running"`) || !strings.Contains(string(f.Data), `"ok":false`) {
		t.Fatalf("not running ack: %s", f.Data)
	}

	// The run stopped accepting messages (409): not_running too.
	ra.mu.Lock()
	ra.steerErr = 409
	ra.mu.Unlock()
	fr = e.hub.send(t, c, TypeSteer, SteerData{TaskID: "t1", Text: "late"})
	f = findFrame(t, e.hub.waitFor(t, "steer 409", ackFor(fr.ID)), ackFor(fr.ID))
	if !strings.Contains(string(f.Data), `"code":"not_running"`) {
		t.Fatalf("409 ack: %s", f.Data)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "done"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "done", taskDone("t1"))
}

func TestClarifyRequestAndAnswer(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("pick")))
	s := ra.waitStart(t, 1)
	// Shape of the real fixture (testdata/hermes/run_clarify.json).
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "kind": "clarify", "prompt_id": "40d746f4ad", "execution_generation": 1,
		"question": "Which colour?\nReply \"skip\" to skip this question.", "choices": []string{"blue (Recommended)", "green"}, "multi_select": false})
	seen := e.hub.waitFor(t, "clarify_request", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), KindClarify)
	})
	ev := events(t, seen)
	cl := ev[len(ev)-1].Payload
	if cl["clarify_id"] != "40d746f4ad" || cl["question"] != "Which colour?" {
		t.Fatalf("clarify payload: %v", cl)
	}
	fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: "40d746f4ad", Decision: DecisionAnswer, Text: "green"})
	if a := lastAck(t, e.hub.waitFor(t, "respond ack", ackFor(fr.ID))); !a.OK {
		t.Fatalf("%+v", a)
	}
	call := ra.waitCall(t, "clarify")
	if call.RunID != s.RunID || call.Body["answer"] != "green" || call.Body["request_id"] != "40d746f4ad" || call.Body["execution_generation"] != float64(1) || len(call.Body) != 3 {
		t.Fatalf("clarify call: %+v", call)
	}
	// Answering a clarify without text is refused.
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "c2", "execution_generation": 1, "question": "again?"})
	e.hub.waitFor(t, "second clarify", func(f Frame) bool { return f.Type == TypeEvent && strings.Contains(string(f.Data), `"c2"`) })
	fr = e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: "c2", Decision: DecisionDeny})
	if a := lastAck(t, e.hub.waitFor(t, "bad answer ack", ackFor(fr.ID))); a.OK {
		t.Fatalf("clarify accepted a deny")
	}
	ra.emit(s.RunID, map[string]any{"event": "run.cancelled"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "stopped", taskDone("t1"))
}

func TestApprovalChoices(t *testing.T) {
	for _, tc := range []struct {
		name, decision, choice, want string
		ok                           bool
	}{
		{"once default", "approve", "", "once", true},
		{"session", "approve", "session", "session", true},
		{"always", "approve", "always", "always", true},
		{"deny", "deny", "", "deny", true},
		{"approve with deny choice", "approve", "deny", "deny", true},
		{"junk choice", "approve", "root", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, ra := newReplayEnv(t)
			c := e.start(t)
			e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
			e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("clean")))
			s := ra.waitStart(t, 1)
			// Shape of the real fixture (run_approval_approve.json).
			ra.emit(s.RunID, map[string]any{"event": "approval.request", "kind": "approval", "prompt_id": "78b8cac7", "execution_generation": 4,
				"command": "rm -rf ./x", "description": "recursive delete", "choices": []string{"once", "deny", "session", "always"}})
			seen := e.hub.waitFor(t, "approval_request", func(f Frame) bool {
				return f.Type == TypeEvent && strings.Contains(string(f.Data), KindApproval)
			})
			ev := events(t, seen)
			ap := ev[len(ev)-1].Payload
			if ap["approval_id"] != "78b8cac7" || ap["kind"] != "command" || ap["source"] != "chat" {
				t.Fatalf("approval payload: %v", ap)
			}
			if ch, _ := ap["choices"].([]any); len(ch) != 4 {
				t.Fatalf("choices not forwarded: %v", ap)
			}
			fr := e.hub.send(t, c, TypeRespond, RespondData{TaskID: "t1", ApprovalID: "78b8cac7", Decision: tc.decision, Choice: tc.choice})
			a := lastAck(t, e.hub.waitFor(t, "respond ack", ackFor(fr.ID)))
			if a.OK != tc.ok {
				t.Fatalf("ack %+v", a)
			}
			if tc.ok {
				call := ra.waitCall(t, "approval")
				if call.Body["choice"] != tc.want || call.Body["request_id"] != "78b8cac7" || call.Body["execution_generation"] != float64(4) || len(call.Body) != 3 {
					t.Fatalf("approval call: %+v", call)
				}
			}
			ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "x"})
			ra.closeRun(s.RunID)
			e.hub.waitFor(t, "done", taskDone("t1"))
		})
	}
}

func TestApprovalChoiceNotOffered(t *testing.T) {
	if _, err := approvalChoice(RespondData{Decision: "approve", Choice: "always"}, pendingControl{choices: []string{"once", "deny"}}); err == nil {
		t.Fatal("always accepted although the agent only offered once/deny")
	}
	if c, err := approvalChoice(RespondData{Decision: "approve", Choice: "always"}, pendingControl{}); err != nil || c != "always" {
		t.Fatalf("%q %v", c, err)
	}
}

func TestToolFailedProgressAndFinalFallback(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("go")))
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "tool.started", "tool": "terminal", "preview": "ls /nope", "tool_call_id": "c1"})
	ra.emit(s.RunID, map[string]any{"event": "tool.progress", "tool_name": "terminal", "delta": "listing", "tool_call_id": "c1"})
	ra.emit(s.RunID, map[string]any{"event": "tool.failed", "tool": "terminal", "tool_call_id": "c1", "error": "No such file"})
	// Real agents mark a failed tool as tool.completed error:true.
	ra.emit(s.RunID, map[string]any{"event": "tool.started", "tool": "terminal", "preview": "ls /x", "tool_call_id": "c2"})
	ra.emit(s.RunID, map[string]any{"event": "tool.completed", "tool": "terminal", "tool_call_id": "c2", "error": true})
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "I could "})
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "not list it."})
	// run.completed without output: the streamed text becomes the final message.
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "completed": true})
	ra.closeRun(s.RunID)
	seen := e.hub.waitFor(t, "done", taskDone("t1"))
	var steps []map[string]any
	var msg map[string]any
	for _, ev := range events(t, seen) {
		switch ev.Kind {
		case KindStep:
			steps = append(steps, ev.Payload)
		case KindMessage:
			msg = ev.Payload
		}
	}
	states := ""
	for _, st := range steps {
		states += fmt.Sprint(st["step_id"], ":", st["state"], ",")
	}
	if states != "c1:running,c1:running,c1:error,c2:running,c2:error," {
		t.Fatalf("steps: %s", states)
	}
	if steps[2]["detail"] != "No such file" || steps[2]["title"] != "ls /nope" {
		t.Fatalf("tool.failed step: %v", steps[2])
	}
	if msg == nil || msg["content"] != "I could not list it." {
		t.Fatalf("final message fallback: %v", msg)
	}
}

func TestReattachAfterRestart(t *testing.T) {
	e, ra := newReplayEnv(t)
	ctx1, stop1 := context.WithCancel(context.Background())
	e.h.Base = ctx1
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr-R", userMsg("long job")))
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "part one. "})
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "part two. "})
	e.hub.waitFor(t, "second delta", func(f Frame) bool {
		return f.Type == TypeEvent && strings.Contains(string(f.Data), "part two")
	})
	// persisted before the process dies
	statePath := filepath.Join(filepath.Dir(e.h.RulesFile), "runs.json")
	deadline := time.Now().Add(3 * time.Second)
	for {
		b, _ := os.ReadFile(statePath)
		if strings.Contains(string(b), `"last_seq":1`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("lastSeq not persisted: %s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// "Restart": the first link process goes away; the agent keeps running the job.
	stop1()
	time.Sleep(400 * time.Millisecond) // lets the old process trailing save land
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "part three."})

	// A new Handler (new process) over the same state dir with a fresh hub.
	hub2 := newFakeHub(t)
	log := slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx2, cancel2 := context.WithCancel(context.Background())
	t.Cleanup(cancel2)
	h2 := &Handler{Log: log, NodeID: "node-1", LinkVersion: "test", AgentVersion: func() string { return "1" },
		Seal: e.kp, Store: e.h.Store, Home: e.home, Base: ctx2, RulesFile: e.h.RulesFile,
		Replay: &envelope.Replay{Path: filepath.Join(e.home, "link", "replay2.json")}, Agent: ra.client()}
	c2 := &Client{URL: hub2.wsURL(), Token: testNodeToken, Log: log, H: h2, HeartbeatEvery: time.Hour,
		Backoff: &Backoff{Min: time.Second, Max: 8 * time.Second, Rand: func() float64 { return 0 }}}
	runCtx, runCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c2.Run(runCtx); close(done) }()
	t.Cleanup(func() { runCancel(); <-done })
	hub2.conn(t)
	hf := hub2.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	var hello struct {
		Active []string `json:"active_tasks"`
		Caps   []string `json:"caps"`
	}
	_ = json.Unmarshal(hf[len(hf)-1].Data, &hello)
	if len(hello.Active) != 1 || hello.Active[0] != "t1" {
		t.Fatalf("active_tasks after restart: %s", hf[len(hf)-1].Data)
	}
	for _, want := range []string{CapReattach, CapSessions, CapClarify, CapApprovalChoices, CapSteer} {
		found := false
		for _, c := range hello.Caps {
			found = found || c == want
		}
		if !found {
			t.Errorf("hello caps lack %s: %v", want, hello.Caps)
		}
	}

	// Only what the first process had not seen is delivered; the run then finishes.
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "part one. part two. part three."})
	ra.closeRun(s.RunID)
	seen := hub2.waitFor(t, "t1 done after restart", taskDone("t1"))
	var deltas []string
	var final string
	for _, ev := range events(t, seen) {
		if ev.Kind == KindDelta {
			deltas = append(deltas, ev.Payload["text"].(string))
		}
		if ev.Kind == KindMessage {
			final, _ = ev.Payload["content"].(string)
		}
	}
	if strings.Join(deltas, "|") != "part three." {
		t.Fatalf("deltas after re-attach: %v (replay must start after the saved seq)", deltas)
	}
	if final != "part one. part two. part three." {
		t.Fatalf("final: %q", final)
	}
	ra.mu.Lock()
	lastID := ra.lastIDs[len(ra.lastIDs)-1]
	ra.mu.Unlock()
	if lastID != "1" {
		t.Fatalf("re-attach Last-Event-ID = %q, want 1", lastID)
	}
	for i := 0; i < 100 && h2.getTask("t1") != nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	var b []byte
	for i := 0; i < 100; i++ {
		b, _ = os.ReadFile(statePath)
		if !strings.Contains(string(b), `"run_id"`) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(string(b), `"run_id"`) {
		t.Fatalf("finished task still in runs.json: %s", b)
	}
}

func TestReattachRunLostByAgentFailsTask(t *testing.T) {
	e, ra := newReplayEnv(t)
	statePath := filepath.Join(filepath.Dir(e.h.RulesFile), "runs.json")
	_ = os.MkdirAll(filepath.Dir(statePath), 0o700)
	_ = os.WriteFile(statePath, []byte(`{"tasks":{"tx":{"task_id":"tx","thread_id":"th","run_id":"run_gone","last_seq":4,"started_at":1}},"threads":{}}`), 0o600)
	ra.mu.Lock()
	ra.gone = true
	ra.mu.Unlock()
	e.start(t)
	seen := e.hub.waitFor(t, "tx failed", taskDone("tx"))
	last := events(t, seen)
	if p := last[len(last)-1].Payload; p["status"] != "failed" || !strings.Contains(p["error"].(string), "no longer has this run") {
		t.Fatalf("%v", p)
	}
}

func TestStreamBufferedWhileDisconnectedAndMerged(t *testing.T) {
	h := &Handler{Log: slog.New(slog.NewTextHandler(&syncBuf{}, nil))}
	for i := 0; i < 50; i++ {
		h.sendStream(event(&taskState{taskID: "t"}, KindDelta, map[string]any{"message_id": "m", "text": "ab"}))
	}
	h.mu.Lock()
	n := len(h.pending)
	merged := ""
	if n == 1 {
		merged = h.pending[0].data.(streamEvent)["payload"].(map[string]any)["text"].(string)
	}
	h.mu.Unlock()
	if n != 1 || len(merged) != 100 {
		t.Fatalf("consecutive deltas not merged: %d entries, %d bytes", n, len(merged))
	}
	// Many distinct steps: bounded, newest kept, a terminal frame is never evicted.
	h.sendOrQueue(TypeEvent, map[string]any{"kind": "task_update", "marker": "terminal"})
	for i := 0; i < 400; i++ {
		h.sendStream(event(&taskState{taskID: "t"}, KindStep, map[string]any{"step_id": fmt.Sprint(i)}))
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	streams, terminal := 0, 0
	for _, p := range h.pending {
		if _, ok := p.data.(streamEvent); ok {
			streams++
		} else if m, ok := p.data.(map[string]any); ok && m["marker"] == "terminal" {
			terminal++
		}
	}
	if streams > maxBufferedStream || terminal != 1 {
		t.Fatalf("buffer: %d stream events (max %d), %d terminal", streams, maxBufferedStream, terminal)
	}
	lastStep := h.pending[len(h.pending)-1].data.(streamEvent)["payload"].(map[string]any)["step_id"]
	if lastStep != "399" {
		t.Fatalf("newest stream event lost: %v", lastStep)
	}
}

func TestBufferedStreamFlushedInOrderOnReconnect(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("go")))
	s := ra.waitStart(t, 1)
	e.hub.waitFor(t, "running", func(f Frame) bool { return f.Type == TypeEvent && strings.Contains(string(f.Data), `"running"`) })
	e.h.SetSession(nil) // connection lost
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "while "})
	ra.emit(s.RunID, map[string]any{"event": "message.delta", "delta": "away"})
	ra.emit(s.RunID, map[string]any{"event": "run.completed", "output": "while away"})
	ra.closeRun(s.RunID)
	deadline := time.Now().Add(5 * time.Second)
	for e.h.getTask("t1") != nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	e.h.mu.Lock()
	kinds := ""
	for _, p := range e.h.pending {
		b, _ := json.Marshal(p.data)
		var ev evt
		_ = json.Unmarshal(b, &ev)
		kinds += ev.Kind + ","
	}
	e.h.mu.Unlock()
	if kinds != "delta,task_summary,message,task_update," {
		t.Fatalf("queued while disconnected (merged delta, then terminal frames in order): %s", kinds)
	}
}

func TestClarifyFormFields(t *testing.T) {
	long := strings.Repeat("é", 100)
	for _, tc := range []struct {
		name, form, origin, label string
		wantForm, wantOrigin      string
		wantLabelLen              int
	}{
		{"valid", "vault_login", "https://Proton.me", "  Proton – work ", "vault_login", "https://proton.me", len([]rune("Proton – work"))},
		{"slash and port", "vault_login", "https://a.example:8443/", "x", "vault_login", "https://a.example:8443", 1},
		{"localhost http", "vault_login", "http://localhost:3000", "x", "vault_login", "http://localhost:3000", 1},
		{"loopback http", "vault_login", "http://127.0.0.1", "x", "vault_login", "http://127.0.0.1", 1},
		{"label cut", "vault_login", "https://a.com", long, "vault_login", "https://a.com", 80},
		{"http remote", "vault_login", "http://a.com", "x", "", "", 0},
		{"path", "vault_login", "https://a.com/login", "x", "", "", 0},
		{"query", "vault_login", "https://a.com?x=1", "x", "", "", 0},
		{"fragment", "vault_login", "https://a.com#f", "x", "", "", 0},
		{"userinfo", "vault_login", "https://u:p@a.com", "x", "", "", 0},
		{"scheme", "vault_login", "ftp://a.com", "x", "", "", 0},
		{"no host", "vault_login", "https://", "x", "", "", 0},
		{"bad form", "other", "https://a.com", "x", "", "", 0},
		{"no form", "", "https://a.com", "x", "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, o, l := clarifyForm(tc.form, tc.origin, tc.label)
			if f != tc.wantForm || o != tc.wantOrigin || len([]rune(l)) != tc.wantLabelLen {
				t.Fatalf("got %q %q %q", f, o, l)
			}
		})
	}
}

func TestClarifyFormEmittedAndPending(t *testing.T) {
	e, ra := newReplayEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	e.hub.send(t, c, TypeRun, runData("t1", "thr", userMsg("login")))
	s := ra.waitStart(t, 1)
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "f1", "execution_generation": 1,
		"question": "I need a proton.me login.", "form": "vault_login", "origin": "https://proton.me/", "suggested_label": " Proton "})
	seen := e.hub.waitFor(t, "form clarify", func(f Frame) bool { return f.Type == TypeEvent && strings.Contains(string(f.Data), `"f1"`) })
	ev := events(t, seen)
	cl := ev[len(ev)-1].Payload
	if cl["form"] != "vault_login" || cl["origin"] != "https://proton.me" || cl["suggested_label"] != "Proton" {
		t.Fatalf("form payload: %v", cl)
	}
	ra.emit(s.RunID, map[string]any{"event": "clarify.request", "prompt_id": "f2", "execution_generation": 1,
		"question": "bad", "form": "vault_login", "origin": "https://proton.me/x", "suggested_label": "P"})
	seen = e.hub.waitFor(t, "bad clarify", func(f Frame) bool { return f.Type == TypeEvent && strings.Contains(string(f.Data), `"f2"`) })
	ev = events(t, seen)
	cl = ev[len(ev)-1].Payload
	if _, ok := cl["form"]; ok {
		t.Fatalf("invalid origin kept form: %v", cl)
	}
	if _, ok := cl["origin"]; ok {
		t.Fatalf("invalid origin kept: %v", cl)
	}
	ra.emit(s.RunID, map[string]any{"event": "run.cancelled"})
	ra.closeRun(s.RunID)
	e.hub.waitFor(t, "stopped", taskDone("t1"))
}
