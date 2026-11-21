package httpapi

import (
	"encoding/json"
	"testing"

	"github.com/synus/hub/internal/wire"
)

// A cron run started by a job a chat created lands in that chat (autonomy
// contract 3: schedule_run.origin_thread); a foreign, unknown or other-server
// chat falls back to the Scheduled thread.
func TestScheduleRunOriginThread(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", scheduleCaps)
	other := adminNodeUp(t, e, tok, "vps2", scheduleCaps)
	const jid = "0123456789ab"

	mine := e.newThread(tok, map[string]any{"title": "Daily SEO", "node_id": node.id})
	loose := e.newThread(tok, map[string]any{"title": "No server yet"})
	elsewhere := e.newThread(tok, map[string]any{"title": "Other box", "node_id": other.id})
	otherTok := e.user("b@example.com")
	foreign := e.newThread(otherTok, map[string]any{"title": "Not yours"})

	run := func(req, origin string) wire.ScheduleRunAckData {
		t.Helper()
		node.send(wire.FrameScheduleRun, map[string]any{"request_id": req, "schedule_id": jid, "name": "Digest", "origin_thread": origin})
		ack := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck))
		if !ack.OK || ack.TaskID == "" {
			t.Fatalf("ack = %+v", ack)
		}
		return ack
	}
	if a := run(jid+"-1-aaaa", mine); a.ThreadID != mine {
		t.Fatalf("origin chat: thread %s want %s", a.ThreadID, mine)
	}
	if a := run(jid+"-2-aaaa", loose); a.ThreadID != loose {
		t.Fatalf("chat without a server: thread %s want %s", a.ThreadID, loose)
	}
	fallback := run(jid+"-3-aaaa", "no-such-thread").ThreadID
	if fallback == "" || fallback == mine || fallback == loose {
		t.Fatalf("unknown origin went to %s", fallback)
	}
	if a := run(jid+"-4-aaaa", foreign); a.ThreadID != fallback {
		t.Fatalf("another user's chat: thread %s want Scheduled %s", a.ThreadID, fallback)
	}
	if a := run(jid+"-5-aaaa", elsewhere); a.ThreadID != fallback {
		t.Fatalf("another server's chat: thread %s want Scheduled %s", a.ThreadID, fallback)
	}
	if a := run(jid+"-6-aaaa", ""); a.ThreadID != fallback {
		t.Fatalf("no origin: thread %s want Scheduled %s", a.ThreadID, fallback)
	}
}

// The hub refuses a helpers-at-once value outside 1..32 before it reaches the server.
func TestAgentConfigValueValid(t *testing.T) {
	k := "delegation.max_concurrent_children"
	for _, ok := range []string{"1", "16", "32"} {
		if !wire.AgentConfigValueValid(k, json.RawMessage(ok)) {
			t.Fatalf("%s refused", ok)
		}
	}
	for _, bad := range []string{"0", "33", "-1", "1.5", `"16"`, "16 17", "null", "true", ""} {
		if wire.AgentConfigValueValid(k, json.RawMessage(bad)) {
			t.Fatalf("%q accepted", bad)
		}
	}
	if !wire.AgentConfigValueValid("approvals.mode", json.RawMessage(`"smart"`)) {
		t.Fatal("other keys must pass")
	}
}

func TestNodeAdmin_HelpersAtOnceValueChecked(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	for _, bad := range []any{0, 33, "16", 2.5} {
		code, m := e.do("PUT", "/api/nodes/"+node.id+"/agent-config", tok,
			map[string]any{"values": map[string]any{"delegation.max_concurrent_children": bad}})
		e.expectStatus(400, "invalid_value", code, m, "bad helpers value")
	}
	got := ackWith(node, wire.FrameAgentConfig, map[string]any{"applied": []string{"delegation.max_concurrent_children"}})
	code, m := e.do("PUT", "/api/nodes/"+node.id+"/agent-config", tok,
		map[string]any{"values": map[string]any{"delegation.max_concurrent_children": 24}})
	e.expectStatus(200, "", code, m, "helpers set")
	if c := decodeData[wire.AgentConfigData](t, <-got); string(c.Values["delegation.max_concurrent_children"]) != "24" {
		t.Fatalf("frame = %+v", c)
	}
}
