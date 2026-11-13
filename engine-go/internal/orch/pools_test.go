package orch

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func poolEnv(t *testing.T) (*env, contracts.Node, contracts.Pool) {
	t.Helper()
	e := newEnv(t)
	n := e.node("a", nodeOpt{noKey: true})
	hub := json.RawMessage(`{"storage":"hub","provider":"openai","default_model":"gpt-hub"}`)
	if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: "hub1", UserID: e.user, Kind: "model", Label: "hub", Meta: hub}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateSecret(e.ctx, contracts.Secret{ID: "byok", UserID: e.user, Kind: "model", Label: "byok", Meta: json.RawMessage(`{"default_model":"m"}`)}, map[string]string{n.ID: "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AckSecret(e.ctx, e.user, n.ID, "byok", true, ""); err != nil {
		t.Fatal(err)
	}
	ps := e.st.(contracts.PoolStore)
	cp, err := ps.CreatePool(e.ctx, contracts.Pool{UserID: e.user, Alias: "smart", Members: []contracts.PoolMember{
		{SecretID: "hub1", Model: "gpt-pool", Enabled: true},
		{SecretID: "byok", Model: "sealed-model", Enabled: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return e, n, cp
}

func TestPool_ResolveAliasOnServer(t *testing.T) {
	e, n, _ := poolEnv(t)
	// Without the hub_llm capability the sealed member carries the run, with its own model name.
	r, err := e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "smart"})
	if err != nil || r.Secret.ID != "byok" || r.Model != "sealed-model" {
		t.Fatalf("no hub_llm: %+v %v", r, err)
	}
	// With it, the hub member carries the run and the model is the alias (the proxy balances).
	e.setCaps(n, wire.CapHubLLM)
	for _, nodeID := range []string{n.ID, "auto"} {
		r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: nodeID, Model: "smart"})
		if err != nil || r.Secret.ID != "hub1" || r.Model != "smart" {
			t.Fatalf("hub_llm via %q: %+v %v", nodeID, r, err)
		}
	}
	// A name that is not an alias behaves as before.
	r, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: e.user, NodeID: n.ID, Model: "gpt-4o"})
	if err != nil || r.Model != "gpt-4o" {
		t.Fatalf("plain model: %+v %v", r, err)
	}
	// Another user's alias means nothing here.
	other := e.newUser("o@example.com")
	if _, err = e.o.ResolveServer(e.ctx, ResolveIn{UserID: other, NodeID: n.ID, Model: "smart"}); err == nil {
		t.Fatal("alias resolved across users")
	}
}

func TestPool_RunFrameCarriesScopedTokenAndSealedFallbacks(t *testing.T) {
	e, n, cp := poolEnv(t)
	e.setCaps(n, wire.CapHubLLM)
	var got []ScopeIn
	e.o.SetScopeMinter(func(in ScopeIn) string {
		got = append(got, in)
		return fmt.Sprintf("snl_s.%s.%s", in.TaskID, in.PoolID+in.SecretID)
	})
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t"})

	task, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: "t", Status: contracts.TaskQueued,
		Mode: "fast", Model: "smart", ModelSecretID: "hub1"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := e.o.buildRun(e.ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	if run.Model.SecretID != "hub1" || run.Model.Model != "smart" {
		t.Fatalf("model = %+v", run.Model)
	}
	if len(got) != 1 || got[0].PoolID != cp.ID || got[0].SecretID != "" || got[0].UserID != e.user || got[0].NodeID != n.ID || got[0].TaskID != task.ID || got[0].Expires.IsZero() {
		t.Fatalf("scope = %+v", got)
	}
	if run.LLMToken == "" || len(run.Fallbacks) != 1 || run.Fallbacks[0] != (wire.RunFallback{SecretID: "byok", Model: "sealed-model"}) {
		t.Fatalf("token=%q fallbacks=%+v", run.LLMToken, run.Fallbacks)
	}

	// A run on one hub key is scoped to that key, with no fallbacks.
	got = nil
	task2, _ := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: "t2", Status: contracts.TaskQueued,
		Mode: "fast", Model: "gpt-hub", ModelSecretID: "hub1"})
	run, err = e.o.buildRun(e.ctx, task2)
	if err != nil || len(got) != 1 || got[0].SecretID != "hub1" || got[0].PoolID != "" || run.LLMToken == "" || len(run.Fallbacks) != 0 {
		t.Fatalf("single key: %+v %+v %v", got, run, err)
	}

	// A run on a sealed key never gets a hub token.
	got = nil
	task3, _ := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: th.ID, NodeID: n.ID, Title: "t3", Status: contracts.TaskQueued,
		Mode: "fast", Model: "m", ModelSecretID: "byok"})
	run, err = e.o.buildRun(e.ctx, task3)
	if err != nil || len(got) != 0 || run.LLMToken != "" {
		t.Fatalf("sealed key: %+v %+v %v", got, run, err)
	}

	// Without a minter nothing changes (older wiring).
	e.o.SetScopeMinter(nil)
	run, err = e.o.buildRun(e.ctx, task)
	if err != nil || run.LLMToken != "" {
		t.Fatalf("no minter: %q %v", run.LLMToken, err)
	}
}
