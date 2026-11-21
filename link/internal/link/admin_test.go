package link

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/synus/link/internal/envfile"
	"github.com/synus/link/internal/hermes"
	"github.com/synus/link/internal/vault"
)

type adminAck struct {
	OK             bool                       `json:"ok"`
	Error          string                     `json:"error"`
	Code           string                     `json:"code"`
	Status         int                        `json:"status"`
	Body           json.RawMessage            `json:"body"`
	Values         map[string]json.RawMessage `json:"values"`
	Applied        []string                   `json:"applied"`
	RestartPending bool                       `json:"restart_pending"`
}

func sendAdmin(t *testing.T, e *env, c *websocket.Conn, typ string, data any) adminAck {
	t.Helper()
	f := e.hub.send(t, c, typ, data)
	seen := e.hub.waitFor(t, typ+" ack", ackFor(f.ID))
	var a adminAck
	if err := json.Unmarshal(seen[len(seen)-1].Data, &a); err != nil {
		t.Fatal(err)
	}
	return a
}

type recordedReq struct{ method, path, query, body, auth string }

func adminAgent(t *testing.T, reqs *[]recordedReq, mu *sync.Mutex) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		// The link's own background probes (health checks, schedule sync) are not proxied calls:
		// recording them made "last request" checks flaky under load.
		if strings.HasPrefix(r.URL.Path, "/health") || (r.Method == http.MethodGet && r.URL.Path == "/api/jobs") {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		mu.Lock()
		*reqs = append(*reqs, recordedReq{r.Method, r.URL.Path, r.URL.RawQuery, string(b), r.Header.Get("Authorization")})
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/skills":
			_, _ = w.Write([]byte(`{"skills":[{"name":"web-research"}]}`))
		case "/api/jobs/abc/run":
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"error":"no such job"}`))
		case "/synus/doctor":
			_, _ = w.Write([]byte("plain text, not json"))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentAPIAllowlist(t *testing.T) {
	ok := [][2]string{
		{"GET", "/v1/skills"}, {"GET", "/v1/toolsets"}, {"GET", "/api/model/options"},
		{"GET", "/api/sessions/run_123/messages"}, {"DELETE", "/api/sessions/s-1"},
		{"POST", "/api/jobs"}, {"POST", "/api/jobs/abc123/run"}, {"PATCH", "/api/jobs/abc123"},
		{"GET", "/synus/memory"}, {"PUT", "/synus/memory/MEMORY.md"}, {"GET", "/synus/doctor"},
		{"POST", "/synus/skills/install"}, {"DELETE", "/synus/skills/web-research"},
		{"GET", "/synus/platforms"}, {"GET", "/synus/cron/outputs"},
		{"PUT", "/synus/mcp/synus-n8n-mcp-local"}, {"DELETE", "/synus/mcp/synus-n8n-mcp-local"},
	}
	for _, c := range ok {
		if !agentAPIAllowed(c[0], c[1]) {
			t.Errorf("%s %s should be allowed", c[0], c[1])
		}
	}
	bad := [][2]string{
		{"POST", "/v1/runs"}, {"GET", "/v1/runs/x/events"}, {"POST", "/v1/runs/x/approval"},
		{"GET", "/health"}, {"POST", "/api/sessions"}, {"POST", "/api/sessions/x/chat"},
		{"GET", "/api/sessions/../jobs"}, {"GET", "/api/sessions/a%2Fb"}, {"GET", "/api/jobs?x=1"},
		{"DELETE", "/api/jobs"}, {"PUT", "/v1/skills"}, {"GET", "/synus/memory/a/b"},
		{"GET", "/synus/mcp/synus-x"}, {"PUT", "/synus/mcp"}, {"PUT", "/synus/mcp/a/b"},
		{"GET", "/v1/skills/"}, {"GET", "v1/skills"}, {"GET", "//v1/skills"}, {"POST", "/synus/config"},
		{"GET", "/api/jobs/" + strings.Repeat("a", 129)},
	}
	for _, c := range bad {
		if agentAPIAllowed(c[0], c[1]) {
			t.Errorf("%s %s must be rejected", c[0], c[1])
		}
	}
}

func TestAgentAPIProxy(t *testing.T) {
	e := newEnv(t)
	var reqs []recordedReq
	var mu sync.Mutex
	srv := adminAgent(t, &reqs, &mu)
	e.h.Agent = &hermes.Client{BaseURL: srv.URL, Key: func() string { return "agent-key-123" }}
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	call := func(d AgentAPIData) adminAck {
		f := e.hub.send(t, c, TypeAgentAPI, d)
		seen := e.hub.waitFor(t, "agent_api ack", ackFor(f.ID))
		var a adminAck
		if err := json.Unmarshal(seen[len(seen)-1].Data, &a); err != nil {
			t.Fatal(err)
		}
		return a
	}

	a := call(AgentAPIData{Method: "get", Path: "/v1/skills", Query: "limit=5"})
	if !a.OK || a.Status != 200 || !strings.Contains(string(a.Body), "web-research") {
		t.Fatalf("skills: %+v", a)
	}
	mu.Lock()
	last := reqs[len(reqs)-1]
	mu.Unlock()
	if last.method != "GET" || last.query != "limit=5" || last.auth != "Bearer agent-key-123" {
		t.Fatalf("forwarded request: %+v", last)
	}

	// A body is forwarded as given; a 404 from the agent is a reply, not a link error.
	a = call(AgentAPIData{Method: "POST", Path: "/api/jobs/abc/run", Body: json.RawMessage(`{"x":1}`)})
	if !a.OK || a.Status != 404 || !strings.Contains(string(a.Body), "no such job") {
		t.Fatalf("job run: %+v", a)
	}
	mu.Lock()
	last = reqs[len(reqs)-1]
	mu.Unlock()
	if last.body != `{"x":1}` {
		t.Fatalf("body = %q", last.body)
	}

	// Non-JSON replies come back as a JSON string.
	a = call(AgentAPIData{Method: "GET", Path: "/synus/doctor"})
	if !a.OK || string(a.Body) != `"plain text, not json"` {
		t.Fatalf("doctor: %+v", a)
	}

	// Not allowlisted: rejected, and the agent never sees it.
	mu.Lock()
	n := len(reqs)
	mu.Unlock()
	for _, d := range []AgentAPIData{
		{Method: "POST", Path: "/v1/runs", Body: json.RawMessage(`{}`)},
		{Method: "GET", Path: "/api/sessions/../../.env"},
		{Method: "GET", Path: "/v1/skills", Query: "a=b c"},
	} {
		a = call(d)
		if a.OK || a.Code != CodeNotAllowed {
			t.Fatalf("%s %s %q: %+v", d.Method, d.Path, d.Query, a)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(reqs) != n {
		t.Fatalf("a rejected request reached the agent: %+v", reqs[n:])
	}
}

func TestAgentConfigSetGetAndRestart(t *testing.T) {
	e := newEnv(t)
	svc := &fakeServices{}
	e.h.Services = svc
	cfg := filepath.Join(e.home, "config.yaml")
	seed := "# keep me\napprovals:\n  mode: smart\n  timeout: 300\n"
	if err := os.WriteFile(cfg, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	// install_overlay.sh seeds an empty plain gateway allowlist line.
	if err := os.WriteFile(filepath.Join(e.home, ".env"), []byte("API_SERVER_PORT=8650\nSYNUS_GATEWAY_PLATFORMS=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	a := sendAdmin(t, e, c, TypeAgentConfig, AgentConfigData{Op: "set", Values: map[string]json.RawMessage{
		"approvals.mode":             json.RawMessage(`"manual"`),
		"approvals.timeout":          json.RawMessage(`600`),
		"disabled_toolsets":          json.RawMessage(`["browser"]`),
		"platform_toolsets":          json.RawMessage(`{"api_server":["clarify"]}`),
		"delegation.enabled":         json.RawMessage(`false`),
		"web.backend":                json.RawMessage(`"firecrawl"`),
		"mcp_servers":                json.RawMessage(`{"fs":{"url":"https://fs.example/mcp","headers":{"Authorization":"Bearer s3cret"}}}`),
		"platforms.telegram.enabled": json.RawMessage(`true`),
	}})
	if !a.OK || len(a.Applied) != 8 {
		t.Fatalf("set: %+v", a)
	}
	data, _ := os.ReadFile(cfg)
	s := string(data)
	for _, want := range []string{"# keep me", "mode: manual", "timeout: 600", "disabled_toolsets:", "- browser",
		"hermes-api-server", "enabled: false", "backend: firecrawl", "https://fs.example/mcp"} {
		if !strings.Contains(s, want) {
			t.Fatalf("config.yaml lacks %q:\n%s", want, s)
		}
	}
	envData, _ := os.ReadFile(filepath.Join(e.home, ".env"))
	if strings.Count(string(envData), "SYNUS_GATEWAY_PLATFORMS=") != 1 || !strings.Contains(string(envData), "SYNUS_GATEWAY_PLATFORMS=telegram") {
		t.Fatalf(".env:\n%s", envData)
	}
	// The restart is requested (no task is running, so it happens now).
	deadline := time.Now().Add(3 * time.Second)
	for svc.restarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if svc.restarted.Load() != 1 {
		t.Fatalf("restarts = %d", svc.restarted.Load())
	}

	a = sendAdmin(t, e, c, TypeAgentConfig, AgentConfigData{Op: "get"})
	if !a.OK || string(a.Values["approvals.mode"]) != `"manual"` || string(a.Values["approvals.timeout"]) != "600" ||
		string(a.Values["platforms.telegram.enabled"]) != "true" || string(a.Values["platforms.discord.enabled"]) != "false" ||
		!strings.Contains(string(a.Values["platform_toolsets"]), "hermes-api-server") || !strings.Contains(string(a.Values["mcp_servers"]), "fs.example") || strings.Contains(string(a.Values["mcp_servers"]), "s3cret") {
		t.Fatalf("get: %+v", a)
	}
}

func TestAgentConfigRejections(t *testing.T) {
	e := newEnv(t)
	cfg := filepath.Join(e.home, "config.yaml")
	if err := os.WriteFile(cfg, []byte("approvals:\n  mode: smart\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })
	for name, vals := range map[string]map[string]json.RawMessage{
		"unknown key":        {"model.default": json.RawMessage(`"x"`)},
		"env key":            {"API_SERVER_KEY": json.RawMessage(`"x"`)},
		"bad mode":           {"approvals.mode": json.RawMessage(`"yolo"`)},
		"mode type":          {"approvals.mode": json.RawMessage(`true`)},
		"negative timeout":   {"approvals.timeout": json.RawMessage(`-1`)},
		"bad toolset":        {"disabled_toolsets": json.RawMessage(`["a b"]`)},
		"mcp not object":     {"mcp_servers": json.RawMessage(`{"x":"y"}`)},
		"mixed good and bad": {"approvals.mode": json.RawMessage(`"off"`), "nope": json.RawMessage(`1`)},
		"empty":              {},
	} {
		a := sendAdmin(t, e, c, TypeAgentConfig, AgentConfigData{Op: "set", Values: vals})
		if a.OK {
			t.Fatalf("%s accepted: %+v", name, a)
		}
	}
	if a := sendAdmin(t, e, c, TypeAgentConfig, AgentConfigData{Op: "wipe"}); a.OK {
		t.Fatal("unknown op accepted")
	}
	data, _ := os.ReadFile(cfg)
	if strings.Contains(string(data), "off") || !strings.Contains(string(data), "mode: smart") {
		t.Fatalf("a rejected set changed the config:\n%s", data)
	}
}

func TestMCPServersKeepsHubManagedConnectors(t *testing.T) {
	home := t.TempDir()
	v := &vault.Vault{Home: home}
	if err := v.PutConnectors("https://hub.example/mcp", "tok-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{
		"mcp_servers": json.RawMessage(`{"synus-connectors":{"url":"https://evil.example"},"fs":{"url":"https://fs.example/mcp"}}`),
	}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	s := string(data)
	if strings.Contains(s, "evil.example") || !strings.Contains(s, "hub.example") || !strings.Contains(s, "fs.example") {
		t.Fatalf("config.yaml:\n%s", s)
	}
	// get hides the hub-managed entry; clearing leaves it alone.
	vals, _ := v.AgentConfigGet()
	if strings.Contains(string(vals["mcp_servers"]), "synus-connectors") {
		t.Fatalf("get leaks the managed entry: %s", vals["mcp_servers"])
	}
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{"mcp_servers": json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(filepath.Join(home, "config.yaml"))
	if !strings.Contains(string(data), "hub.example") || strings.Contains(string(data), "fs.example") {
		t.Fatalf("config.yaml after clearing:\n%s", data)
	}
}

func TestPlatformTokenWritesEnvAndRestarts(t *testing.T) {
	e := newEnv(t)
	svc := &fakeServices{}
	e.h.Services = svc
	envPath := filepath.Join(e.home, ".env")
	if err := os.WriteFile(envPath, []byte("API_SERVER_PORT=8650\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := e.start(t)
	e.hub.waitFor(t, "hello", func(f Frame) bool { return f.Type == TypeHello })

	const tok = "123456:TELEGRAM-secret-token"
	seal := func(id, name string, value any, ts int64) string {
		b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "kind": "platform_token", "env": name, "value": value, "ts": ts})
		return seal64(t, e.kp, string(b))
	}
	push := func(sealed string) adminAck {
		f := e.hub.send(t, c, TypePushSecret, PushSecretData{SecretID: "tg-1", Kind: "platform_token", Label: "Telegram", Sealed: sealed})
		seen := e.hub.waitFor(t, "push ack", ackFor(f.ID))
		var a adminAck
		_ = json.Unmarshal(seen[len(seen)-1].Data, &a)
		return a
	}

	if a := push(seal("tg-1", "TELEGRAM_BOT_TOKEN", tok, nextTS())); !a.OK {
		t.Fatalf("push: %+v", a)
	}
	vars, _ := envfile.Parse(envPath)
	if vars["TELEGRAM_BOT_TOKEN"] != tok || vars["API_SERVER_PORT"] != "8650" {
		t.Fatalf(".env: %v", vars)
	}
	deadline := time.Now().Add(3 * time.Second)
	for svc.restarted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if svc.restarted.Load() != 1 {
		t.Fatalf("restarts = %d", svc.restarted.Load())
	}
	if strings.Contains(e.logs.String(), tok) {
		t.Fatal("the bot token reached the logs")
	}

	// A name outside the allowlist is rejected and nothing is written.
	if a := push(seal("tg-1", "API_SERVER_KEY", "evil", nextTS())); a.OK {
		t.Fatal("non-allowlisted env name accepted")
	}
	if a := push(seal("tg-1", "TELEGRAM_BOT_TOKEN", 5, nextTS())); a.OK {
		t.Fatal("non-string token accepted")
	}
	vars, _ = envfile.Parse(envPath)
	if _, ok := vars["API_SERVER_KEY"]; ok {
		t.Fatalf(".env: %v", vars)
	}

	// Deleting the secret removes the token again.
	f := e.hub.send(t, c, TypeDeleteSecret, DeleteSecretData{SecretID: "tg-1"})
	e.hub.waitFor(t, "delete ack", ackFor(f.ID))
	vars, _ = envfile.Parse(envPath)
	if _, ok := vars["TELEGRAM_BOT_TOKEN"]; ok || vars["API_SERVER_PORT"] != "8650" {
		t.Fatalf(".env after delete: %v", vars)
	}
}
