package httpapi

import (
	"testing"

	"github.com/synus/hub/internal/wire"
)

// A privileged approval card passes through the hub unchanged, once/deny are forwarded to the node,
// and session/always are refused at the hub (a second lock behind the link's own check).
func TestPrivilegedApprovalPassthroughAndChoices(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("priv@example.com")
	node, join := e.joinNode(tok, "vps")
	node.mustRegister(join)
	node.connect()
	eventually(t, "online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	node.expect(wire.FramePushConfig)
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{
		"kind": "model", "label": "k", "meta": map[string]any{"provider": "openai", "default_model": "m"},
		"sealed": map[string]string{node.id: node.seal("sk-aaaaaaaaaaaaaaaa")},
	})
	e.expectStatus(201, "", code, m, "secret")
	node.ack(node.expect(wire.FramePushSecret), true, "")
	eventually(t, "secret acked", func() bool {
		_, me := e.do("GET", "/api/me", tok, nil)
		return me["onboarding"].(map[string]any)["has_model"] == true
	})
	_, m = e.do("POST", "/api/threads", tok, map[string]any{"node_id": node.id})
	thread := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+thread+"/messages", tok, map[string]any{"content": "install nginx"})
	e.expectStatus(202, "", code, m, "message")
	task := m["task"].(map[string]any)["id"].(string)
	node.ack(node.expect(wire.FrameRun), true, "")
	node.event(task, "task_update", map[string]any{"id": task, "status": "running"})

	card := map[string]any{
		"approval_id": "r0123456789abcdef", "summary": "Install system packages as root: nginx",
		"kind": "privileged", "choices": []string{"once", "deny"},
		"privileged": map[string]any{"verb": "apt.install", "args": []string{"nginx"}}, "source": "chat",
	}
	node.event(task, "approval_request", card)
	node.event(task, "task_update", map[string]any{"id": task, "status": "waiting"})
	eventually(t, "card relayed", func() bool {
		for _, x := range e.events(tok) {
			if x.Kind == "approval_request" {
				return true
			}
		}
		return false
	})
	var got map[string]any
	for _, x := range e.events(tok) {
		if x.Kind == "approval_request" {
			got = x.Payload
		}
	}
	if got["kind"] != "privileged" || got["approval_id"] != "r0123456789abcdef" {
		t.Fatalf("card changed: %v", got)
	}
	if ch, _ := got["choices"].([]any); len(ch) != 2 || ch[0] != "once" || ch[1] != "deny" {
		t.Fatalf("choices changed: %v", got["choices"])
	}
	if pv, _ := got["privileged"].(map[string]any); pv["verb"] != "apt.install" {
		t.Fatalf("privileged changed: %v", got["privileged"])
	}

	// session / always never reach the node.
	for _, ch := range []string{"session", "always"} {
		code, m = e.do("POST", "/api/tasks/"+task+"/respond", tok, map[string]any{"approval_id": "r0123456789abcdef", "choice": ch})
		e.expectStatus(400, "invalid_choice", code, m, ch)
		code, m = e.do("POST", "/api/tasks/"+task+"/respond", tok, map[string]any{"approval_id": "r0123456789abcdef", "decision": "approve", "choice": ch})
		e.expectStatus(400, "invalid_choice", code, m, ch+" with decision")
	}
	// once is forwarded.
	got2 := node.answer(wire.FrameRespond, true, "")
	code, m = e.do("POST", "/api/tasks/"+task+"/respond", tok, map[string]any{"approval_id": "r0123456789abcdef", "choice": "once"})
	e.expectStatus(202, "", code, m, "once")
	rd := decodeData[wire.RespondData](t, <-got2)
	if rd.ApprovalID != "r0123456789abcdef" || rd.Decision != "approve" || rd.Choice != "once" {
		t.Fatalf("respond = %+v", rd)
	}
	// deny is forwarded.
	got3 := node.answer(wire.FrameRespond, true, "")
	code, m = e.do("POST", "/api/tasks/"+task+"/respond", tok, map[string]any{"approval_id": "r0123456789abcdef", "choice": "deny"})
	e.expectStatus(202, "", code, m, "deny")
	if rd := decodeData[wire.RespondData](t, <-got3); rd.Decision != "deny" || rd.Choice != "deny" {
		t.Fatalf("respond = %+v", rd)
	}
	// A normal command approval still accepts "always".
	node.event(task, "approval_request", map[string]any{"approval_id": "cmd1", "summary": "rm", "choices": []string{"once", "always", "deny"}})
	eventually(t, "cmd card", func() bool {
		n := 0
		for _, x := range e.events(tok) {
			if x.Kind == "approval_request" {
				n++
			}
		}
		return n == 2
	})
	got4 := node.answer(wire.FrameRespond, true, "")
	code, m = e.do("POST", "/api/tasks/"+task+"/respond", tok, map[string]any{"approval_id": "cmd1", "choice": "always"})
	e.expectStatus(202, "", code, m, "command always")
	<-got4
}
