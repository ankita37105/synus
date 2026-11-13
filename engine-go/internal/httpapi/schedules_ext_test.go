package httpapi

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/wire"
)

var scheduleCaps = append(append([]string{}, allAdminCaps...), wire.CapScheduleRuns)

// agentJobsServer answers every agent_api frame of the node with fn until the test ends and
// records the requests.
type agentJobsServer struct {
	mu   sync.Mutex
	reqs []wire.AgentAPIData
}

func serveJobs(n *fakeNode, fn func(r wire.AgentAPIData) (int, any)) *agentJobsServer {
	s := &agentJobsServer{}
	go func() {
		for f := range n.frames {
			if f.Type != wire.FrameAgentAPI {
				continue
			}
			var r wire.AgentAPIData
			_ = json.Unmarshal(f.Data, &r)
			s.mu.Lock()
			s.reqs = append(s.reqs, r)
			s.mu.Unlock()
			status, body := fn(r)
			n.send(wire.FrameAck, map[string]any{"ref_id": f.ID, "ok": true, "status": status, "body": body})
		}
	}()
	return s
}

func (s *agentJobsServer) requests() []wire.AgentAPIData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]wire.AgentAPIData(nil), s.reqs...)
}

func jobBody(id, name, expr string, enabled bool) map[string]any {
	state := "scheduled"
	if !enabled {
		state = "paused"
	}
	return map[string]any{"job": map[string]any{
		"id": id, "name": name, "schedule": map[string]any{"kind": "cron", "expr": expr},
		"schedule_display": expr, "enabled": enabled, "state": state, "next_run_at": "2026-11-14T09:00:00+00:00",
	}}
}

