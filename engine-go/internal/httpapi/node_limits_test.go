package httpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

func TestNodeLimits_ScheduleRunCapPerNode(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", scheduleCaps)
	const jid = "0123456789ab"
	for i := 0; i < 60; i++ {
		node.send(wire.FrameScheduleRun, map[string]any{"request_id": "r-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), "schedule_id": jid, "name": "n"})
		if ack := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck)); !ack.OK {
			t.Fatalf("run %d refused early: %+v", i, ack)
		}
	}
	node.send(wire.FrameScheduleRun, map[string]any{"request_id": "over-the-cap", "schedule_id": jid, "name": "n"})
	ack := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck))
	if ack.OK || ack.Code != "rate_limited" {
		t.Fatalf("61st run ack = %+v", ack)
	}
	// A re-announce of an already recorded run still gets its task.
	node.send(wire.FrameScheduleRun, map[string]any{"request_id": "r-aa", "schedule_id": jid, "name": "n"})
	if again := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck)); !again.OK {
		t.Fatalf("re-announce refused: %+v", again)
	}
}

func TestNodeLimits_FileRateAndDailyBudget(t *testing.T) {
	e := cloudE2E(t, nil, 1<<30)
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "a-vps")
	node.mustRegister(join)
	thread := e.newThread(tok, map[string]any{"title": "t", "node_id": node.id})
	tk, err := e.st.CreateTask(context.Background(), contracts.Task{
		UserID: userIDOf(t, e, tok), ThreadID: thread, NodeID: node.id, Status: contracts.TaskRunning, Title: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Daily bytes: 10 x ~19 MB fits under 200 MB, the 11th does not.
	big := make([]byte, 19<<20)
	for i := 0; i < 10; i++ {
		if code, m := e.nodeUpload(node.token, tk.ID, "b.bin", big); code != 201 {
			t.Fatalf("upload %d: %d %v", i, code, m)
		}
	}
	code, m := e.nodeUpload(node.token, tk.ID, "b.bin", big)
	if code != 429 || m["error"].(map[string]any)["code"] != "node_daily_budget" {
		t.Fatalf("over budget: %d %v", code, m)
	}
}

func TestNodeLimits_FileRatePerHour(t *testing.T) {
	e := cloudE2E(t, nil, 1<<30)
	tok := e.user("a@example.com")
	node, join := e.joinNode(tok, "a-vps")
	node.mustRegister(join)
	thread := e.newThread(tok, map[string]any{"title": "t", "node_id": node.id})
	tk, err := e.st.CreateTask(context.Background(), contracts.Task{
		UserID: userIDOf(t, e, tok), ThreadID: thread, NodeID: node.id, Status: contracts.TaskRunning, Title: "work",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < nodeFilesPerHour; i++ {
		if code, m := e.nodeUpload(node.token, tk.ID, "a.txt", []byte("x")); code != 201 {
			t.Fatalf("upload %d: %d %v", i, code, m)
		}
	}
	code, m := e.nodeUpload(node.token, tk.ID, "a.txt", []byte("x"))
	if code != 429 || m["error"].(map[string]any)["code"] != "rate_limited" {
		t.Fatalf("over rate: %d %v", code, m)
	}
}

func TestNodeLimits_DiagSectionAliases(t *testing.T) {
	got, err := linkhub.NormalizeDiagSections([]string{"agent_log", "link", "apply_log", "agent", "system", "versions"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "agent,link,apply,system,versions" {
		t.Fatalf("normalized = %v", got)
	}
	if got, err := linkhub.NormalizeDiagSections(nil); err != nil || got != nil {
		t.Fatalf("empty = %v %v", got, err)
	}
	if _, err := linkhub.NormalizeDiagSections([]string{"nope"}); err == nil {
		t.Fatal("unknown section accepted")
	}
}

func TestNodeLimits_LogsSendLinkSectionNames(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	got := ackWith(node, wire.FrameDiagnostics, map[string]any{"sections": map[string]string{"agent": "x"}, "collected_at": 1})
	code, m := e.do("GET", "/api/nodes/"+node.id+"/logs?sections=agent_log,link_log,apply_log,preflight", tok, nil)
	e.expectStatus(200, "", code, m, "logs")
	d := decodeData[wire.DiagnosticsData](t, <-got)
	if strings.Join(d.Sections, ",") != "agent,link,apply,preflight" {
		t.Fatalf("frame sections = %v", d.Sections)
	}
}

func TestNodeLimits_PlatformTokenKeepsOldWhenCreateFails(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", allAdminCaps)
	base := "/api/nodes/" + node.id + "/platform-token"
	uid := userIDOf(t, e, tok)

	s1 := node.seal(`{"v":1,"id":"tg1","kind":"platform_token","platform":"telegram","env":"TELEGRAM_BOT_TOKEN","value":"123:abc","ts":1}`)
	code, m := e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": s1, "id": "tg1"})
	e.expectStatus(202, "", code, m, "first token")
	node.ack(node.expect(wire.FramePushSecret), true, "")

	// An unrelated secret already owns the id the replacement asks for.
	if _, err := e.st.CreateSecret(context.Background(), contracts.Secret{ID: "taken", UserID: uid, Kind: wire.SecretKindPlatformToken, Label: "x"}, map[string]string{}); err != nil {
		t.Fatal(err)
	}
	s2 := node.seal(`{"v":1,"id":"taken","kind":"platform_token","platform":"telegram","env":"TELEGRAM_BOT_TOKEN","value":"456:def","ts":2}`)
	code, m = e.do("POST", base, tok, map[string]any{"platform": "telegram", "sealed": s2, "id": "taken"})
	e.expectStatus(409, "id_taken", code, m, "conflict")
	secs, _ := e.st.ListSecrets(context.Background(), uid)
	found := false
	for _, s := range secs {
		if s.ID == "tg1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the earlier token was deleted although the replacement failed: %+v", secs)
	}
}
