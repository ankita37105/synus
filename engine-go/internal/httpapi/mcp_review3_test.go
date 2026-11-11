package httpapi

import (
	"strings"
	"testing"
	"time"
)

func TestMCP_ApprovalShowsHumanSummary(t *testing.T) {
	m := newMCPEnv(t)
	ch := make(chan string, 1)
	go func() {
		_, b := m.rpc(m.mcpTokA, rpcCall(1, "tools/call", map[string]any{"name": "github_create_issue", "arguments": map[string]any{"repo": "o/r", "title": "Fix login", "body": "details"}}), nil)
		txt, _ := toolText(t, decodeRPC(t, b))
		ch <- txt
	}()
	id := m.waitApproval(t)
	var summary, command string
	for _, ev := range m.e.events(m.tokA) {
		if ev.Kind == "approval_request" && ev.Payload["approval_id"] == id {
			summary, _ = ev.Payload["summary"].(string)
			command, _ = ev.Payload["command"].(string)
		}
	}
	if !strings.Contains(summary, "o/r") || !strings.Contains(summary, "Fix login") {
		t.Fatalf("summary lacks repo/title: %q", summary)
	}
	if !strings.Contains(command, `"title": "Fix login"`) {
		t.Fatalf("command lacks the full arguments: %q", command)
	}
	m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokA, map[string]any{"approval_id": id, "decision": "deny"})
	<-ch
}

func TestMCP_DuplicateKeyArgumentsRefused(t *testing.T) {
	m := newMCPEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"github_create_issue","arguments":{"repo":"o/r","title":"a","title":"b"}}}`
	done := make(chan string, 1)
	go func() {
		_, b := m.rpc(m.mcpTokA, body, nil)
		txt, isErr := toolText(t, decodeRPC(t, b))
		if !isErr {
			txt = "NOT AN ERROR: " + txt
		}
		done <- txt
	}()
	select {
	case txt := <-done:
		if !strings.Contains(txt, "duplicate key") {
			t.Fatalf("got %q", txt)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("duplicate-key call went to approval instead of being refused")
	}
	if m.ghIssues != 0 {
		t.Fatal("side effect ran")
	}
}

func TestNodeDeleteRevokesConnectorToken(t *testing.T) {
	m := newMCPEnv(t)
	if _, ok := m.tokens.Lookup(m.mcpTokA); !ok {
		t.Fatal("token should be valid before delete")
	}
	if code, b := m.e.do("DELETE", "/api/nodes/"+m.nodeA, m.tokA, nil); code != 204 {
		t.Fatalf("delete node: %d %v", code, b)
	}
	if _, ok := m.tokens.Lookup(m.mcpTokA); ok {
		t.Fatal("connector token survived node deletion")
	}
	if code, _ := m.rpc(m.mcpTokA, rpcCall(1, "ping", nil), nil); code != 401 {
		t.Fatalf("revoked token accepted: %d", code)
	}
}
