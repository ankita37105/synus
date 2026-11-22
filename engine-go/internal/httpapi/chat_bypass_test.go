package httpapi

import (
	"testing"

	"github.com/synus/hub/internal/wire"
)

// POST /messages with bypass saves the chat setting before the run starts, so
// the first message of a new chat already runs with Bypass.
func TestPostMessage_BypassOnFreshThread(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("bp@example.com")
	node, join := e.joinNode(tok, "box")
	node.mustRegister(join)
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{
		"kind": "model", "label": "OpenAI", "meta": map[string]any{"provider": "openai", "default_model": "gpt-test"},
		"sealed": map[string]string{node.id: node.seal("sk-test-key-123456")},
	})
	e.expectStatus(201, "", code, m, "create secret")
	node.connect()
	eventually(t, "node online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	pf := node.expect(wire.FramePushSecret)
	node.expect(wire.FramePushConfig)
	node.ack(pf, true, "")

	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "Fresh", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	threadID := m["thread"].(map[string]any)["id"].(string)

	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tok, map[string]any{"content": "go", "bypass": true})
	e.expectStatus(202, "", code, m, "post with bypass")
	run := decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if run.Approvals != wire.ApprovalsBypass {
		t.Fatalf("first run approvals = %q, want bypass", run.Approvals)
	}
	code, m = e.do("GET", "/api/threads/"+threadID+"/settings", tok, nil)
	e.expectStatus(200, "", code, m, "settings")
	if m["settings"].(map[string]any)["bypass"] != true {
		t.Fatalf("settings = %v", m)
	}

	// bypass:false turns it off for the next run; another user cannot touch it.
	other := e.user("bp2@example.com")
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", other, map[string]any{"content": "x", "bypass": false})
	if code != 404 {
		t.Fatalf("other user post = %d %v", code, m)
	}
	code, m = e.do("GET", "/api/threads/"+threadID+"/settings", tok, nil)
	if m["settings"].(map[string]any)["bypass"] != true {
		t.Fatalf("settings changed by other user: %v", m)
	}
}
