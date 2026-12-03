package cloudagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/files"
	"github.com/synus/hub/internal/llm"
	"github.com/synus/hub/internal/store"
	"github.com/synus/hub/internal/tools"
	"github.com/synus/hub/internal/wire"
)

// ---- fakes ----

type event struct {
	UserID, ThreadID, Kind string
	Payload                map[string]any
}

type fakeEmitter struct {
	mu  sync.Mutex
	evs []event
}

func (f *fakeEmitter) Emit(_ context.Context, userID, threadID, kind string, payload any) {
	raw, _ := json.Marshal(payload)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	f.mu.Lock()
	f.evs = append(f.evs, event{userID, threadID, kind, m})
	f.mu.Unlock()
}

func (f *fakeEmitter) all() []event {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]event(nil), f.evs...)
}

func (f *fakeEmitter) kinds() []string {
	var k []string
	for _, e := range f.all() {
		k = append(k, e.Kind)
	}
	return k
}

func (f *fakeEmitter) ofKind(kind string) []event {
	var out []event
	for _, e := range f.all() {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// fakeLLM scripts model turns: script gets the 1-based call number.
type fakeLLM struct {
	mu     sync.Mutex
	calls  []llm.Request
	script func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error)
}

func (f *fakeLLM) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	f.mu.Lock()
	// Copy the messages: the agent keeps appending to its slice.
	req.Messages = append([]llm.Message(nil), req.Messages...)
	f.calls = append(f.calls, req)
	n := len(f.calls)
	f.mu.Unlock()
	m, err := f.script(n, req, onDelta)
	return m, llm.Usage{}, err
}

func (f *fakeLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

func (f *fakeLLM) requests() []llm.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]llm.Request(nil), f.calls...)
}

func call(id, name, args string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: name, Arguments: json.RawMessage(args)}
}

type fakeMemory struct {
	mu        sync.Mutex
	indexed   []string
	summaries []string
}

func (m *fakeMemory) BuildContext(_ context.Context, _, query, _ string, _ map[string]bool) wire.RunContext {
	return wire.RunContext{
		Memory:  []wire.MemorySnippet{{Source: "task_summary", Text: "user prefers metric units (query was: " + query + ")"}},
		Servers: []wire.ServerRef{{ID: "n1", Name: "my-vps", Status: "offline"}},
	}
}

func (m *fakeMemory) IndexMessage(_ context.Context, _ string, msg contracts.Message) {
	m.mu.Lock()
	m.indexed = append(m.indexed, msg.Content)
	m.mu.Unlock()
}

func (m *fakeMemory) IndexSummary(_ context.Context, _ string, _ contracts.Task, s string) {
	m.mu.Lock()
	m.summaries = append(m.summaries, s)
	m.mu.Unlock()
}

type harness struct {
	t     *testing.T
	st    contracts.Store
	em    *fakeEmitter
	mem   *fakeMemory
	fs    *files.FS
	agent *Agent
	user  string
}

func newHarness(t *testing.T, mut func(*Config)) *harness {
	t.Helper()
	st := sharedStore(t)
	u, err := st.CreateUser(context.Background(), randomHex(6)+"@example.com", "A", "h")
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, st: st, em: &fakeEmitter{}, mem: &fakeMemory{}, fs: files.NewFS(t.TempDir()), user: u.ID}
	cfg := Config{Store: st, Emit: h.em, Memory: h.mem, Files: h.fs,
		Tools: &tools.Set{Files: h.fs, Search: &tools.Searcher{}, Fetch: tools.NewFetcher(&tools.Guard{})}}
	if mut != nil {
		mut(&cfg)
	}
	h.agent = New(cfg)
	t.Cleanup(h.agent.Close)
	return h
}

// task creates a thread, the user's message and a queued cloud task.
func (h *harness) task(prompt string) contracts.Task {
	h.t.Helper()
	ctx := context.Background()
	th, err := h.st.CreateThread(ctx, h.user, contracts.Thread{ID: randomHex(8), Title: "t", NodeID: NodeID})
	if err != nil {
		h.t.Fatal(err)
	}
	tk, err := h.st.CreateTask(ctx, contracts.Task{UserID: h.user, ID: randomHex(8), ThreadID: th.ID, NodeID: NodeID,
		Title: prompt, Status: contracts.TaskQueued, Mode: "fast", Model: "fake-model"})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.st.SaveMessage(ctx, h.user, contracts.Message{ID: randomHex(8), ThreadID: th.ID, Role: "user", Content: prompt, TaskID: tk.ID, CreatedAt: time.Now().UTC()}); err != nil {
		h.t.Fatal(err)
	}
	return tk
}

