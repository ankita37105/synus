package link

import (
	"encoding/json"
	"testing"

	"github.com/synus/link/internal/hermes"
)

func TestConnectorRunToken(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"scoped":     {"snl_s.abc.def", "snl_s.abc.def"},
		"none":       {"", ""},
		"not an snl": {"nt_node_token", ""},
		"whitespace": {"snl_a b", ""},
		"newline":    {"snl_a\nb", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := connectorRunToken(RunData{LLMToken: c.in}); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

// Each run carries its own token on the wire; a run without one sends no field at all.
func TestRunRequestConnectorTokenWire(t *testing.T) {
	a, _ := json.Marshal(hermes.RunRequest{Input: "x", ConnectorRunToken: connectorRunToken(RunData{LLMToken: "snl_s.one"})})
	b, _ := json.Marshal(hermes.RunRequest{Input: "x", ConnectorRunToken: connectorRunToken(RunData{LLMToken: "snl_s.two"})})
	var ma, mb map[string]any
	_ = json.Unmarshal(a, &ma)
	_ = json.Unmarshal(b, &mb)
	if ma["connector_run_token"] != "snl_s.one" || mb["connector_run_token"] != "snl_s.two" {
		t.Fatalf("tokens mixed up: %v %v", ma, mb)
	}
	c, _ := json.Marshal(hermes.RunRequest{Input: "x"})
	if string(c) != `{"input":"x"}` {
		t.Fatalf("empty token must be omitted: %s", c)
	}
}
