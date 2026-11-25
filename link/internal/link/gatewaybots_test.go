package link

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/synus/link/internal/vault"
)

func TestRenderGatewayBots(t *testing.T) {
	raw := json.RawMessage(`{"telegram":{"id":"b1","handle":"eng","name":"Ada","label":"Engineer","instructions":"Review pull requests.","rules":"Never push to main."},
		"slack":{"id":"b2","handle":"plain","name":"","instructions":""}}`)
	out, err := renderGatewayBots(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]map[string]string
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	tg := m["telegram"]
	if tg["bot_id"] != "b1" || tg["name"] != "Ada" {
		t.Fatalf("telegram entry %v", tg)
	}
	for _, want := range []string{"You are Ada (Engineer).", "Review pull requests.", "Never push to main.", "your job", "your rules"} {
		if !strings.Contains(tg["prompt"], want) {
			t.Errorf("prompt lacks %q:\n%s", want, tg["prompt"])
		}
	}
	// Same text as a hub run gets for the same bot.
	var sb strings.Builder
	addBotBlock(&sb, &RunBot{ID: "b1", Handle: "eng", Name: "Ada", Label: "Engineer", Instructions: "Review pull requests.", Rules: "Never push to main."}, false)
	if strings.TrimSpace(sb.String()) != tg["prompt"] {
		t.Fatalf("gateway prompt differs from the run prompt:\n%s\n---\n%s", tg["prompt"], sb.String())
	}
	// A bot with a handle only still names itself.
	if m["slack"]["name"] != "plain" || !strings.Contains(m["slack"]["prompt"], "You are plain.") {
		t.Fatalf("slack entry %v", m["slack"])
	}
}

func TestRenderGatewayBotsRejects(t *testing.T) {
	for _, bad := range []string{`[]`, `"x"`, `{"irc":{"id":"b","name":"A"}}`, `{"telegram":{"id":"","name":"A"}}`, `{"telegram":"x"}`} {
		if _, err := renderGatewayBots(json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	for _, clear := range []string{`null`, `{}`} {
		out, err := renderGatewayBots(json.RawMessage(clear))
		if err != nil || string(out) != `{}` {
			t.Errorf("%s -> %s %v", clear, out, err)
		}
	}
}

func TestGatewayBotsConfigRoundTrip(t *testing.T) {
	vals := map[string]json.RawMessage{
		"synus.gateway_bots": json.RawMessage(`{"discord":{"id":"b1","name":"Ada","instructions":"Be brief."}}`),
	}
	if ok, err := prepareGatewayBots(vals); !ok || err != nil {
		t.Fatalf("prepare = %v %v", ok, err)
	}
	if !vault.AgentConfigAllowed("synus.gateway_bots") || !vault.AgentConfigAllowed("platforms.slack.enabled") {
		t.Fatal("keys not allowlisted")
	}
	v := &vault.Vault{Home: t.TempDir()}
	if _, err := v.AgentConfigSet(vals); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(v.ConfigFile())
	if err != nil || !strings.Contains(string(b), "gateway_bots:") || !strings.Contains(string(b), "bot_id: b1") {
		t.Fatalf("config.yaml: %s %v", b, err)
	}
	// The unrendered hub form never reaches the vault.
	if err := vault.ValidateAgentConfig(map[string]json.RawMessage{
		"synus.gateway_bots": json.RawMessage(`{"discord":{"id":"b1","name":"Ada"}}`)}); err == nil {
		t.Fatal("hub form accepted by the vault")
	}
	if !noRestartKeys([]string{"synus.gateway_bots"}) || noRestartKeys([]string{"synus.gateway_bots", "approvals.mode"}) || noRestartKeys(nil) {
		t.Fatal("noRestartKeys")
	}
}

func TestHelloCapsIncludeGatewayBots(t *testing.T) {
	found := false
	for _, c := range runCaps() {
		found = found || c == CapGatewayBots
	}
	if !found {
		t.Fatalf("runCaps lack %q", CapGatewayBots)
	}
}

func TestSlackEnabledKey(t *testing.T) {
	v := &vault.Vault{Home: t.TempDir()}
	if _, err := v.AgentConfigSet(map[string]json.RawMessage{"platforms.slack.enabled": json.RawMessage(`true`)}); err != nil {
		t.Fatal(err)
	}
	got, err := v.AgentConfigGet()
	if err != nil || string(got["platforms.slack.enabled"]) != `true` || string(got["platforms.telegram.enabled"]) != `false` {
		t.Fatalf("get: %s %s %v", got["platforms.slack.enabled"], got["platforms.telegram.enabled"], err)
	}
}