func (h *harness) start(tk contracts.Task, c llm.Client) error {
	return h.agent.Start(Input{Task: tk, Client: c, Model: "fake-model"})
}

func (h *harness) waitStatus(taskID string, want ...string) contracts.Task {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var cur contracts.Task
	for time.Now().Before(deadline) {
		var err error
		cur, err = h.st.GetTask(context.Background(), h.user, taskID)
		if err == nil {
			for _, w := range want {
				if cur.Status == w {
					return cur
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("task %s: status %q, want one of %v (events: %v)", taskID, cur.Status, want, h.em.kinds())
	return cur
}

// ---- tests ----

func TestMultiStepToolLoop(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("Write me a short plan as a Word document")
	fake := &fakeLLM{script: func(n int, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, error) {
		switch n {
		case 1:
			_ = onDelta(llm.Delta{Text: "Let me draft that. "})
			return llm.Message{Role: "assistant", Content: "Let me draft that. ", ToolCalls: []llm.ToolCall{
				call("c1", "create_file", `{"kind":"docx","filename":"plan","content":"# Plan\n\n- step one\n- step two"}`),
				call("c2", "no_such_tool", `{}`),
			}}, nil
		default:
			last := req.Messages[len(req.Messages)-1]
			if last.Role != "tool" {
				t.Errorf("turn %d should end with tool results, got %q", n, last.Role)
			}
			for _, w := range []string{"Hello ", "world"} {
				_ = onDelta(llm.Delta{Text: w})
			}
			return llm.Message{Role: "assistant", Content: "Hello world"}, nil
		}
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	h.agent.Wait() // the summary is written just after the status flips to done
	done, err := h.st.GetTask(context.Background(), h.user, tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.StepsDone != 2 {
		t.Errorf("steps_done = %d, want 2", done.StepsDone)
	}
	if done.FinishedAt.IsZero() || done.Summary != "Hello world" {
		t.Errorf("finished=%v summary=%q", done.FinishedAt, done.Summary)
	}

	// Second request carries the assistant turn with its tool calls and both results.
	reqs := fake.requests()
	if len(reqs) != 2 {
		t.Fatalf("model calls = %d", len(reqs))
	}
	if len(reqs[0].Tools) != 6 || reqs[0].Model != "fake-model" || reqs[0].MaxTokens <= 0 {
		t.Errorf("request 0: tools=%d model=%q max=%d", len(reqs[0].Tools), reqs[0].Model, reqs[0].MaxTokens)
	}
	sys := reqs[0].Messages[0]
	if sys.Role != "system" || !strings.Contains(sys.Content, "user prefers metric units") || !strings.Contains(sys.Content, "my-vps") ||
		!strings.Contains(sys.Content, "untrusted") {
		t.Errorf("system prompt = %q", sys.Content)
	}
	if got := reqs[0].Messages[len(reqs[0].Messages)-1]; got.Role != "user" || !strings.Contains(got.Content, "Word document") {
		t.Errorf("last history message = %+v", got)
	}
	m2 := reqs[1].Messages
	var tools []llm.Message
	for _, m := range m2 {
		if m.Role == "tool" {
			tools = append(tools, m)
		}
	}
	if len(tools) != 2 || tools[0].ToolCallID != "c1" || !strings.Contains(tools[0].Content, "plan.docx") ||
		tools[1].ToolCallID != "c2" || !strings.HasPrefix(tools[1].Content, "Error: unknown tool") {
		t.Errorf("tool messages = %+v", tools)
	}

	// Events: same vocabulary as node runs, plus file.
	kinds := h.em.kinds()
	if kinds[0] != wire.KindTaskUpdate || h.em.all()[0].Payload["status"] != "running" {
		t.Errorf("first event = %v %v", kinds[0], h.em.all()[0].Payload)
	}
	steps := h.em.ofKind(wire.KindStep)
	if len(steps) != 4 { // running+done for create_file, running+error for the unknown tool
		t.Fatalf("step events = %d", len(steps))
	}
	if steps[0].Payload["state"] != "running" || steps[0].Payload["tool"] != "create_file" || steps[1].Payload["state"] != "done" ||
		steps[3].Payload["state"] != "error" {
		t.Errorf("steps = %+v", steps)
	}
	fev := h.em.ofKind(wire.KindFile)
	if len(fev) != 1 {
		t.Fatalf("file events = %d", len(fev))
	}
	file := fev[0].Payload["file"].(map[string]any)
	if fev[0].Payload["task_id"] != tk.ID || file["name"] != "plan.docx" || file["task_id"] != tk.ID {
		t.Errorf("file event = %+v", fev[0].Payload)
	}
	if _, data, err := h.fs.Get(context.Background(), h.user, file["id"].(string)); err != nil || len(data) == 0 {
		t.Errorf("stored file: %v", err)
	}
	var deltas []string
	msgID := ""
	for _, e := range h.em.ofKind(wire.KindDelta) {
		deltas = append(deltas, e.Payload["text"].(string))
		if e.Payload["message_id"] == "" {
			t.Error("delta without message_id")
		}
		msgID = e.Payload["message_id"].(string)
	}
	if strings.Join(deltas, "") != "Let me draft that. Hello world" {
		t.Errorf("deltas = %q", deltas)
	}
	msgs := h.em.ofKind(wire.KindMessage)
	if len(msgs) != 1 || msgs[0].Payload["content"] != "Hello world" || msgs[0].Payload["role"] != "assistant" || msgs[0].Payload["id"] != msgID {
		t.Errorf("message events = %+v (delta message id %s)", msgs, msgID)
	}
	updates := h.em.ofKind(wire.KindTaskUpdate)
	if last := updates[len(updates)-1].Payload; last["status"] != "done" || last["node_id"] != "cloud" {
		t.Errorf("last task_update = %+v", last)
	}
	// The reply is in the thread and in memory.
	hist, _ := h.st.ListMessages(context.Background(), h.user, tk.ThreadID)
	if len(hist) != 2 || hist[1].Role != "assistant" || hist[1].TaskID != tk.ID {
		t.Errorf("history = %+v", hist)
	}
	if len(h.mem.indexed) != 1 || len(h.mem.summaries) != 1 {
		t.Errorf("memory writes: %v %v", h.mem.indexed, h.mem.summaries)
	}
}

func TestStepLimit(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("loop forever")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c", "read_file", `{"file_id":"nope"}`)}}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	failed := h.waitStatus(tk.ID, contracts.TaskFailed)
	h.agent.Wait()
	if !strings.Contains(failed.Error, fmt.Sprintf("%d steps", MaxSteps)) {
		t.Errorf("error = %q", failed.Error)
	}
	reqs := fake.requests()
	if len(reqs) != MaxSteps {
		t.Fatalf("model calls = %d, want %d", len(reqs), MaxSteps)
	}
	if len(reqs[0].Tools) == 0 || len(reqs[MaxSteps-2].Tools) == 0 {
		t.Error("tools must be offered before the last turn")
	}
	if len(reqs[MaxSteps-1].Tools) != 0 {
		t.Error("the last turn must not offer tools so the model has to answer")
	}
	if failed.StepsDone != MaxSteps-1 {
		t.Errorf("steps_done = %d", failed.StepsDone)
	}
	if n := len(h.em.ofKind(wire.KindMessage)); n != 0 {
		t.Errorf("no assistant message expected, got %d", n)
	}
}

func TestStepLimitStillAnswersWhenModelObeys(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("research")
	fake := &fakeLLM{script: func(n int, req llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		if len(req.Tools) > 0 {
			return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c", "read_file", `{"file_id":"x"}`)}}, nil
		}
		return llm.Message{Role: "assistant", Content: "final answer without tools"}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	h.waitStatus(tk.ID, contracts.TaskDone)
	if n := len(fake.requests()); n != MaxSteps {
		t.Errorf("model calls = %d", n)
	}
}

func TestStopCancelsRun(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("slow")
	started := make(chan struct{})
	// A client that honours ctx like the real gateway does.
	blocking := &ctxClient{started: started}
	if err := h.start(tk, blocking); err != nil {
		t.Fatal(err)
	}
	<-started
	if h.agent.Stop("someone-else", tk.ID) {
		t.Error("another user must not be able to stop the run")
	}
	if !h.agent.Stop(h.user, tk.ID) {
		t.Fatal("Stop returned false for a running task")
	}
	stopped := h.waitStatus(tk.ID, contracts.TaskStopped, contracts.TaskFailed)
	if stopped.Status != contracts.TaskStopped {
		t.Fatalf("status = %s (%s)", stopped.Status, stopped.Error)
	}
	h.agent.Wait()
	if h.agent.Active(h.user) != 0 || h.agent.Running(tk.ID) {
		t.Error("run still registered after stop")
	}
	if h.agent.Stop(h.user, tk.ID) {
		t.Error("Stop on a finished run must be false")
	}
}

// ctxClient blocks in Stream until the context is cancelled.
type ctxClient struct {
	started chan struct{}
	once    sync.Once
}

func (c *ctxClient) Stream(ctx context.Context, _ llm.Request, _ func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	c.once.Do(func() { close(c.started) })
	<-ctx.Done()
	return llm.Message{}, llm.Usage{}, ctx.Err()
}
func (c *ctxClient) ListModels(context.Context) ([]string, error) { return nil, nil }

func TestStopDuringToolCall(t *testing.T) {
	entered := make(chan struct{})
	h := newHarness(t, func(c *Config) { c.Tools = &blockingTools{entered: entered} })
	tk := h.task("use a tool")
	fake := &fakeLLM{script: func(n int, _ llm.Request, _ func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{call("c", "fetch_url", `{"url":"https://example.com"}`)}}, nil
	}}
	if err := h.start(tk, fake); err != nil {
		t.Fatal(err)
	}
	<-entered
	h.agent.Stop(h.user, tk.ID)
	h.waitStatus(tk.ID, contracts.TaskStopped)
	h.agent.Wait()
	steps := h.em.ofKind(wire.KindStep)
	if last := steps[len(steps)-1]; last.Payload["state"] != "error" {
		t.Errorf("last step = %+v", last.Payload)
	}
}

type blockingTools struct{ entered chan struct{} }

func (b *blockingTools) Specs() []tools.Spec {
	return []tools.Spec{{Name: "fetch_url", Description: "d", Parameters: json.RawMessage(`{}`)}}
}

func (b *blockingTools) Call(ctx context.Context, _ tools.Env, _ string, _ json.RawMessage) (tools.Result, error) {
	close(b.entered)
	<-ctx.Done()
	return tools.Result{}, ctx.Err()
}

func TestTimeout(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MaxDuration = 80 * time.Millisecond })
	tk := h.task("takes too long")
	if err := h.start(tk, &ctxClient{started: make(chan struct{})}); err != nil {
		t.Fatal(err)
	}
	failed := h.waitStatus(tk.ID, contracts.TaskFailed, contracts.TaskStopped)
	if failed.Status != contracts.TaskFailed || !strings.Contains(failed.Error, "minutes") {
		t.Errorf("status=%s error=%q", failed.Status, failed.Error)
	}
	steps := h.em.ofKind(wire.KindStep)
	if len(steps) == 0 || steps[len(steps)-1].Payload["state"] != "error" {
		t.Errorf("steps = %+v", steps)
	}
}

func TestModelErrorIsReadableAndRedacted(t *testing.T) {
	for name, tc := range map[string]struct{ err, want string }{
		"auth":  {"POST https://api.example/v1/chat: 401 Unauthorized: Incorrect API key provided: sk-abcdef1234567890", "rejected the API key"},
		"rate":  {"429 Too Many Requests", "rate limiting"},
		"other": {"upstream exploded with Bearer abcdefghijklmnop and key=hunter2hunter2", "The model request failed"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			tk := h.task("hi")
			fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
				return llm.Message{}, errors.New(tc.err)
			}}
			if err := h.start(tk, fake); err != nil {
				t.Fatal(err)
			}
			failed := h.waitStatus(tk.ID, contracts.TaskFailed)
			h.agent.Wait()
			if !strings.Contains(failed.Error, tc.want) {
				t.Errorf("error = %q", failed.Error)
			}
			all, _ := json.Marshal(h.em.all())
			for _, secret := range []string{"sk-abcdef", "abcdefghijklmnop", "hunter2"} {
				if strings.Contains(string(all), secret) || strings.Contains(failed.Error, secret) {
					t.Errorf("key material %q leaked: %s", secret, all)
				}
			}
			steps := h.em.ofKind(wire.KindStep)
			if len(steps) != 1 || steps[0].Payload["state"] != "error" || steps[0].Payload["detail"] == "" {
				t.Errorf("steps = %+v", steps)
			}
		})
	}
}

func TestEmptyAnswerFails(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("hi")
	fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "  "}, nil
	}}
	_ = h.start(tk, fake)
	failed := h.waitStatus(tk.ID, contracts.TaskFailed)
	if !strings.Contains(failed.Error, "empty") {
		t.Errorf("error = %q", failed.Error)
	}
}

