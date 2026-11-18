package vault

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/envfile"
)

func perm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != want {
		t.Fatalf("%s perm %v want %v", path, st.Mode().Perm(), want)
	}
}

func TestPutModelKnownProvider(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	_ = os.WriteFile(v.ConfigFile(), []byte("# keep me\nmodel:\n  default: x\n"), 0o600)
	if err := v.PutModel("sec-123", "My OpenAI", ModelMeta{Provider: "openai", DefaultModel: "gpt-5"}, "sk-live-abc"); err != nil {
		t.Fatal(err)
	}
	env, _ := envfile.Parse(v.EnvFile())
	if env[EnvVarName("sec-123")] != "sk-live-abc" {
		t.Fatalf("env: %v", env)
	}
	perm(t, v.EnvFile(), 0o600)
	raw, _ := os.ReadFile(v.ConfigFile())
	if !strings.Contains(string(raw), "# keep me") {
		t.Fatalf("comment lost:\n%s", raw)
	}
	if strings.Contains(string(raw), "sk-live-abc") {
		t.Fatal("api key must never be written to config.yaml")
	}
	var cfg map[string]any
	_ = yaml.Unmarshal(raw, &cfg)
	p := cfg["providers"].(map[string]any)[ProviderName("sec-123")].(map[string]any)
	if p["api"] != "https://api.openai.com/v1" || p["key_env"] != EnvVarName("sec-123") || p["model"] != "gpt-5" || p["name"] != "My OpenAI" {
		t.Fatalf("provider: %v", p)
	}
	if err := v.PutModel("sec-123", "My OpenAI", ModelMeta{Provider: "openai"}, "sk-rotated"); err != nil {
		t.Fatal(err)
	}
	env, _ = envfile.Parse(v.EnvFile())
	if env[EnvVarName("sec-123")] != "sk-rotated" {
		t.Fatal("not rotated")
	}
	if err := v.Delete("sec-123"); err != nil {
		t.Fatal(err)
	}
	env, _ = envfile.Parse(v.EnvFile())
	raw, _ = os.ReadFile(v.ConfigFile())
	if _, ok := env[EnvVarName("sec-123")]; ok || strings.Contains(string(raw), ProviderName("sec-123")) || !strings.Contains(string(raw), "# keep me") {
		t.Fatalf("delete left traces: %v\n%s", env, raw)
	}
}

