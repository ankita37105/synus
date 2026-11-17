package link

import (
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/synus/link/internal/vault"
)

const testLLMToken = "snl_test-llm-token"

// fakeLLMHub answers POST /api/node/llm-token like the hub: only for the node token.
type fakeLLMHub struct{ calls atomic.Int32 }

func (f *fakeLLMHub) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := 200, `{"token":"`+testLLMToken+`"}`
	if r.Method != http.MethodPost || r.URL.Path != "/api/node/llm-token" || r.Header.Get("Authorization") != "Bearer "+testNodeToken {
		code, body = 401, `{"error":"unauthorized"}`
	}
	f.calls.Add(1)
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)),
		Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
}

func TestHubLLMRoute(t *testing.T) {
	e := newEnv(t)
	hub := &fakeLLMHub{}
	e.h.SetFiles(FileConfig{HubURL: "https://hub.example.com/", NodeToken: testNodeToken, HTTP: &http.Client{Transport: hub}})
	c := e.start(t)
	hello := e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	if !strings.Contains(string(hello[len(hello)-1].Data), CapHubLLM) {
		t.Fatalf("hello must announce %s: %s", CapHubLLM, hello[len(hello)-1].Data)
	}

	e.hub.send(t, c, TypeRun, RunData{TaskID: "task-h1", ThreadID: "thr-h1", Mode: "fast",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		Model:    ModelSel{SecretID: "hubk1", Model: "claude-x"}})
	body := <-e.agent.started
	if body["provider"] != vault.ProviderRef("hubk1") || body["model"] != "claude-x" {
		t.Fatalf("provider/model: %v %v", body["provider"], body["model"])
	}
	cfg, err := os.ReadFile(e.vault.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	s := string(cfg)
	for _, want := range []string{vault.ProviderName("hubk1"), "https://hub.example.com/api/node/llm/openai/v1", "api_key: " + testLLMToken,
		"extra_headers", "X-Synus-Secret-Id: hubk1", "synus-hub"} {
		if !strings.Contains(s, want) {
			t.Errorf("config.yaml lacks %q:\n%s", want, s)
		}
	}
	if env, _ := os.ReadFile(e.vault.EnvFile()); strings.Contains(string(env), testNodeToken) {
		t.Error("node token must not be written to .env")
	}
	// The node token (the node identity) must never reach the agent-readable config.
	if strings.Contains(s, testNodeToken) {
		t.Errorf("config.yaml contains the node token:\n%s", s)
	}
	if hub.calls.Load() != 1 {
		t.Errorf("token fetches = %d, want 1", hub.calls.Load())
	}
}

func TestHubLLMVaultKeyStaysLocal(t *testing.T) {
	e := newEnv(t)
	e.h.SetFiles(FileConfig{HubURL: "https://hub.example.com", NodeToken: testNodeToken})
	c := e.start(t)
	e.hub.waitFor(t, "hello", hasType(TypeHello))
	f := e.hub.send(t, c, TypePushSecret, PushSecretData{SecretID: "byok2", Kind: "model", Label: "L",
		Sealed: modelEnv(t, e.kp, "byok2", "openai", "sk-local-2", nil)})
	e.hub.waitFor(t, "secret ack", ackFor(f.ID))
	e.hub.send(t, c, TypeRun, RunData{TaskID: "task-h2", ThreadID: "thr-h2", Mode: "fast",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}}, Model: ModelSel{SecretID: "byok2", Model: "gpt-5"}})
	<-e.agent.started
	cfg, _ := os.ReadFile(e.vault.ConfigFile())
	if strings.Contains(string(cfg), "hub.example.com") || strings.Contains(string(cfg), testNodeToken) {
		t.Fatalf("a vault key must not be routed through the hub:\n%s", cfg)
	}
}

