package vault

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestApprovalsDenyAllowlisted(t *testing.T) {
	for _, key := range []string{"approvals.deny", "synus.bot_deny"} {
		if !AgentConfigAllowed(key) {
			t.Fatalf("%s not allowlisted", key)
		}
		for _, bad := range []string{`"rm -rf *"`, `[1]`, `[""]`, `["a\nb"]`, `{"a":1}`, `["` + strings.Repeat("x", 257) + `"]`} {
			if err := ValidateAgentConfig(map[string]json.RawMessage{key: json.RawMessage(bad)}); !errors.Is(err, ErrConfigValue) {
				t.Errorf("%s %s accepted: %v", key, bad, err)
			}
		}
	}
	v := &Vault{Home: t.TempDir()}
	vals := map[string]json.RawMessage{
		"approvals.deny": json.RawMessage(`["curl * | sh","rm -rf *"]`),
		"synus.bot_deny": json.RawMessage(`["rm -rf *"]`),
		"approvals.mode": json.RawMessage(`"smart"`),
	}
	if _, err := v.AgentConfigSet(vals); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(v.ConfigFile())
	if err != nil || !strings.Contains(string(b), "deny:") || !strings.Contains(string(b), "bot_deny:") || !strings.Contains(string(b), "mode: smart") {
		t.Fatalf("config.yaml: %s %v", b, err)
	}
	got, err := v.AgentConfigGet()
	if err != nil || string(got["approvals.deny"]) != `["curl * | sh","rm -rf *"]` || string(got["synus.bot_deny"]) != `["rm -rf *"]` {
		t.Fatalf("get: %s %s %v", got["approvals.deny"], got["synus.bot_deny"], err)
	}
	// null clears to an empty list
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{"approvals.deny": json.RawMessage(`null`)}); err != nil {
		t.Fatal(err)
	}
	if got, _ := v.AgentConfigGet(); string(got["approvals.deny"]) != `[]` {
		t.Fatalf("after null: %s", got["approvals.deny"])
	}
}
