package vault

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestMaxConcurrentChildrenAllowlisted(t *testing.T) {
	const key = "delegation.max_concurrent_children"
	if !AgentConfigAllowed(key) {
		t.Fatal("not allowlisted")
	}
	for _, bad := range []string{`0`, `33`, `-1`, `"16"`, `1.5`, `true`} {
		if err := ValidateAgentConfig(map[string]json.RawMessage{key: json.RawMessage(bad)}); !errors.Is(err, ErrConfigValue) {
			t.Errorf("%s accepted: %v", bad, err)
		}
	}
	v := &Vault{Home: t.TempDir()}
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{key: json.RawMessage(`16`)}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(v.ConfigFile())
	if err != nil || !strings.Contains(string(b), "max_concurrent_children: 16") {
		t.Fatalf("config.yaml: %s %v", b, err)
	}
	got, err := v.AgentConfigGet()
	if err != nil || string(got[key]) != "16" {
		t.Fatalf("get: %s %v", got[key], err)
	}
}