func TestHubLLMRouteFailsWithoutToken(t *testing.T) {
	e := newEnv(t)
	// A hub that refuses the token request (e.g. an old hub): the run must not fall back to the node token.
	e.h.SetFiles(FileConfig{HubURL: "https://hub.example.com/", NodeToken: "wrong-token",
		HTTP: &http.Client{Transport: &fakeLLMHub{}}})
	err := e.h.ensureHubProvider(RunData{Model: ModelSel{SecretID: "hubk9"}})
	if err == nil {
		t.Fatal("expected an error when the hub issues no model token")
	}
	if cfg, _ := os.ReadFile(e.vault.ConfigFile()); strings.Contains(string(cfg), "wrong-token") {
		t.Fatalf("node token leaked into config.yaml:\n%s", cfg)
	}
}

const testScopedToken = "snl_s.test-scoped"

func newHubEnv(t *testing.T) (*env, *fakeLLMHub) {
	e := newEnv(t)
	hub := &fakeLLMHub{}
	e.h.SetFiles(FileConfig{HubURL: "https://hub.example.com/", NodeToken: testNodeToken, HTTP: &http.Client{Transport: hub}})
	return e, hub
}

func TestHubLLMScopedRunWritesNoLegacyToken(t *testing.T) {
	e, hub := newHubEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", hasType(TypeHello))
	e.hub.send(t, c, TypeRun, RunData{TaskID: "task-s1", ThreadID: "thr-s1", Mode: "fast",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}}, LLMToken: testScopedToken,
		Model: ModelSel{SecretID: "hubk1", Model: "claude-x"}})
	body := <-e.agent.started
	if body["provider"] != vault.ProviderRef("tk_task-s1") {
		t.Fatalf("provider = %v, want the per-task entry", body["provider"])
	}
	cfg, _ := os.ReadFile(e.vault.ConfigFile())
	if s := string(cfg); strings.Contains(s, testLLMToken) || strings.Contains(s, vault.ProviderName("hubk1")) || !strings.Contains(s, testScopedToken) {
		t.Fatalf("config.yaml must hold only the scoped token:\n%s", s)
	}
	if hub.calls.Load() != 0 {
		t.Fatalf("the legacy token was fetched %d times", hub.calls.Load())
	}
	if !e.h.scopedHub() {
		t.Fatal("scoped support must be remembered")
	}
}

func TestHubLLMScopedKeepsOnlyDefaultLegacyEntry(t *testing.T) {
	e, _ := newHubEnv(t)
	c := e.start(t)
	e.hub.waitFor(t, "hello", hasType(TypeHello))
	// An old-hub run writes legacy entries (the fallback still works); the first becomes the default.
	for _, k := range []string{"hubk2", "hubk3"} {
		if err := e.h.ensureHubProvider(RunData{TaskID: "t-old", Model: ModelSel{SecretID: k}}); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string { b, _ := os.ReadFile(e.vault.ConfigFile()); return string(b) }
	if s := read(); !strings.Contains(s, vault.ProviderName("hubk2")) || !strings.Contains(s, vault.ProviderName("hubk3")) {
		t.Fatalf("legacy fallback did not write the entries:\n%s", s)
	}
	// Before the hub proved scoped support, startup cleanup leaves everything alone.
	e.h.removeLegacyHubProviders()
	if !strings.Contains(read(), vault.ProviderName("hubk3")) {
		t.Fatal("legacy entry removed although scoped tokens are unproven")
	}
	e.h.noteScopedHub("other") // the hub issued a scoped token; startup cleanup now applies
	e.h.removeLegacyHubProviders()
	s := read()
	if !strings.Contains(s, vault.ProviderName("hubk2")) || strings.Contains(s, vault.ProviderName("hubk3")) {
		t.Fatalf("want only the default key's legacy entry:\n%s", s)
	}
	if strings.Count(s, testLLMToken) != 1 {
		t.Fatalf("exactly one legacy token expected:\n%s", s)
	}
	// With scoped support known, a run lacking a scoped token must fail, not write a legacy entry.
	if err := e.h.ensureHubProvider(RunData{TaskID: "t-new", Model: ModelSel{SecretID: "hubk3"}}); err == nil {
		t.Fatal("expected failure without a scoped token")
	}
	if strings.Contains(read(), vault.ProviderName("hubk3")) {
		t.Fatal("legacy entry rewritten for a non-default key")
	}
	_ = c
}
