package connectors

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEntryCommand(t *testing.T) {
	cmd, args, err := entryCommand(json.RawMessage(`"npx -y @makehq/mcp-server"`))
	if err != nil || cmd != "npx" || strings.Join(args, " ") != "-y @makehq/mcp-server" {
		t.Fatalf("simple: %q %v %v", cmd, args, err)
	}
	cmd, args, _ = entryCommand(json.RawMessage(`["uvx","mcp-server-git"]`))
	if cmd != "uvx" || len(args) != 1 {
		t.Fatalf("argv: %q %v", cmd, args)
	}
	cmd, args, _ = entryCommand(json.RawMessage(`"git clone https://x/y && cd y && npm start"`))
	if cmd != "sh" || args[0] != "-c" {
		t.Fatalf("shell: %q %v", cmd, args)
	}
	if _, _, err := entryCommand(json.RawMessage(`""`)); err == nil {
		t.Fatal("empty command accepted")
	}
}

func TestNodeServerName(t *testing.T) {
	if got := NodeServerName("N8N MCP/local"); got != "synus-n8n-mcp-local" {
		t.Fatalf("got %q", got)
	}
}

func TestEntryEnvNames(t *testing.T) {
	if n := entryEnvNames(json.RawMessage(`["A","B"]`)); len(n) != 2 {
		t.Fatalf("list: %v", n)
	}
	if n := entryEnvNames(json.RawMessage(`{"A":"x"}`)); len(n) != 1 || n[0] != "A" {
		t.Fatalf("object: %v", n)
	}
}
