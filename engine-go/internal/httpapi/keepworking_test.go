package httpapi

import (
	"context"
	"testing"

	"github.com/synus/hub/internal/contracts"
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
	// The message's own run is the mission's first cycle (cycle 0): it carries
	// the mission block, so the node gives it a report key.
	run := decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if run.Approvals != "" || run.Mission == nil || run.Mission.Goal != "build my site" || run.Mission.Cycle != 0 {
		t.Fatalf("first run = %+v (mission %+v)", run, run.Mission)
	}
	// Its done report ends the mission; no further cycle is scheduled.
	node.event(run.TaskID, wire.KindMissionReport, map[string]any{"kind": "done", "text": "site built"})
	node.event(run.TaskID, wire.KindTaskUpdate, map[string]any{"status": "done"})
	uid := userIDOf(t, e, tok)
	eventually(t, "mission done", func() bool {
		ms, err := e.st.GetMission(context.Background(), uid, threadID)
		return err == nil && ms.State == contracts.MissionDone && ms.NextWakeAt == 0 && ms.LastReport == "site built"
	})
	if ms, _ := e.st.GetMission(context.Background(), uid, threadID); ms.Cycle != 0 {
		t.Fatalf("a cycle ran after done: %+v", ms)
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

// A message sent into a thread whose mission is active is that mission's
// current cycle; a plain chat's task (no mission) cannot file a report.
func TestKeepWorking_ActiveMissionMessageIsTurn(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("kw2@example.com")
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
	uid := userIDOf(t, e, tok)
	ctx := context.Background()

	// Plain chat: its run has no mission block and its report is dropped.
	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "Plain", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	plain := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+plain+"/messages", tok, map[string]any{"content": "hi"})
	e.expectStatus(202, "", code, m, "plain post")
	run := decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if run.Mission != nil {
		t.Fatalf("plain run has a mission block: %+v", run.Mission)
	}
	node.event(run.TaskID, wire.KindMissionReport, map[string]any{"kind": "done", "text": "x"})
	node.event(run.TaskID, wire.KindTaskUpdate, map[string]any{"status": "done"})

	// keep_working starts a mission; the turn reports progress (not done).
	code, m = e.do("POST", "/api/threads", tok, map[string]any{"title": "Site", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread 2")
	threadID := m["thread"].(map[string]any)["id"].(string)
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tok, map[string]any{"content": "build my site", "keep_working": true})
	e.expectStatus(202, "", code, m, "keep_working post")
	run = decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	node.event(run.TaskID, wire.KindMissionReport, map[string]any{"kind": "report", "text": "page 1 done"})
	node.event(run.TaskID, wire.KindTaskUpdate, map[string]any{"status": "done"})
	eventually(t, "report applied", func() bool {
		ms, err := e.st.GetMission(ctx, uid, threadID)
		return err == nil && ms.State == contracts.MissionActive && ms.LastReport == "page 1 done"
	})

	// A later message in the active mission's thread is its current cycle too.
	code, m = e.do("POST", "/api/threads/"+threadID+"/messages", tok, map[string]any{"content": "also add a footer"})
	e.expectStatus(202, "", code, m, "follow-up post")
	run = decodeData[wire.RunData](t, node.expect(wire.FrameRun))
	if run.Mission == nil || run.Mission.LastReport != "page 1 done" {
		t.Fatalf("message in an active mission has no mission block: %+v", run.Mission)
	}
	node.event(run.TaskID, wire.KindMissionReport, map[string]any{"kind": "done", "text": "all done"})
	node.event(run.TaskID, wire.KindTaskUpdate, map[string]any{"status": "done"})
	eventually(t, "mission done", func() bool {
		ms, err := e.st.GetMission(ctx, uid, threadID)
		return err == nil && ms.State == contracts.MissionDone && ms.NextWakeAt == 0
	})
	if _, err := e.st.GetMission(ctx, uid, plain); err == nil {
		t.Fatal("the plain chat's report created a mission")
	}
}
