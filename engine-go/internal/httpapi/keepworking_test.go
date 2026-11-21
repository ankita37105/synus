package httpapi

import (
	"testing"

	"github.com/synus/hub/internal/wire"
)

// POST /messages with keep_working starts a mission (goal = content) after the
// message's task; the run frame of a thread with Bypass on carries approvals.
func TestKeepWorking_PostStartsMission(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("kw@example.com")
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

	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "Site", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	threadID := m["thread"].(map[string]any)["id"].(string)

	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tok, map[string]any{"content": "build my site", "mode": "deep", "keep_working": true})
	e.expectStatus(202, "", code, m, "post with keep_working")
	ms, ok := m["mission"].(map[string]any)
	if !ok || ms["state"] != "active" || ms["goal"] != "build my site" || ms["thread_id"] != threadID {
		t.Fatalf("mission in reply = %v", m["mission"])
	}
	run := decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if run.Approvals != "" || run.Mission != nil {
		t.Fatalf("first run = %+v", run)
	}

	// A plain message carries no mission field.
	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "Other", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread 2")
	other := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+other+"/messages", tok, map[string]any{"content": "hi"})
	e.expectStatus(202, "", code, m, "plain post")
	if _, has := m["mission"]; has {
		t.Fatalf("plain post has a mission: %v", m)
	}
}
