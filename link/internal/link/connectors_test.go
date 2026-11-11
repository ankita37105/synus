package link

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/synus/link/internal/envfile"
)

func TestPushConfigMCPWritesAndRemovesConnectors(t *testing.T) {
	e := newEnv(t)
	svc := &fakeServices{}
	e.h.Services = svc
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	cfgPath := filepath.Join(e.home, "config.yaml")
	_ = os.WriteFile(cfgPath, []byte("# keep me\nmodel:\n  default: x\nmcp_servers:\n  other:\n    url: https://o.example/mcp\n"), 0o600)

	push := func(m *MCPConfig) {
		f := e.hub.send(t, c, TypePushConfig, PushConfigData{AgentName: "Nova", MCP: m})
		if a := lastAck(t, e.hub.waitFor(t, "config ack", ackFor(f.ID))); !a.OK {
			t.Fatalf("%+v", a)
		}
	}
	waitRestarts := func(n int32) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for svc.restarted.Load() < n && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(50 * time.Millisecond)
		if got := svc.restarted.Load(); got != n {
			t.Fatalf("restarts = %d, want %d", got, n)
		}
	}

	// No connectors on a fresh link: nothing to restart.
	push(nil)
	waitRestarts(0)

	m := &MCPConfig{URL: "https://hub.example/api/mcp", Token: "tok-abc 123"}
	push(m)
	waitRestarts(1)

	raw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "tok-abc") {
		t.Fatalf("token leaked into config.yaml:\n%s", raw)
	}
	var cfg struct {
		MCPServers map[string]struct {
			URL     string            `yaml:"url"`
			Headers map[string]string `yaml:"headers"`
		} `yaml:"mcp_servers"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	sc := cfg.MCPServers["synus-connectors"]
	if sc.URL != m.URL || sc.Headers["Authorization"] != "Bearer ${SYNUS_CONNECTORS_TOKEN}" {
		t.Fatalf("entry: %+v\n%s", sc, raw)
	}
	if cfg.MCPServers["other"].URL == "" || !strings.Contains(string(raw), "# keep me") {
		t.Fatalf("unrelated config lost:\n%s", raw)
	}
	env, _ := envfile.Parse(filepath.Join(e.home, ".env"))
	if env["SYNUS_CONNECTORS_TOKEN"] != "tok-abc 123" {
		t.Fatalf("env: %v", env)
	}
	if st, err := os.Stat(filepath.Join(e.home, ".env")); err != nil || (st.Mode().Perm() != 0o600 && os.PathSeparator == '/') {
		t.Fatalf(".env: %v %v", st, err)
	}
	if strings.Contains(e.logs.String(), "tok-abc") {
		t.Fatal("token logged")
	}

	// Identical push: no extra restart. A rotated token restarts once.
	push(m)
	waitRestarts(1)
	push(&MCPConfig{URL: m.URL, Token: "tok-new"})
	waitRestarts(2)

	// null removes the entry and the token, keeps everything else, restarts once.
	push(nil)
	waitRestarts(3)
	raw, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "synus-connectors") || !strings.Contains(string(raw), "other:") {
		t.Fatalf("after removal:\n%s", raw)
	}
	env, _ = envfile.Parse(filepath.Join(e.home, ".env"))
	if _, ok := env["SYNUS_CONNECTORS_TOKEN"]; ok {
		t.Fatalf("token left in .env: %v", env)
	}
}

func TestPushConfigMCPRejectsBadEndpoint(t *testing.T) {
	for _, m := range []MCPConfig{
		{URL: "http://evil.example/mcp", Token: "t"},
		{URL: "https://user:pw@hub.example/mcp", Token: "t"},
		{URL: "https://hub.example/mcp", Token: ""},
		{URL: "https://hub.example/mcp", Token: "a\nb"},
	} {
		home := t.TempDir()
		if err := ApplyConfig(home, PushConfigData{MCP: &m}); err == nil {
			t.Fatalf("accepted %+v", m)
		}
		if _, err := os.Stat(filepath.Join(home, "config.yaml")); err == nil {
			t.Fatalf("config.yaml written for %+v", m)
		}
	}
}