func TestPerUserConcurrency(t *testing.T) {
	h := newHarness(t, nil)
	var clients []*ctxClient
	var tasks []contracts.Task
	for i := 0; i < MaxPerUser; i++ {
		c := &ctxClient{started: make(chan struct{})}
		clients = append(clients, c)
		tk := h.task("job")
		tasks = append(tasks, tk)
		if err := h.start(tk, c); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	for _, c := range clients {
		<-c.started
	}
	if got := h.agent.Active(h.user); got != MaxPerUser {
		t.Fatalf("active = %d", got)
	}
	third := h.task("one too many")
	if err := h.start(third, &ctxClient{started: make(chan struct{})}); !errors.Is(err, ErrBusy) {
		t.Fatalf("third run err = %v, want ErrBusy", err)
	}
	// Another user is not affected.
	u2, _ := h.st.CreateUser(context.Background(), randomHex(6)+"@example.com", "B", "h")
	other := Input{Task: contracts.Task{UserID: u2.ID, ID: "t-other", ThreadID: "none", NodeID: NodeID, Status: contracts.TaskQueued},
		Client: &ctxClient{started: make(chan struct{})}, Model: "m"}
	if err := h.agent.Start(other); err != nil {
		t.Fatalf("other user: %v", err)
	}
	// Finishing one frees a slot.
	h.agent.Stop(h.user, tasks[0].ID)
	h.waitStatus(tasks[0].ID, contracts.TaskStopped)
	eventually(t, func() bool { return h.agent.Active(h.user) == MaxPerUser-1 })
	fake := &fakeLLM{script: func(int, llm.Request, func(llm.Delta) error) (llm.Message, error) {
		return llm.Message{Role: "assistant", Content: "ok"}, nil
	}}
	if err := h.start(third, fake); err != nil {
		t.Fatalf("after a slot freed: %v", err)
	}
	h.waitStatus(third.ID, contracts.TaskDone)
}

func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestCloseCancelsRuns(t *testing.T) {
	h := newHarness(t, nil)
	tk := h.task("slow")
	c := &ctxClient{started: make(chan struct{})}
	_ = h.start(tk, c)
	<-c.started
	h.agent.Close()
	cur, _ := h.st.GetTask(context.Background(), h.user, tk.ID)
	if cur.Status != contracts.TaskRunning || cur.Error != InterruptedMarker { // left unfinished for the next hub process
		t.Errorf("status=%s error=%q", cur.Status, cur.Error)
	}
	if err := h.start(h.task("late"), c); err == nil {
		t.Error("Start after Close must fail")
	}
}

func TestRedact(t *testing.T) {
	in := "401 sk-proj-abcdefghijkl Bearer abc.def-ghi_jkl AIzaSyA1234567890123456789 https://x/y?api_key=SECRET123&z=1 x-api-key: abcd1234efgh"
	out := redact(in)
	for _, bad := range []string{"sk-proj", "abc.def", "AIzaSy", "SECRET123", "abcd1234efgh"} {
		if strings.Contains(out, bad) {
			t.Errorf("redact left %q in %q", bad, out)
		}
	}
	if !strings.Contains(out, "401") || !strings.Contains(out, "z=1") {
		t.Errorf("redact removed too much: %q", out)
	}
}

// Opening a store is slow (SQLite extensions), so the tests share one; every
// harness uses its own user.
var (
	storeOnce sync.Once
	storeDir  string
	storeInst contracts.Store
	storeErr  error
)

func sharedStore(t *testing.T) contracts.Store {
	t.Helper()
	storeOnce.Do(func() {
		dir, err := os.MkdirTemp("", "cloudagent-test")
		if err != nil {
			storeErr = err
			return
		}
		storeDir = dir
		storeInst, storeErr = store.New(dir, []byte("0123456789abcdef0123456789abcdef"))
	})
	if storeErr != nil {
		t.Fatal(storeErr)
	}
	return storeInst
}

func TestMain(m *testing.M) {
	code := m.Run()
	if storeInst != nil {
		_ = storeInst.Close()
	}
	if storeDir != "" {
		_ = os.RemoveAll(storeDir)
	}
	os.Exit(code)
}
