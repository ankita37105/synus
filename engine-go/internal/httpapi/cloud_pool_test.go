package httpapi

import (
	"context"
	"sync"
	"testing"

	"github.com/synus/hub/internal/llm"
)

// failLLM fails every call with err and records the models it was asked for.
type failLLM struct {
	mu     sync.Mutex
	models []string
	err    error
}

func (f *failLLM) Stream(_ context.Context, req llm.Request, _ func(llm.Delta) error) (llm.Message, llm.Usage, error) {
	f.mu.Lock()
	f.models = append(f.models, req.Model)
	f.mu.Unlock()
	return llm.Message{}, llm.Usage{}, f.err
}
func (f *failLLM) ListModels(context.Context) ([]string, error) { return nil, nil }
func (f *failLLM) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.models...)
}

func poolCloudEnv(t *testing.T, a, b llm.Client) (e *e2e, tok string) {
	t.Helper()
	keys := &multiKeys{
		clients: map[string]llm.Client{"kA": a, "kB": b},
		models:  map[string][]string{"kA": {"mA"}, "kB": {"mB"}},
	}
	e = autoE2E(t, keys)
	tok = e.user("cloud-pool@example.com")
	uid := e.uidOf(tok)
	e.hubKey(uid, "kA", "openai")
	e.hubKey(uid, "kB", "anthropic")
	return e, tok
}

func TestCloudPoolAlias(t *testing.T) {
	a := &failLLM{err: &llm.Error{Status: 503, Message: "overloaded"}}
	b := &recLLM{text: "from B"}
	e, tok := poolCloudEnv(t, a, b)
	code, m := e.do("POST", "/api/pools", tok, map[string]any{"alias": "smart", "strategy": "priority", "allowed_fails": 1,
		"members": []map[string]any{{"secret_id": "kA", "model": "mA", "priority": 0}, {"secret_id": "kB", "model": "mB", "priority": 1}}})
	e.expectStatus(201, "", code, m, "create pool")

	// The alias is listed as a selectable model.
	_, ml := e.do("GET", "/api/models", tok, nil)
	listed := false
	for _, x := range ml["models"].([]any) {
		if en := x.(map[string]any); en["pool"] == true && en["model"] == "smart" {
			listed = true
		}
	}
	if !listed {
		t.Fatalf("models lacks the alias: %v", ml)
	}

	thread := e.newThread(tok, map[string]any{"node_id": "cloud"})
	task := e.say(tok, thread, map[string]any{"content": "hi there", "model": "smart"})
	if task["model"] != "smart" {
		t.Fatalf("task model = %v", task["model"])
	}
	e.waitTask(tok, task["id"].(string), "done")
	if got := a.seen(); len(got) != 1 || got[0] != "mA" {
		t.Fatalf("A saw %v (one failing attempt on the first member)", got)
	}
	if got := b.seen(); len(got) == 0 || got[0] != "mB" {
		t.Fatalf("B saw %v (the pool must fail over to it)", got)
	}
	// A is cooling now (allowed_fails=1): the next message goes straight to B.
	task = e.say(tok, thread, map[string]any{"content": "again", "model": "smart"})
	e.waitTask(tok, task["id"].(string), "done")
	if len(a.seen()) != 1 {
		t.Fatalf("A was called again while cooling: %v", a.seen())
	}
}

func TestCloudFixedModelFallsBackToPoolMembers(t *testing.T) {
	a := &failLLM{err: &llm.Error{Kind: llm.KindEmpty, Message: "empty reply"}}
	b := &recLLM{text: "from B"}
	e, tok := poolCloudEnv(t, a, b)
	code, m := e.do("POST", "/api/pools", tok, map[string]any{"alias": "pair",
		"members": []map[string]any{{"secret_id": "kA", "model": "mA"}, {"secret_id": "kB", "model": "mB-pool"}}})
	e.expectStatus(201, "", code, m, "create pool")
	thread := e.newThread(tok, map[string]any{"node_id": "cloud"})
	task := e.say(tok, thread, map[string]any{"content": "hi there", "model": "mA", "model_secret_id": "kA"})
	e.waitTask(tok, task["id"].(string), "done")
	// The fallback is the pool's member (model mB-pool), not key B's default model.
	if got := b.seen(); len(got) == 0 || got[0] != "mB-pool" {
		t.Fatalf("B saw %v", got)
	}
}
