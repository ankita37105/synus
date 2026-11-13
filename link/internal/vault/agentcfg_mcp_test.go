package vault

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestMCPServersRejectsStdio(t *testing.T) {
	for name, raw := range map[string]string{
		"command":  `{"fs":{"command":"npx","args":["-y","x"]}}`,
		"env":      `{"fs":{"url":"https://a.example/m","env":{"K":"v"}}}`,
		"stdio":    `{"fs":{"transport":"stdio","url":"https://a.example/m"}}`,
		"no url":   `{"fs":{"headers":{"A":"b"}}}`,
		"file url": `{"fs":{"url":"file:///etc/passwd"}}`,
		"bad hdr":  `{"fs":{"url":"https://a.example/m","headers":{"A":1}}}`,
		"unknown":  `{"fs":{"url":"https://a.example/m","shell":"x"}}`,
	} {
		err := ValidateAgentConfig(map[string]json.RawMessage{"mcp_servers": json.RawMessage(raw)})
		if err == nil || !errors.Is(err, ErrMCPStdio) && !errors.Is(err, ErrConfigValue) {
			t.Errorf("%s accepted or wrong error: %v", name, err)
		}
	}
	err := ValidateAgentConfig(map[string]json.RawMessage{"mcp_servers": json.RawMessage(`{"fs":{"command":"x"}}`)})
	if !errors.Is(err, ErrMCPStdio) || !strings.Contains(err.Error(), "chat") {
		t.Fatalf("want clear stdio message, got %v", err)
	}
	if err := ValidateAgentConfig(map[string]json.RawMessage{"mcp_servers": json.RawMessage(
		`{"a":{"url":"https://a.example/m","transport":"streamable-http","headers":{"A":"b"}},"b":{"url":"http://x.example/sse","type":"sse"}}`)}); err != nil {
		t.Fatal(err)
	}
}

func TestMCPServersRedactAndRoundTrip(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	cfg := `{"a":{"url":"https://a.example/m","headers":{"Authorization":"Bearer s3cret"}}}`
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{"mcp_servers": json.RawMessage(cfg)}); err != nil {
		t.Fatal(err)
	}
	vals, err := v.AgentConfigGet()
	if err != nil {
		t.Fatal(err)
	}
	got := string(vals["mcp_servers"])
	if strings.Contains(got, "s3cret") || !strings.Contains(got, "Authorization") || !strings.Contains(got, Redacted) {
		t.Fatalf("get not redacted: %s", got)
	}
	// Echoing the redacted value back keeps the stored secret.
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{"mcp_servers": vals["mcp_servers"]}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(v.ConfigFile())
	if !strings.Contains(string(data), "s3cret") || strings.Contains(string(data), Redacted) {
		t.Fatalf("secret lost on round trip:\n%s", data)
	}
}

func TestMCPServersGetRedactsLegacyEnv(t *testing.T) {
	v := &Vault{Home: t.TempDir()}
	if err := os.WriteFile(v.ConfigFile(), []byte("mcp_servers:\n  old:\n    command: npx\n    env:\n      TOKEN: abc123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	vals, _ := v.AgentConfigGet()
	got := string(vals["mcp_servers"])
	if strings.Contains(got, "abc123") || !strings.Contains(got, "TOKEN") {
		t.Fatalf("env not redacted: %s", got)
	}
}
