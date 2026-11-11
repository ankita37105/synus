package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// The MCP path applies the same permission-rule matcher as the cloud agent.

func (m *mcpEnv) createIssue(t *testing.T) (string, bool) {
	t.Helper()
	_, b := m.rpc(m.mcpTokA, rpcCall(1, "tools/call", map[string]any{"name": "github_create_issue", "arguments": map[string]any{"repo": "o/r", "title": "T"}}), nil)
	return toolText(t, decodeRPC(t, b))
}

func TestMCP_AutoRuleSkipsApproval(t *testing.T) {
	m := newMCPEnv(t)
	if err := m.e.st.SaveRules(context.Background(), m.uidA, []contracts.Rule{{ID: "r1", Action: "Create issues on GitHub", Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	txt, isErr := m.createIssue(t)
	if isErr || !strings.HasPrefix(txt, "Issue #7 created") || m.ghIssues != 1 {
		t.Fatalf("got %q err=%v issues=%d", txt, isErr, m.ghIssues)
	}
	for _, ev := range m.e.events(m.tokA) {
		if ev.Kind == "approval_request" {
			t.Fatal("auto rule still asked for approval")
		}
	}
}

func TestMCP_AutoRuleForOtherToolStillAsks(t *testing.T) {
	m := newMCPEnv(t)
	if err := m.e.st.SaveRules(context.Background(), m.uidA, []contracts.Rule{{ID: "r1", Action: "send emails", Mode: "auto"}}); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		txt, _ := m.createIssue(t)
		done <- txt
	}()
	id := m.waitApproval(t)
	if code, _ := m.e.do("POST", "/api/tasks/"+m.taskA+"/respond", m.tokA, map[string]any{"approval_id": id, "decision": "deny"}); code != 202 {
		t.Fatalf("respond: %d", code)
	}
	if txt := <-done; !strings.Contains(txt, "denied") || m.ghIssues != 0 {
		t.Fatalf("got %q issues=%d", txt, m.ghIssues)
	}
}

func TestMCP_HandOffRuleRefuses(t *testing.T) {
	m := newMCPEnv(t)
	if err := m.e.st.SaveRules(context.Background(), m.uidA, []contracts.Rule{{ID: "r1", Action: "create issues", Mode: "hand_off"}}); err != nil {
		t.Fatal(err)
	}
	txt, isErr := m.createIssue(t)
	if !isErr || !strings.Contains(txt, "do this themselves") || m.ghIssues != 0 {
		t.Fatalf("got %q err=%v issues=%d", txt, isErr, m.ghIssues)
	}
	for _, ev := range m.e.events(m.tokA) {
		if ev.Kind == "approval_request" {
			t.Fatal("hand_off must not ask")
		}
	}
}
