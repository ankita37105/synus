package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/hubkeys"
	"github.com/synus/hub/internal/llm"
)

// multiKeys is a hubkeys.Service with several hub-stored keys, each with its
// own client and live model list.
type multiKeys struct {
	clients map[string]llm.Client
	models  map[string][]string
}

func (k *multiKeys) Client(_ context.Context, _, secretID string) (llm.Client, string, error) {
	c, ok := k.clients[secretID]
	if !ok {
		return nil, "", hubkeys.ErrNotHubSecret
	}
	return c, "", nil // no default model: Auto must choose
}
func (k *multiKeys) Default(context.Context, string) (string, bool, error) { return "kA", true, nil }
func (k *multiKeys) Put(context.Context, string, string, string) error     { return nil }
func (k *multiKeys) Models(_ context.Context, _, secretID string) ([]string, error) {
	return k.models[secretID], nil
}
func (k *multiKeys) Forget(string) {}

var _ hubkeys.Service = (*multiKeys)(nil)

// recLLM records the models it was asked for and answers with a fixed text.
type recLLM struct {
	mu     sync.Mutex
	models []string
	text   string
}

func (r *recLLM) Stream(_ context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	r.mu.Lock()
	r.models = append(r.models, req.Model)
	r.mu.Unlock()
	_ = onDelta(llm.Delta{Text: r.text})
	return llm.Message{Role: "assistant", Content: r.text}, llm.Usage{}, nil
}
func (r *recLLM) ListModels(context.Context) ([]string, error) { return nil, nil }
func (r *recLLM) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.models...)
}

func autoE2E(t *testing.T, keys hubkeys.Service) *e2e {
	t.Helper()
	return newE2E(t, e2eOpts{tweak: func(d *Deps) { d.HubKeys = keys }})
}

func (e *e2e) uidOf(tok string) string {
	e.t.Helper()
	_, m := e.do("GET", "/api/me", tok, nil)
	return m["user"].(map[string]any)["id"].(string)
}

func (e *e2e) hubKey(uid, id, provider string) {
	e.t.Helper()
	meta, _ := json.Marshal(map[string]any{"storage": "hub", "provider": provider})
	if _, err := e.st.CreateSecret(context.Background(), contracts.Secret{ID: id, UserID: uid, Kind: "model", Label: id, Meta: meta}, nil); err != nil {
		e.t.Fatal(err)
	}
}

func TestCloudAutoModel(t *testing.T) {
	a := &recLLM{text: "from A"}
	b := &recLLM{text: "from B"}
	keys := &multiKeys{
		clients: map[string]llm.Client{"kA": a, "kB": b},
		models: map[string][]string{
			"kA": {"gpt-5-mini", "gpt-4o", "text-embedding-3-small"},
			"kB": {"claude-opus-5", "claude-3-5-haiku-latest"},
		},
	}
	e := autoE2E(t, keys)
	tok := e.user("auto-model@example.com")
	uid := e.uidOf(tok)
	e.hubKey(uid, "kA", "openai")
	e.hubKey(uid, "kB", "anthropic")

	// GET /api/models leads with the virtual Auto entry.
	code, m := e.do("GET", "/api/models", tok, nil)
	e.expectStatus(200, "", code, m, "models")
	ms := m["models"].([]any)
	first := ms[0].(map[string]any)
	if first["model"] != "auto" || first["auto"] != true || first["secret_id"] != "" || len(ms) != 6 {
		t.Fatalf("models = %v", ms)
	}
	if ms[1].(map[string]any)["auto"] != nil {
		t.Errorf("real entries must not carry auto: %v", ms[1])
	}

	thread := e.newThread(tok, map[string]any{"node_id": "cloud"})
	// A build request goes to the frontier model.
	task := e.say(tok, thread, map[string]any{"content": "build a landing page for my bakery", "model": "auto"})
	if task["model"] != "claude-opus-5" {
		t.Fatalf("complex task model = %v", task["model"])
	}
	e.waitTask(tok, task["id"].(string), "done")
	if got := b.seen(); len(got) == 0 || got[0] != "claude-opus-5" {
		t.Fatalf("B saw %v", got)
	}
	// A short chat goes to a fast model (first key wins the tie).
	task = e.say(tok, thread, map[string]any{"content": "hi!", "model": "auto"})
	if task["model"] != "gpt-5-mini" {
		t.Fatalf("chat task model = %v", task["model"])
	}
	e.waitTask(tok, task["id"].(string), "done")
	// No model and a key without a default model: Auto too.
	task = e.say(tok, thread, map[string]any{"content": "write a report on rye flour"})
	if task["model"] != "claude-opus-5" {
		t.Fatalf("default task model = %v", task["model"])
	}
	e.waitTask(tok, task["id"].(string), "done")

	// A user without hub keys gets model_required for Auto.
	tok2 := e.user("auto-none@example.com")
	th2 := e.newThread(tok2, map[string]any{"node_id": "cloud"})
	code, m = e.do("POST", "/api/threads/"+th2+"/messages", tok2, map[string]any{"content": "hi", "model": "auto"})
	e.expectStatus(400, "model_required", code, m, "auto without keys")
	if code, m = e.do("GET", "/api/models", tok2, nil); code != 200 || len(m["models"].([]any)) != 0 {
		t.Fatalf("models without keys = %v", m)
	}
}