func TestE2E_Schedules_CRUDAndRunNow(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	other := e.user("b@example.com")
	node := adminNodeUp(t, e, tok, "vps", scheduleCaps)
	const jid = "0123456789ab"
	srv := serveJobs(node, func(r wire.AgentAPIData) (int, any) {
		switch {
		case r.Method == "POST" && r.Path == "/api/jobs":
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			if b["schedule"] == "nonsense" {
				return 400, map[string]any{"error": "Invalid schedule 'nonsense'"}
			}
			return 200, jobBody(jid, b["name"].(string), b["schedule"].(string), b["paused"] != true)
		case r.Method == "PATCH":
			var b map[string]any
			_ = json.Unmarshal(r.Body, &b)
			name, _ := b["name"].(string)
			expr, _ := b["schedule"].(string)
			return 200, jobBody(jid, name, expr, true)
		case strings.HasSuffix(r.Path, "/pause"):
			return 200, jobBody(jid, "Weekday digest", "0 8 * * 1-5", false)
		case strings.HasSuffix(r.Path, "/run"):
			return 200, jobBody(jid, "Weekday digest", "0 8 * * 1-5", true)
		case r.Method == "DELETE":
			return 200, map[string]any{"ok": true}
		}
		return 404, map[string]any{"error": "Job not found"}
	})

	// create
	code, m := e.do("POST", "/api/schedules", tok, map[string]any{
		"node_id": node.id, "name": "Morning digest", "cron": "0 9 * * *", "prompt": "Summarise the news"})
	e.expectStatus(201, "", code, m, "create")
	sc := m["schedule"].(map[string]any)
	if sc["id"] != jid || sc["node_id"] != node.id || sc["name"] != "Morning digest" || sc["cron"] != "0 9 * * *" || sc["enabled"] != true || sc["next_run"] == nil {
		t.Fatalf("schedule = %v", sc)
	}
	first := srv.requests()[0]
	var sent map[string]any
	_ = json.Unmarshal(first.Body, &sent)
	if first.Method != "POST" || first.Path != "/api/jobs" || sent["prompt"] != "Summarise the news" || sent["deliver"] != "local" || sent["schedule"] != "0 9 * * *" {
		t.Fatalf("agent request = %+v %v", first, sent)
	}
	code, m = e.do("GET", "/api/schedules", tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if l := m["schedules"].([]any); len(l) != 1 || l[0].(map[string]any)["id"] != jid {
		t.Fatalf("list = %v", m)
	}

	// validation and the agent's own refusal
	for _, bad := range []map[string]any{
		{"node_id": node.id, "name": "", "cron": "0 9 * * *", "prompt": "x"},
		{"node_id": node.id, "name": "n", "cron": "", "prompt": "x"},
		{"node_id": node.id, "name": "n", "cron": "0 9 * * *", "prompt": ""},
		{"node_id": node.id, "name": "n", "cron": "0 9 * * *", "prompt": strings.Repeat("x", 5001)},
	} {
		if code, m = e.do("POST", "/api/schedules", tok, bad); code != 400 {
			t.Fatalf("%v -> %d %v", bad, code, m)
		}
	}
	code, m = e.do("POST", "/api/schedules", tok, map[string]any{"node_id": node.id, "name": "n", "cron": "nonsense", "prompt": "x"})
	if em, _ := m["error"].(map[string]any); code != 400 || em["code"] != "invalid_schedule" || !strings.Contains(em["message"].(string), "nonsense") {
		t.Fatalf("agent refusal -> %d %v", code, m)
	}

	// another user can neither see nor touch it
	if code, _ = e.do("PUT", "/api/schedules/"+jid, other, map[string]any{"name": "x"}); code != 404 {
		t.Fatalf("other user edit = %d", code)
	}
	if code, _ = e.do("DELETE", "/api/schedules/"+jid, other, nil); code != 404 {
		t.Fatalf("other user delete = %d", code)
	}
	if code, _ = e.do("POST", "/api/schedules", other, map[string]any{"node_id": node.id, "name": "n", "cron": "0 9 * * *", "prompt": "x"}); code != 404 {
		t.Fatalf("other user create on my node = %d", code)
	}

	// edit: PATCH for the text, pause for enabled
	before := len(srv.requests())
	code, m = e.do("PUT", "/api/schedules/"+jid, tok, map[string]any{"name": "Weekday digest", "cron": "0 8 * * 1-5", "enabled": false})
	e.expectStatus(200, "", code, m, "edit")
	sc = m["schedule"].(map[string]any)
	if sc["name"] != "Weekday digest" || sc["cron"] != "0 8 * * 1-5" || sc["enabled"] != false {
		t.Fatalf("edited = %v", sc)
	}
	got := srv.requests()[before:]
	if len(got) != 2 || got[0].Method != "PATCH" || got[0].Path != "/api/jobs/"+jid || got[1].Path != "/api/jobs/"+jid+"/pause" {
		t.Fatalf("edit frames = %+v", got)
	}
	if code, m = e.do("PUT", "/api/schedules/"+jid, tok, map[string]any{}); code != 400 {
		t.Fatalf("empty edit = %d %v", code, m)
	}

	// run now
	code, m = e.do("POST", "/api/schedules/"+jid+"/run", tok, nil)
	e.expectStatus(202, "", code, m, "run")
	if last := srv.requests(); last[len(last)-1].Path != "/api/jobs/"+jid+"/run" || last[len(last)-1].Method != "POST" {
		t.Fatalf("run frame = %+v", last[len(last)-1])
	}

	// delete
	if code, _ = e.do("DELETE", "/api/schedules/"+jid, tok, nil); code != 204 {
		t.Fatalf("delete = %d", code)
	}
	code, m = e.do("GET", "/api/schedules", tok, nil)
	e.expectStatus(200, "", code, m, "list after delete")
	if l := m["schedules"].([]any); len(l) != 0 {
		t.Fatalf("list after delete = %v", l)
	}
	if code, _ = e.do("POST", "/api/schedules/"+jid+"/run", tok, nil); code != 404 {
		t.Fatalf("run after delete = %d", code)
	}
}

func TestE2E_Schedules_OfflineAndOldLink(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	// an older link: no agent_api capability
	old := adminNodeUp(t, e, tok, "old", []string{})
	code, m := e.do("POST", "/api/schedules", tok, map[string]any{"node_id": old.id, "name": "n", "cron": "0 9 * * *", "prompt": "x"})
	if code != 501 {
		t.Fatalf("old link -> %d %v", code, m)
	}
	if code, m = e.do("POST", "/api/schedules", tok, map[string]any{"node_id": "nope", "name": "n", "cron": "0 9 * * *", "prompt": "x"}); code != 404 {
		t.Fatalf("unknown node -> %d %v", code, m)
	}
}

func TestE2E_ScheduleRun_OutputLandsInTheScheduledThread(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("a@example.com")
	node := adminNodeUp(t, e, tok, "vps", scheduleCaps)
	const jid = "0123456789ab"

	node.send(wire.FrameSchedules, map[string]any{"schedules": []map[string]any{
		{"id": jid, "name": "Morning digest", "cron": "0 9 * * *", "enabled": true}}})
	eventually(t, "schedule mirrored", func() bool {
		_, m := e.do("GET", "/api/schedules", tok, nil)
		l, _ := m["schedules"].([]any)
		return len(l) == 1
	})

	node.send(wire.FrameScheduleRun, map[string]any{"request_id": jid + "-1-aaaa", "schedule_id": jid, "name": "Morning digest", "started_at": time.Now().Unix() - 5})
	ack := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck))
	if !ack.OK || ack.TaskID == "" || ack.ThreadID == "" {
		t.Fatalf("ack = %+v", ack)
	}
	// announced again (a link restart): same task, no second thread
	node.send(wire.FrameScheduleRun, map[string]any{"request_id": jid + "-1-aaaa", "schedule_id": jid, "name": "Morning digest"})
	again := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck))
	if !again.OK || again.TaskID != ack.TaskID || again.ThreadID != ack.ThreadID {
		t.Fatalf("second ack = %+v want %+v", again, ack)
	}

	node.event(ack.TaskID, "task_update", map[string]any{"status": "running"})
	node.event(ack.TaskID, "message", map[string]any{"id": "cron-" + jid + "-1-aaaa", "content": "Three headlines today."})
	node.event(ack.TaskID, "task_update", map[string]any{"status": "done"})

	eventually(t, "message in the Scheduled thread", func() bool {
		code, m := e.do("GET", "/api/threads/"+ack.ThreadID+"/messages", tok, nil)
		if code != 200 {
			return false
		}
		l, _ := m["messages"].([]any)
		return len(l) == 1 && l[0].(map[string]any)["content"] == "Three headlines today."
	})
	code, m := e.do("GET", "/api/threads", tok, nil)
	e.expectStatus(200, "", code, m, "threads")
	scheduled := 0
	for _, x := range m["threads"].([]any) {
		th := x.(map[string]any)
		if th["title"] == "Scheduled" {
			scheduled++
			if th["id"] != ack.ThreadID || th["node_id"] != node.id {
				t.Fatalf("thread = %v", th)
			}
		}
	}
	if scheduled != 1 {
		t.Fatalf("%d Scheduled threads", scheduled)
	}

	// a run with a second request id joins the same thread; history lists both, newest first
	node.send(wire.FrameScheduleRun, map[string]any{"request_id": jid + "-2-bbbb", "schedule_id": jid, "name": "Morning digest"})
	second := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck))
	if !second.OK || second.TaskID == ack.TaskID || second.ThreadID != ack.ThreadID {
		t.Fatalf("second run = %+v", second)
	}
	node.event(second.TaskID, "task_update", map[string]any{"status": "failed", "error": "boom"})
	eventually(t, "second run failed", func() bool {
		_, m := e.do("GET", "/api/schedules/"+jid+"/runs", tok, nil)
		l, _ := m["runs"].([]any)
		return len(l) == 2 && l[0].(map[string]any)["status"] == "failed"
	})
	code, m = e.do("GET", "/api/schedules/"+jid+"/runs", tok, nil)
	e.expectStatus(200, "", code, m, "runs")
	runs := m["runs"].([]any)
	r0, r1 := runs[0].(map[string]any), runs[1].(map[string]any)
	if r0["task_id"] != second.TaskID || r1["task_id"] != ack.TaskID || r1["status"] != "done" || r1["thread_id"] != ack.ThreadID ||
		r1["started_at"] == nil || r1["finished_at"] == nil {
		t.Fatalf("runs = %v", runs)
	}

	// another user sees neither, and a bad payload is refused
	otherTok := e.user("b@example.com")
	if code, _ = e.do("GET", "/api/schedules/"+jid+"/runs", otherTok, nil); code != 404 {
		t.Fatalf("other user runs = %d", code)
	}
	node.send(wire.FrameScheduleRun, map[string]any{"request_id": "", "schedule_id": jid})
	if bad := decodeData[wire.ScheduleRunAckData](t, node.expect(wire.FrameScheduleRunAck)); bad.OK || bad.Code == "" {
		t.Fatalf("bad payload ack = %+v", bad)
	}
}
