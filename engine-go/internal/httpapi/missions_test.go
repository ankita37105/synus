package httpapi

import (
	"context"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// TestMissionLoopOverLink: PUT active starts cycle 1 on a connected server; the
// node's mission_report + task_update(done) flow through events.go into the mission.
func TestMissionLoopOverLink(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("loop@example.com")
	node, join := e.joinNode(tok, "vps")
	node.mustRegister(join)
	ws, _, err := node.dial(node.token)
	if err != nil {
		t.Fatal(err)
	}
	node.attach(ws)
	node.send(wire.FrameHello, map[string]any{
		"node_id": node.id, "agent_version": "1.0.0", "protocol": 2,
		"resources": map[string]any{"cpu_pct": 1.0, "mem_used_mb": 1, "mem_total_mb": 2, "disk_used_gb": 1.0, "disk_total_gb": 2.0},
	})
	uid := userIDOf(t, e, tok)
	ctx := context.Background()
	eventually(t, "node online", func() bool {
		n, err := e.st.GetNode(ctx, uid, node.id)
		return err == nil && n.Status == contracts.NodeStatusOnline
	})
	if _, err := e.st.CreateSecret(ctx, contracts.Secret{ID: "sec-loop", UserID: uid, Kind: "model", Label: "k", Meta: []byte(`{"default_model":"m"}`)}, map[string]string{node.id: "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AckSecret(ctx, uid, node.id, "sec-loop", true, ""); err != nil {
		t.Fatal(err)
	}
	code, m := e.do("POST", "/api/threads", tok, map[string]any{"title": "seo", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	thread := m["thread"].(map[string]any)["id"].(string)

	runs := node.answer(wire.FrameRun, true, "")
	code, m = e.do("PUT", "/api/threads/"+thread+"/mission", tok, map[string]any{"state": "active", "goal": "Grow traffic"})
	e.expectStatus(200, "", code, m, "start")
	var f wire.Frame
	select {
	case f = <-runs:
	case <-time.After(6 * time.Second):
		t.Fatal("no run frame for cycle 1")
	}
	run := decodeData[wire.RunData](t, f)
	task, err := e.st.GetTask(ctx, uid, run.TaskID)
	if err != nil || task.Title != "Mission · cycle 1" {
		t.Fatalf("cycle task: %+v %v", task, err)
	}
	node.event(run.TaskID, wire.KindMissionReport, map[string]any{"kind": "report", "text": "audited 40 pages"})
	node.event(run.TaskID, wire.KindTaskUpdate, map[string]any{"status": "done"})
	eventually(t, "report applied", func() bool {
		ms, err := e.st.GetMission(ctx, uid, thread)
		return err == nil && ms.LastReport == "audited 40 pages" && ms.State == contracts.MissionActive && ms.NextWakeAt > 0
	})
}

func TestMissionRoutes(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("mission@example.com")
	other := e.user("other@example.com")
	uid := userIDOf(t, e, tok)
	ctx := context.Background()
	n, err := e.st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "vps", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	if err != nil {
		t.Fatal(err)
	}
	code, m := e.do("POST", "/api/threads", tok, map[string]any{"title": "seo", "node_id": n.ID})
	e.expectStatus(201, "", code, m, "thread")
	thread := m["thread"].(map[string]any)["id"].(string)
	base := "/api/threads/" + thread

	code, m = e.do("GET", base+"/mission", tok, nil)
	e.expectStatus(200, "", code, m, "get none")
	if v, ok := m["mission"]; !ok || v != nil {
		t.Fatalf("mission = %v, want null", m)
	}

	code, m = e.do("PUT", base+"/mission", tok, map[string]any{"state": "active"})
	e.expectStatus(400, "goal_required", code, m, "no goal")
	code, m = e.do("PUT", base+"/mission", tok, map[string]any{"state": "nap", "goal": "x"})
	e.expectStatus(400, "invalid_state", code, m, "bad state")

	// The server is not connected: the mission is saved and waits for it.
	code, m = e.do("PUT", base+"/mission", tok, map[string]any{"state": "active", "goal": "Grow traffic", "daily_cap": 20})
	e.expectStatus(200, "", code, m, "start")
	mm := m["mission"].(map[string]any)
	if mm["state"] != "active" || mm["goal"] != "Grow traffic" || mm["daily_cap"].(float64) != 20 || mm["thread_id"] != thread {
		t.Fatalf("started mission: %v", mm)
	}
	for _, k := range []string{"cycle", "cycles_today", "next_wake_at", "idle", "last_report", "needs", "updated_at"} {
		if _, ok := mm[k]; !ok {
			t.Fatalf("mission JSON lacks %q: %v", k, mm)
		}
	}
	if _, leaked := mm["UserID"]; leaked {
		t.Fatalf("mission leaks user id: %v", mm)
	}

	code, m = e.do("PUT", base+"/mission", tok, map[string]any{"state": "paused"})
	e.expectStatus(200, "", code, m, "pause")
	if mm := m["mission"].(map[string]any); mm["state"] != "paused" || mm["next_wake_at"].(float64) != 0 {
		t.Fatalf("paused: %v", mm)
	}
	code, m = e.do("GET", base+"/mission", tok, nil)
	e.expectStatus(200, "", code, m, "get")
	if mm := m["mission"].(map[string]any); mm["state"] != "paused" {
		t.Fatalf("get after pause: %v", mm)
	}

	// mission_updated reached the sync stream.
	found := false
	for _, ev := range e.events(tok) {
		if ev.Kind == wire.KindMissionUpdated {
			found = true
		}
	}
	if !found {
		t.Fatal("no mission_updated event")
	}

	// Settings.
	code, m = e.do("GET", base+"/settings", tok, nil)
	e.expectStatus(200, "", code, m, "settings default")
	if s := m["settings"].(map[string]any); s["bypass"] != false {
		t.Fatalf("default settings: %v", m)
	}
	code, m = e.do("PUT", base+"/settings", tok, map[string]any{})
	e.expectStatus(400, "invalid_settings", code, m, "settings empty")
	code, m = e.do("PUT", base+"/settings", tok, map[string]any{"bypass": true})
	e.expectStatus(200, "", code, m, "settings put")
	code, m = e.do("GET", base+"/settings", tok, nil)
	if s := m["settings"].(map[string]any); code != 200 || s["bypass"] != true {
		t.Fatalf("settings after put: %d %v", code, m)
	}

	// Another user sees nothing of it.
	for _, c := range []struct{ method, path string }{
		{"GET", base + "/mission"}, {"PUT", base + "/mission"}, {"GET", base + "/settings"}, {"PUT", base + "/settings"},
	} {
		var body any
		if c.method == "PUT" {
			body = map[string]any{"state": "active", "goal": "steal", "bypass": true}
			if c.path == base+"/settings" {
				body = map[string]any{"bypass": true}
			}
		}
		code, m := e.do(c.method, c.path, other, body)
		e.expectStatus(404, "not_found", code, m, "foreign "+c.method+" "+c.path)
	}
	code, _ = e.do("GET", base+"/mission", "", nil)
	if code != 401 {
		t.Fatalf("no token: %d", code)
	}
}