// gateLLM blocks its first call until release is closed, then answers each
// turn with the user messages it can see.
type gateLLM struct {
	mu      sync.Mutex
	n       int
	started chan struct{}
	release chan struct{}
	last    []string
}

func (g *gateLLM) Stream(ctx context.Context, req llm.Request, onDelta func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	g.mu.Lock()
	g.n++
	n := g.n
	var users []string
	for _, m := range req.Messages {
		if m.Role == "user" {
			users = append(users, m.Content)
		}
	}
	g.last = users
	g.mu.Unlock()
	if n == 1 {
		g.started <- struct{}{}
		select {
		case <-g.release:
		case <-ctx.Done():
			return llm.Message{}, llm.Usage{}, ctx.Err()
		}
	}
	text := "turn " + strings.Repeat("i", n)
	_ = onDelta(llm.Delta{Text: text})
	return llm.Message{Role: "assistant", Content: text}, llm.Usage{}, nil
}
func (g *gateLLM) ListModels(context.Context) ([]string, error) { return nil, nil }

func TestCloudMessageDuringRunJoinsIt(t *testing.T) {
	g := &gateLLM{started: make(chan struct{}, 4), release: make(chan struct{})}
	keys := &fakeKeys{model: "gpt-fake", client: g}
	e := cloudE2E(t, keys, 0)
	tok := e.user("inject@example.com")
	thread := e.newThread(tok, map[string]any{"node_id": "cloud"})

	task := e.say(tok, thread, map[string]any{"content": "write a long essay"})
	taskID := task["id"].(string)
	select {
	case <-g.started:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not start")
	}
	// Two more messages while it works: both join the same task (no 429).
	for _, text := range []string{"also mention rivers", "and keep it short"} {
		code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": text})
		e.expectStatus(202, "", code, m, "message during run")
		if got := m["task"].(map[string]any)["id"]; got != taskID {
			t.Fatalf("task id = %v, want %v", got, taskID)
		}
		if msg := m["message"].(map[string]any); msg["task_id"] != taskID || msg["content"] != text {
			t.Fatalf("message = %v", msg)
		}
	}
	close(g.release)
	done := e.waitTask(tok, taskID, "done", "failed")
	if done["status"] != "done" {
		t.Fatalf("task = %v", done)
	}
	g.mu.Lock()
	last := strings.Join(g.last, "|")
	n := g.n
	g.mu.Unlock()
	if n < 2 || !strings.Contains(last, "also mention rivers") || !strings.Contains(last, "and keep it short") {
		t.Fatalf("run did not see the new messages: %d calls, users %q", n, last)
	}
	_, tl := e.do("GET", "/api/tasks", tok, nil)
	if l := tl["tasks"].([]any); len(l) != 1 {
		t.Fatalf("tasks = %v", l)
	}
	// The injected messages are in the thread history once each.
	_, m := e.do("GET", "/api/threads/"+thread+"/messages", tok, nil)
	hist := string(mustJSON(m))
	if strings.Count(hist, "also mention rivers") != 1 {
		t.Errorf("history = %s", hist)
	}
	// After the run, a new message starts a new task.
	next := e.say(tok, thread, map[string]any{"content": "thanks"})
	if next["id"] == taskID {
		t.Fatalf("new message reused the finished task")
	}
	e.waitTask(tok, next["id"].(string), "done", "failed")
}

func TestHasImageAttachment(t *testing.T) {
	if !hasImageAttachment("look\n[Attached file: My Photo.JPG (file_id: abc_1)]") {
		t.Error("jpg not detected")
	}
	if hasImageAttachment("[Attached file: notes.pdf (file_id: abc)]") || hasImageAttachment("a png file") {
		t.Error("false positive")
	}
}
