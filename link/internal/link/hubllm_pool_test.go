package link

import (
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
	for _, want := range []string{vault.ProviderName("tk_task-p1"), "api_key: " + scoped, "X-Synus-Secret-Id: tk_task-p1",
		"fallback_providers", vault.ProviderRef("sealedk")} {
		if !strings.Contains(s, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, s)
		}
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