func TestPutModelCustomAndValidation(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	bad := map[string]ModelMeta{
		"custom needs base_url":        {Provider: "custom"},
		"plain http remote":            {Provider: "custom", BaseURL: "http://evil.example.com/v1"},
		"embedded credentials":         {Provider: "custom", BaseURL: "https://u:p@x.com/v1"},
		"known provider http override": {Provider: "openai", BaseURL: "http://api.openai.com/v1"},
		"unknown provider":             {Provider: "evilcorp"},
	}
	for name, m := range bad {
		if err := v.PutModel("a", "l", m, "k"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := v.PutModel("a", "l", ModelMeta{Provider: "custom", BaseURL: "https://llm.example.com/v1/"}, "bad\nkey"); err == nil {
		t.Fatal("newline key refused")
	}
	if err := v.PutModel("a", "l", ModelMeta{Provider: "custom", BaseURL: "https://llm.example.com/v1/"}, "k"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "a/b", "../x", "a b", strings.Repeat("x", 65)} {
		if err := v.PutModel(id, "l", ModelMeta{Provider: "openai"}, "k"); err == nil {
			t.Errorf("id %q accepted", id)
		}
		if err := v.PutEnv(id, "l", EnvMeta{}, EnvCreds{}); err == nil {
			t.Errorf("env id %q accepted", id)
		}
		if err := v.Delete(id); err == nil {
			t.Errorf("delete id %q accepted", id)
		}
	}
}

func TestEnvJSONMergeDeleteAndPerms(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	c := EnvCreds{Username: "u", Password: "p", Extra: "x"}
	if err := v.PutEnv("e1", "GitHub", EnvMeta{SiteURL: "https://github.com"}, c); err != nil {
		t.Fatal(err)
	}
	if err := v.PutEnv("e2", "Other", EnvMeta{SiteURL: "https://o.com"}, c); err != nil {
		t.Fatal(err)
	}
	c.Password = "p2"
	if err := v.PutEnv("e1", "GitHub", EnvMeta{SiteURL: "https://github.com"}, c); err != nil {
		t.Fatal(err)
	}
	perm(t, v.EnvJSON(), 0o600)
	perm(t, v.SecretsDir(), 0o700)
	var entries []EnvEntry
	raw, _ := os.ReadFile(v.EnvJSON())
	_ = json.Unmarshal(raw, &entries)
	if len(entries) != 2 || entries[0].Password != "p2" || entries[0].SiteURL != "https://github.com" {
		t.Fatalf("%+v", entries)
	}
	if err := v.Delete("e1"); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(v.EnvJSON())
	entries = nil
	_ = json.Unmarshal(raw, &entries)
	if len(entries) != 1 || entries[0].ID != "e2" {
		t.Fatalf("%+v", entries)
	}
	if err := v.Delete("never-existed"); err != nil {
		t.Fatal(err)
	}
}

func TestWipeAll(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	_ = os.WriteFile(v.EnvFile(), []byte("API_SERVER_KEY=keepme\n"), 0o600)
	_ = v.PutModel("m1", "M", ModelMeta{Provider: "groq"}, "gk")
	_ = v.PutEnv("e1", "E", EnvMeta{}, EnvCreds{Password: "pw"})
	if err := v.WipeAll(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(v.SecretsDir()); err == nil {
		t.Fatal("secrets dir remains")
	}
	env, _ := envfile.Parse(v.EnvFile())
	raw, _ := os.ReadFile(v.ConfigFile())
	if len(env) != 1 || env["API_SERVER_KEY"] != "keepme" || strings.Contains(string(raw), ProviderName("m1")) {
		t.Fatalf("%v\n%s", env, raw)
	}
}

func TestNamesAreOneToOne(t *testing.T) {
	if EnvVarName("ab") != "SYNUS_KEY_6162" || ProviderName("ab") != "synus-6162" {
		t.Fatal(EnvVarName("ab"), ProviderName("ab"))
	}
	// Ids that the old slug mapping collapsed onto one variable must now differ.
	seen := map[string]string{}
	for _, id := range []string{"a-b", "a_b", "A-B", "a--b", "-a-b"} {
		n := EnvVarName(id)
		if prev, dup := seen[n]; dup {
			t.Fatalf("%q and %q collide on %s", prev, id, n)
		}
		seen[n] = id
		if !regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`).MatchString(n) {
			t.Fatalf("%q is not a valid env var name", n)
		}
	}
}

func readModelBlock(t *testing.T, v *Vault) (provider, def string, root map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(v.ConfigFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	m, _ := root["model"].(map[string]any)
	provider, _ = m["provider"].(string)
	def, _ = m["default"].(string)
	return
}

func TestLoopbackHTTPOnlyForCustom(t *testing.T) {
	ok := []string{"http://localhost:11434/v1", "http://127.0.0.1:1234/v1", "http://127.1.2.3/v1", "http://[::1]:8080/v1", "https://llm.example.com/v1"}
	for _, u := range ok {
		if _, err := ResolveBaseURL("custom", u); err != nil {
			t.Errorf("%s: %v", u, err)
		}
	}
	bad := []string{"http://evil.example.com/v1", "http://localhost.evil.com/v1", "http://10.0.0.5/v1", "http://0.0.0.0/v1", "ftp://localhost/v1", "http://127.0.0.1@evil.com/v1"}
	for _, u := range bad {
		_, err := ResolveBaseURL("custom", u)
		if err == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if _, err := ResolveBaseURL("openai", "http://localhost:1/v1"); !errors.Is(err, CodeBaseURLMustBeHTTPS) {
		t.Errorf("known provider over loopback http: %v", err)
	}
	if _, err := ResolveBaseURL("custom", "http://evil.example.com/v1"); !errors.Is(err, CodeBaseURLMustBeHTTPS) {
		t.Errorf("code: %v", err)
	}
	if c, ok := PublicCode(errors.New("base_url_must_be_https")); !ok || c != "base_url_must_be_https" {
		t.Errorf("string code not recognised: %q %v", c, ok)
	}
	if _, ok := PublicCode(errors.New("write env file: secret")); ok {
		t.Error("arbitrary error treated as public code")
	}
}

func TestFirstModelBecomesDefaultAndDeleteRepoints(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	// Fresh overlay-style config with an empty default provider; comments must survive.
	cfg := "# keep me\nmodel:\n  default: \"\"\n  provider: \"\"\n  streaming: true\n"
	if err := os.WriteFile(v.ConfigFile(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := v.PutModel("a", "A", ModelMeta{Provider: "openai", DefaultModel: "gpt-5"}, "k1"); err != nil {
		t.Fatal(err)
	}
	p, d, _ := readModelBlock(t, v)
	if p != "custom:"+ProviderName("a") || d != "gpt-5" {
		t.Fatalf("default not set: %q %q", p, d)
	}
	raw, _ := os.ReadFile(v.ConfigFile())
	if !strings.Contains(string(raw), "# keep me") || !strings.Contains(string(raw), "streaming: true") {
		t.Fatalf("config clobbered:\n%s", raw)
	}
	// A second secret must not steal an already usable default.
	if err := v.PutModel("b", "B", ModelMeta{Provider: "groq", DefaultModel: "llama"}, "k2"); err != nil {
		t.Fatal(err)
	}
	if p, _, _ = readModelBlock(t, v); p != "custom:"+ProviderName("a") {
		t.Fatalf("default stolen: %q", p)
	}
	// Deleting the default re-points to the remaining secret.
	if err := v.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if p, d, _ = readModelBlock(t, v); p != "custom:"+ProviderName("b") || d != "llama" {
		t.Fatalf("not re-pointed: %q %q", p, d)
	}
	// Deleting the last one clears it.
	if err := v.Delete("b"); err != nil {
		t.Fatal(err)
	}
	if p, _, _ = readModelBlock(t, v); p != "" {
		t.Fatalf("not cleared: %q", p)
	}
}

func TestDanglingAndMissingDefaultAndUserDefaultKept(t *testing.T) {
	// Dangling default pointing to a provider that no longer exists.
	v := &Vault{Home: t.TempDir()}
	os.WriteFile(v.ConfigFile(), []byte("model:\n  provider: custom:synus-dead\n  default: old\n"), 0o600)
	if err := v.PutModel("a", "A", ModelMeta{Provider: "openai"}, "k"); err != nil {
		t.Fatal(err)
	}
	if p, d, _ := readModelBlock(t, v); p != "custom:"+ProviderName("a") || d != "" {
		t.Fatalf("dangling default kept: %q %q", p, d)
	}
	// No config at all (no model block).
	v2 := &Vault{Home: t.TempDir()}
	if err := v2.PutModel("a", "A", ModelMeta{Provider: "openai", DefaultModel: "m"}, "k"); err != nil {
		t.Fatal(err)
	}
	if p, d, _ := readModelBlock(t, v2); p != "custom:"+ProviderName("a") || d != "m" {
		t.Fatalf("missing block: %q %q", p, d)
	}
	// A user-chosen built-in default stays, also across delete.
	v3 := &Vault{Home: t.TempDir()}
	os.WriteFile(v3.ConfigFile(), []byte("model:\n  provider: openrouter\n  default: x/y\n"), 0o600)
	if err := v3.PutModel("a", "A", ModelMeta{Provider: "openai"}, "k"); err != nil {
		t.Fatal(err)
	}
	if err := v3.Delete("a"); err != nil {
		t.Fatal(err)
	}
	if p, d, _ := readModelBlock(t, v3); p != "openrouter" || d != "x/y" {
		t.Fatalf("user default changed: %q %q", p, d)
	}
	// A YAML-injection-looking default_model stays a plain scalar.
	v4 := &Vault{Home: t.TempDir()}
	if err := v4.PutModel("a", "A", ModelMeta{Provider: "openai", DefaultModel: "m\": evil: [x"}, "k"); err != nil {
		t.Fatal(err)
	}
	if _, d, root := readModelBlock(t, v4); d != "m\": evil: [x" || len(root) != 2 {
		t.Fatalf("injection: %q %v", d, root)
	}
}

func TestPutModelHubProxy(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	base := HubProxyURL("https://hub.example.com/")
	if base != "https://hub.example.com/api/node/llm/openai/v1" {
		t.Fatalf("base: %s", base)
	}
	if err := v.PutModel("hubk", "x", ModelMeta{Provider: HubProviderKind, BaseURL: base}, "snl_token-1"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(v.ConfigFile())
	for _, want := range []string{ProviderName("hubk"), base, "api_key: snl_token-1", "X-Synus-Secret-Id: hubk"} {
		if !strings.Contains(string(cfg), want) {
			t.Errorf("config lacks %q:\n%s", want, cfg)
		}
	}
	if env, _ := os.ReadFile(v.EnvFile()); strings.Contains(string(env), "snl_token-1") {
		t.Error("token must not be in .env")
	}
	// A refreshed token replaces the old one.
	if err := v.PutModel("hubk", "x", ModelMeta{Provider: HubProviderKind, BaseURL: base}, "snl_token-2"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = os.ReadFile(v.ConfigFile())
	if strings.Contains(string(cfg), "snl_token-1") || !strings.Contains(string(cfg), "snl_token-2") {
		t.Errorf("token not refreshed:\n%s", cfg)
	}
	if err := v.Delete("hubk"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = os.ReadFile(v.ConfigFile())
	if strings.Contains(string(cfg), ProviderName("hubk")) {
		t.Errorf("provider not removed:\n%s", cfg)
	}
	// Validation: remote http and a missing URL are rejected; loopback http (dev hub) is fine.
	if err := v.PutModel("h2", "x", ModelMeta{Provider: HubProviderKind, BaseURL: "http://evil.example.com/api"}, "snl_t"); !errors.Is(err, CodeBaseURLMustBeHTTPS) {
		t.Errorf("remote http: %v", err)
	}
	if err := v.PutModel("h2", "x", ModelMeta{Provider: HubProviderKind}, "snl_t"); !errors.Is(err, CodeBaseURLRequired) {
		t.Errorf("missing url: %v", err)
	}
	if err := v.PutModel("h2", "x", ModelMeta{Provider: HubProviderKind, BaseURL: HubProxyURL("http://127.0.0.1:8080")}, "snl_t"); err != nil {
		t.Errorf("loopback http: %v", err)
	}
}

func TestPutModelHubProxyRefusesNodeToken(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	base := HubProxyURL("https://hub.example.com")
	for _, tok := range []string{"snt_nodetokennodetoken", "node-token-1", "sk-abc"} {
		if err := v.PutModel("hubk", "x", ModelMeta{Provider: HubProviderKind, BaseURL: base}, tok); !errors.Is(err, CodeHubTokenInvalid) {
			t.Errorf("%q: err = %v, want hub_token_invalid", tok, err)
		}
	}
	if cfg, err := os.ReadFile(v.ConfigFile()); err == nil && strings.Contains(string(cfg), "snt_") {
		t.Errorf("a refused token must not reach config.yaml:\n%s", cfg)
	}
}

// A per-task hub route must never become the agent's default model: its token dies with the task,
// and a later run falling back to the default would call the hub with a finished task's token (403
// "that task is not running", seen on a real VPS 2026-11-18). Deleting it must also work.
func TestTaskRouteNeverDefault(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	base := HubProxyURL("https://hub.example.com")
	id := TaskRouteIDPrefix + "0123456789abcdef"
	if err := v.PutModel(id, "x", ModelMeta{Provider: HubProviderKind, BaseURL: base, DefaultModel: "m1"}, "snl_s_task-token"); err != nil {
		t.Fatal(err)
	}
	cfg, _ := os.ReadFile(v.ConfigFile())
	if !strings.Contains(string(cfg), ProviderName(id)+":") {
		t.Fatalf("task route not written:\n%s", cfg)
	}
	if strings.Contains(string(cfg), "custom:"+ProviderName(id)) {
		t.Errorf("task route became the default model:\n%s", cfg)
	}
	if err := v.Delete(id); err != nil {
		t.Fatal(err)
	}
	if cfg, _ = os.ReadFile(v.ConfigFile()); strings.Contains(string(cfg), ProviderName(id)) {
		t.Errorf("task route not removed:\n%s", cfg)
	}
	// A normal hub key still becomes the default when there is none.
	if err := v.PutModel("hubk", "x", ModelMeta{Provider: HubProviderKind, BaseURL: base, DefaultModel: "m1"}, "snl_token-1"); err != nil {
		t.Fatal(err)
	}
	if cfg, _ = os.ReadFile(v.ConfigFile()); !strings.Contains(string(cfg), "custom:"+ProviderName("hubk")) {
		t.Errorf("hub key did not become the default:\n%s", cfg)
	}
}
