package httpapi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

func TestFleetViewServersTasksAndAgents(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e
	ctx := context.Background()
	uid := userIDOf(t, e, g.tok)
	proj, err := e.st.CreateProject(ctx, contracts.Project{UserID: uid, Name: "Fleet project", Slug: "fleet-project", NodeID: g.node.id})
	if err != nil {
		t.Fatal(err)
	}
	mkIn := func(title, status, projectID string) contracts.Task {
		tk, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: g.thread, NodeID: g.node.id, Status: status, Title: title, ProjectID: projectID})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	mk := func(title, status string) contracts.Task { return mkIn(title, status, "") }
	finish := func(tk contracts.Task, status string, at time.Time) {
		if _, err := e.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &status, FinishedAt: &at}); err != nil {
			t.Fatal(err)
		}
	}
	waiting := mk("Needs an answer", contracts.TaskWaiting)
	queued := mkIn("Waiting for a slot", contracts.TaskQueued, proj.ID)
	recent, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: g.thread, NodeID: g.node.id,
		Status: contracts.TaskRunning, Title: "Finished just now", StartedAt: time.Now().Add(-20 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	recentAt := time.Now().Add(-10 * time.Minute)
	finish(recent, contracts.TaskDone, recentAt)
	old := mk("Finished long ago", contracts.TaskRunning)
	finish(old, contracts.TaskFailed, time.Now().Add(-3*time.Hour))

	// Another user's task never shows.
	other := e.user("other-fleet@example.com")
	otherID := userIDOf(t, e, other)
	if _, err := e.st.CreateTask(ctx, contracts.Task{UserID: otherID, Status: contracts.TaskRunning, Title: "not yours"}); err != nil {
		t.Fatal(err)
	}

	// Running task: 3 helpers, one waiting for the user, one done.
	e.link.FillAgents(g.task, []json.RawMessage{
		json.RawMessage(`{"id":"sa1","status":"running"}`),
		json.RawMessage(`{"id":"sa2","status":"waiting"}`),
		json.RawMessage(`{"id":"sa3","status":"done"}`),
	})
	// Finished task: its helpers count in total but not as running.
	e.link.FillAgents(recent.ID, []json.RawMessage{json.RawMessage(`{"id":"sb1","status":"running"}`)})

	code, m := e.do("GET", "/api/fleet", g.tok, nil)
	e.expectStatus(200, "", code, m, "fleet")

	servers := m["servers"].([]any)
	if len(servers) != 1 {
		t.Fatalf("servers = %v", servers)
	}
	sv := servers[0].(map[string]any)
	if sv["id"] != g.node.id || sv["name"] != "vps" || sv["status"] != contracts.NodeStatusOnline {
		t.Fatalf("server = %v", sv)
	}
	if _, ok := sv["capacity"]; !ok {
		t.Fatalf("server has no capacity key: %v", sv)
	}

	byID := map[string]map[string]any{}
	for _, x := range m["tasks"].([]any) {
		tk := x.(map[string]any)
		byID[tk["id"].(string)] = tk
	}
	if len(byID) != 4 {
		t.Fatalf("tasks = %v", m["tasks"])
	}
	if _, ok := byID[old.ID]; ok {
		t.Fatal("a task finished 3 h ago is listed")
	}
	run := byID[g.task]
	if run == nil || run["agents_total"] != 3.0 || run["agents_running"] != 2.0 || run["needs_you"] != true ||
		run["thread_id"] != g.thread || run["node_id"] != g.node.id || run["status"] != contracts.TaskRunning {
		t.Fatalf("running task = %v", run)
	}
	if w := byID[waiting.ID]; w == nil || w["needs_you"] != true || w["agents_total"] != 0.0 {
		t.Fatalf("waiting task = %v", w)
	}
	if q := byID[queued.ID]; q == nil || q["needs_you"] != false || q["status"] != contracts.TaskQueued ||
		q["project_id"] != proj.ID || q["project_name"] != "Fleet project" ||
		q["updated_at"] != float64(queued.StartedAt.UnixMilli()) {
		t.Fatalf("queued task = %v", q)
	}
	// A quick chat (no project): project_id is "" and project_name is absent.
	if w := byID[waiting.ID]; w["project_id"] != "" {
		t.Fatalf("waiting task project_id = %v", w["project_id"])
	} else if _, ok := w["project_name"]; ok {
		t.Fatalf("waiting task has project_name: %v", w)
	}
	if d := byID[recent.ID]; d == nil || d["agents_total"] != 1.0 || d["agents_running"] != 0.0 || d["needs_you"] != false {
		t.Fatalf("done task = %v", d)
	} else if got, want := int64(d["updated_at"].(float64)), recentAt.UnixMilli(); got/1000 != want/1000 {
		t.Fatalf("done task updated_at = %d, want ~%d (finished_at)", got, want)
	}

	// The other user sees no servers and none of these tasks.
	code, m = e.do("GET", "/api/fleet", other, nil)
	e.expectStatus(200, "", code, m, "fleet other")
	if len(m["servers"].([]any)) != 0 || len(m["tasks"].([]any)) != 1 {
		t.Fatalf("other user's fleet = %v", m)
	}

	// No session: 401.
	if code, _ := e.do("GET", "/api/fleet", "", nil); code != 401 {
		t.Fatalf("unauthenticated fleet = %d", code)
	}
}
