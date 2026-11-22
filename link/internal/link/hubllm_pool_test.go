package link

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/synus/link/internal/vault"
)

func TestFallbackProvidersOnlySealedAndNotPrimary(t *testing.T) {
	d := RunData{TaskID: "t1", Model: ModelSel{SecretID: "hub-1", Model: "smart"}, Fallbacks: []RunFallback{
		{SecretID: "sealed-a", Model: "m-a"},
		{SecretID: "hub-2", Model: "m-hub"},     // hub-stored: the proxy balances it
		{SecretID: "hub-1", Model: "m-primary"}, // the primary itself
		{SecretID: "bad id!", Model: "m"},
		{SecretID: "sealed-b", Model: " "},
	}}
	sealed := func(id string) bool { return strings.HasPrefix(id, "sealed-") }
	got := fallbackProviders(d, sealed)
	want := []FallbackProvider{{Provider: vault.ProviderRef("sealed-a"), Model: "m-a"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("got %+v want %+v", got, want)
	}
	if fallbackProviders(RunData{}, sealed) != nil {
		t.Fatal("no fallbacks should give none")
	}
}

func TestApplyConfigFallbacksOnly(t *testing.T) {
	home := t.TempDir()
	rules := []Rule{{Action: "send email", Mode: "ask"}}
	if err := ApplyConfig(home, PushConfigData{Rules: rules, AgentName: ""}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(home, "synus-rules.md"))
	fb := []FallbackProvider{{Provider: vault.ProviderRef("sealed-a"), Model: "m-a"}}
	if err := ApplyConfig(home, PushConfigData{Fallbacks: fb, FallbacksOnly: true}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(filepath.Join(home, "synus-rules.md"))
	if string(before) != string(after) || len(after) == 0 {
		t.Fatal("a fallbacks-only push must not touch the rules")
	}
	cfg, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil || !strings.Contains(string(cfg), "fallback_providers") || !strings.Contains(string(cfg), "m-a") {
		t.Fatalf("config.yaml: %v\n%s", err, cfg)
	}
	// A normal push without the field leaves the chain alone.
	if err := ApplyConfig(home, PushConfigData{Rules: rules}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = os.ReadFile(filepath.Join(home, "config.yaml"))
	if !strings.Contains(string(cfg), "m-a") {
		t.Fatal("a rules push cleared the fallback chain")
	}
	// An empty (non-nil) list clears it.
	if err := ApplyConfig(home, PushConfigData{Fallbacks: []FallbackProvider{}, FallbacksOnly: true}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = os.ReadFile(filepath.Join(home, "config.yaml"))
	if strings.Contains(string(cfg), "fallback_providers") {
		t.Fatalf("chain not cleared:\n%s", cfg)
	}
}

func TestTaskProviderID(t *testing.T) {
	if id := taskProviderID("abc123"); id != "tk_abc123" {
		t.Fatal(id)
	}
}

func TestScopedTokenRunUsesTaskProviderAndSealedFallback(t *testing.T) {
	e := newEnv(t)
	hub := &fakeLLMHub{}
	e.h.SetFiles(FileConfig{HubURL: "https://hub.example.com/", NodeToken: testNodeToken, HTTP: &http.Client{Transport: hub}})
	c := e.start(t)
	e.hub.waitFor(t, "hello", hasType(TypeHello))
	f := e.hub.send(t, c, TypePushSecret, PushSecretData{SecretID: "sealedk", Kind: "model", Label: "L",
		Sealed: modelEnv(t, e.kp, "sealedk", "openai", "sk-local-3", nil)})
	e.hub.waitFor(t, "secret ack", ackFor(f.ID))

	const scoped = "snl_s.claims.sig"
	e.hub.send(t, c, TypeRun, RunData{TaskID: "task-p1", ThreadID: "thr-p1", Mode: "fast",
		Messages:  []ChatMessage{{Role: "user", Content: "hi"}},
		Model:     ModelSel{SecretID: "hubk9", Model: "smart"},
		LLMToken:  scoped,
		Fallbacks: []RunFallback{{SecretID: "sealedk", Model: "gpt-5"}, {SecretID: "hubk8", Model: "other"}}})
	body := <-e.agent.started
	if body["provider"] != vault.ProviderRef("tk_task-p1") || body["model"] != "smart" {
		t.Fatalf("provider/model: %v %v", body["provider"], body["model"])
	}
	cfg, _ := os.ReadFile(e.vault.ConfigFile())
	s := string(cfg)
	// The chain rides with the run (model_options), never the shared config.yaml.
	mo, _ := body["model_options"].(map[string]any)
	fbs, _ := mo["fallback_providers"].([]any)
	if len(fbs) != 1 {
		t.Fatalf("model_options.fallback_providers: %v", body["model_options"])
	}
	if fb, _ := fbs[0].(map[string]any); fb["provider"] != vault.ProviderRef("sealedk") || fb["model"] != "gpt-5" {
		t.Errorf("fallback entry: %v", fbs[0])
	}
	if strings.Contains(string(cfg), "fallback_providers") {
		t.Errorf("the shared config.yaml chain must not be written per run: %s", cfg)
	}
	for _, want := range []string{vault.ProviderName("tk_task-p1"), "api_key: " + scoped} {
		if !strings.Contains(s, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, s)
		}
	}
	// The scoped token names the key; a per-task route carries no secret-id header (putHubProxy).
	if strings.Contains(s, "X-Synus-Secret-Id") {
		t.Errorf("a per-task route must not carry X-Synus-Secret-Id:\n%s", s)
	}
	if strings.Contains(s, vault.ProviderRef("hubk8")) {
		t.Errorf("a hub-stored member must not become a fallback entry:\n%s", s)
	}
	if hub.calls.Load() != 0 {
		t.Errorf("a scoped run must not fetch the node-wide token (%d fetches)", hub.calls.Load())
	}
	if strings.Contains(s, testLLMToken) {
		t.Error("the node-wide token must not be used for a scoped run")
	}
}

func TestSweepTaskProvidersKeepsRunningOnly(t *testing.T) {
	home := t.TempDir()
	v := &vault.Vault{Home: home}
	meta := vault.ModelMeta{Provider: vault.HubProviderKind, BaseURL: vault.HubProxyURL("https://hub.example.com/")}
	for _, id := range []string{"tk_run1", "tk_dead1", "tk_dead2", "plainkey"} {
		if err := v.PutModel(id, "L", meta, "snl_s.x.y"); err != nil {
			t.Fatal(err)
		}
	}
	ds := &DirectStore{Vault: v, Home: home}
	if err := ds.SweepTaskProviders(context.Background(), []string{"run1"}); err != nil {
		t.Fatal(err)
	}
	ids, err := v.TaskProviderIDs()
	if err != nil || len(ids) != 1 || ids[0] != "tk_run1" {
		t.Fatalf("left %v (%v)", ids, err)
	}
	cfg, _ := os.ReadFile(v.ConfigFile())
	if !strings.Contains(string(cfg), vault.ProviderName("plainkey")) {
		t.Fatal("a non-task provider was swept")
	}
	if strings.Contains(string(cfg), vault.ProviderName("tk_dead1")) {
		t.Fatal("leftover task provider still present")
	}
}

func TestHandlerSweepSkipsRunningAndInFlight(t *testing.T) {
	home := t.TempDir()
	v := &vault.Vault{Home: home}
	meta := vault.ModelMeta{Provider: vault.HubProviderKind, BaseURL: vault.HubProxyURL("https://hub.example.com/")}
	for _, id := range []string{"tk_running", "tk_flight", "tk_crashed"} {
		if err := v.PutModel(id, "L", meta, "snl_s.x.y"); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{Store: &DirectStore{Vault: v, Home: home}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		tasks: map[string]*taskState{"running": {taskID: "running"}}}
	taskProviders.Store(hubProviderKey{h, "tk_flight"}, struct{}{})
	defer taskProviders.Delete(hubProviderKey{h, "tk_flight"})
	h.sweepTaskProviders()
	ids, _ := v.TaskProviderIDs()
	if strings.Join(ids, ",") != "tk_flight,tk_running" {
		t.Fatalf("left %v", ids)
	}
}
