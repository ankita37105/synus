package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/synus/hub/internal/wire"
)

// readyNode joins a node, connects it with the given CPU load and installs an
// acked model key ("gpt-<name>") on it.
func (e *e2e) readyNode(tok, name string, cpu float64) (*fakeNode, string) {
	e.t.Helper()
	node, join := e.joinNode(tok, name)
	node.mustRegister(join)
	ws, _, err := node.dial(node.token)
	if err != nil {
		e.t.Fatalf("dial link: %v", err)
	}
	node.attach(ws)
	node.send(wire.FrameHello, map[string]any{
		"node_id": node.id, "agent_version": "1.0.0",
		"resources": map[string]any{"cpu_pct": cpu, "mem_used_mb": 400, "mem_total_mb": 4096, "disk_used_gb": 10.0, "disk_total_gb": 80.0},
	})
	eventually(e.t, name+" online", func() bool { return nodeStatusOf(e, tok, node.id) == "online" })
	code, m := e.do("POST", "/api/secrets", tok, map[string]any{
		"kind": "model", "label": "key-" + name, "meta": map[string]any{"provider": "openai", "default_model": "gpt-" + name},
		"sealed": map[string]string{node.id: node.seal("sk-test-" + name)},
	})
	e.expectStatus(201, "", code, m, "create secret "+name)
	secID := m["secret"].(map[string]any)["id"].(string)
	node.ack(node.expect(wire.FramePushSecret), true, "")
	eventually(e.t, name+" key acked", func() bool {
		_, m := e.do("GET", "/api/secrets", tok, nil)
		for _, s := range m["secrets"].([]any) {
			for _, n := range s.(map[string]any)["nodes"].([]any) {
				if n == node.id && s.(map[string]any)["id"] == secID {
					return true
				}
			}
		}
		return false
	})
	return node, secID
}

// sendID writes a frame with a chosen id (to check ref_id echoing).
func (n *fakeNode) sendID(id, typ string, data any) {
	n.t.Helper()
	raw, _ := json.Marshal(data)
	b, _ := json.Marshal(wire.Frame{ID: id, Type: typ, Data: raw})
	if err := n.ws.Write(context.Background(), websocket.MessageText, b); err != nil {
		n.t.Fatalf("node send %s: %v", typ, err)
	}
}

func (n *fakeNode) quiet(d time.Duration, typ string) {
	n.t.Helper()
	deadline := time.After(d)
	for {
		select {
		case f, ok := <-n.frames:
			if !ok {
				return
			}
			if f.Type == typ {
				n.t.Fatalf("unexpected %s frame: %s", typ, f.Data)
			}
		case <-deadline:
			return
		}
	}
}

func (e *e2e) newThread(tok string, body map[string]any) string {
	e.t.Helper()
	code, m := e.do("POST", "/api/threads", tok, body)
	e.expectStatus(201, "", code, m, "create thread")
	return m["thread"].(map[string]any)["id"].(string)
}

func (e *e2e) newProject(tok string, body map[string]any) map[string]any {
	e.t.Helper()
	code, m := e.do("POST", "/api/projects", tok, body)
	e.expectStatus(201, "", code, m, "create project")
	return m["project"].(map[string]any)
}

func (e *e2e) say(tok, thread string, body map[string]any) map[string]any {
	e.t.Helper()
	code, m := e.do("POST", "/api/threads/"+thread+"/messages", tok, body)
	e.expectStatus(202, "", code, m, "post message")
	return m["task"].(map[string]any)
}

func TestE2E_ProjectsCRUD(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	nodeA, _ := e.readyNode(tokA, "alpha", 5)

	if code, m := e.do("GET", "/api/projects", "", nil); code != 401 {
		t.Fatalf("unauthenticated list: %d %v", code, m)
	}
	code, m := e.do("GET", "/api/projects", tokA, nil)
	e.expectStatus(200, "", code, m, "empty list")
	if l, ok := m["projects"].([]any); !ok || len(l) != 0 {
		t.Fatalf("empty list = %v", m)
	}

	// Create: Auto (null / omitted / "auto") and pinned.
	p1 := e.newProject(tokA, map[string]any{"name": "  My App!  "})
	if p1["name"] != "My App!" || p1["slug"] != "my-app" || p1["node_id"] != nil || p1["status"] != "active" || p1["id"] == "" ||
		p1["created_at"].(float64) == 0 || p1["updated_at"].(float64) == 0 {
		t.Fatalf("project = %v", p1)
	}
	p2 := e.newProject(tokA, map[string]any{"name": "my app", "node_id": nodeA.id})
	if p2["slug"] != "my-app-2" || p2["node_id"] != nodeA.id {
		t.Fatalf("second project = %v", p2)
	}
	if p := e.newProject(tokA, map[string]any{"name": "Auto", "node_id": "auto"}); p["node_id"] != nil {
		t.Fatalf("node_id auto = %v", p)
	}
	if p := e.newProject(tokA, map[string]any{"name": "Null", "node_id": nil}); p["node_id"] != nil {
		t.Fatalf("node_id null = %v", p)
	}
	if p := e.newProject(tokA, map[string]any{"name": "日本語"}); p["slug"] != "project" {
		t.Fatalf("non-ascii name slug = %v", p["slug"])
	}
	for name, want := range map[string]int{"": 400, "   ": 400, strings.Repeat("n", 81): 400, "ctl\x01char": 400} {
		code, m := e.do("POST", "/api/projects", tokA, map[string]any{"name": name})
		e.expectStatus(want, "invalid_name", code, m, "bad name")
	}
	code, m = e.do("POST", "/api/projects", tokA, map[string]any{"name": "x", "node_id": "no-such"})
	e.expectStatus(404, "node_not_found", code, m, "unknown node")
	code, m = e.do("POST", "/api/projects", tokA, map[string]any{"name": "x", "node_id": 5})
	e.expectStatus(400, "invalid_node_id", code, m, "numeric node id")
	code, m = e.do("POST", "/api/projects", tokA, map[string]any{"name": "x", "bogus": 1})
	e.expectStatus(400, "invalid_json", code, m, "unknown field")

	// Another user's server cannot be used, and another user's project is invisible.
	nodeB, _ := e.readyNode(tokB, "beta", 5)
	code, m = e.do("POST", "/api/projects", tokA, map[string]any{"name": "x", "node_id": nodeB.id})
	e.expectStatus(404, "node_not_found", code, m, "B's node")
	_, m = e.do("GET", "/api/projects", tokB, nil)
	if len(m["projects"].([]any)) != 0 {
		t.Fatalf("B sees A's projects: %v", m)
	}
	id1 := p1["id"].(string)
	code, m = e.do("PUT", "/api/projects/"+id1, tokB, map[string]any{"name": "mine now"})
	e.expectStatus(404, "project_not_found", code, m, "B updates A's project")
	code, m = e.do("DELETE", "/api/projects/"+id1, tokB, nil)
	e.expectStatus(404, "project_not_found", code, m, "B deletes A's project")
	code, m = e.do("POST", "/api/threads", tokB, map[string]any{"project_id": id1})
	e.expectStatus(404, "project_not_found", code, m, "B's thread in A's project")

	// Update.
	code, m = e.do("PUT", "/api/projects/"+id1, tokA, map[string]any{"name": "Renamed", "status": "archived"})
	e.expectStatus(200, "", code, m, "rename")
	if got := m["project"].(map[string]any); got["name"] != "Renamed" || got["status"] != "archived" || got["slug"] != "my-app" {
		t.Fatalf("updated = %v (slug must not change)", got)
	}
	for _, bad := range []map[string]any{{"status": "deleted"}, {"name": ""}, {"node_id": 7}} {
		code, m = e.do("PUT", "/api/projects/"+id1, tokA, bad)
		e.expectStatus(400, "", code, m, "bad update")
	}
	code, m = e.do("PUT", "/api/projects/"+id1, tokA, map[string]any{"node_id": "no-such"})
	e.expectStatus(404, "node_not_found", code, m, "pin unknown node")
	code, m = e.do("PUT", "/api/projects/nope", tokA, map[string]any{"name": "x"})
	e.expectStatus(404, "project_not_found", code, m, "unknown project")
	code, m = e.do("PUT", "/api/projects/"+id1, tokA, map[string]any{"node_id": nodeA.id})
	e.expectStatus(200, "", code, m, "pin")
	if m["project"].(map[string]any)["node_id"] != nodeA.id {
		t.Fatalf("pin = %v", m)
	}
	code, m = e.do("PUT", "/api/projects/"+id1, tokA, map[string]any{"node_id": nil})
	e.expectStatus(200, "", code, m, "unpin")
	if m["project"].(map[string]any)["node_id"] != nil {
		t.Fatalf("unpin = %v", m)
	}

	// Threads carry project_id; deleting the project keeps them as quick chats.
	code, m = e.do("POST", "/api/threads", tokA, map[string]any{"title": "in project", "project_id": id1})
	e.expectStatus(201, "", code, m, "thread in project")
	th := m["thread"].(map[string]any)
	if th["project_id"] != id1 {
		t.Fatalf("thread = %v", th)
	}
	quick := e.newThread(tokA, map[string]any{"title": "quick"})
	_, m = e.do("GET", "/api/threads", tokA, nil)
	byID := map[string]any{}
	for _, x := range m["threads"].([]any) {
		byID[x.(map[string]any)["id"].(string)] = x.(map[string]any)["project_id"]
	}
	if byID[th["id"].(string)] != id1 || byID[quick] != nil {
		t.Fatalf("threads = %v", byID)
	}
	code, _ = e.do("DELETE", "/api/projects/"+id1, tokA, nil)
	if code != 204 {
		t.Fatalf("delete = %d", code)
	}
	code, m = e.do("DELETE", "/api/projects/"+id1, tokA, nil)
	e.expectStatus(404, "project_not_found", code, m, "delete twice")
	_, m = e.do("GET", "/api/threads", tokA, nil)
	found := false
	for _, x := range m["threads"].([]any) {
		if x.(map[string]any)["id"] == th["id"] {
			found = true
			if x.(map[string]any)["project_id"] != nil {
				t.Fatalf("thread kept project_id: %v", x)
			}
		}
	}
	if !found {
		t.Fatal("deleting a project must keep its threads")
	}
	// Removing a server un-pins its projects (back to Auto).
	code, _ = e.do("DELETE", "/api/nodes/"+nodeA.id, tokA, nil)
	if code != 204 {
		t.Fatalf("delete node = %d", code)
	}
	_, m = e.do("GET", "/api/projects", tokA, nil)
	for _, x := range m["projects"].([]any) {
		if x.(map[string]any)["node_id"] != nil {
			t.Fatalf("project still pinned to a deleted server: %v", x)
		}
	}
}

func TestE2E_AutoServerSelection(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")

	// No server at all: 409 no_server_available with the human message.
	th := e.newThread(tokA, map[string]any{"title": "x"})
	code, m := e.do("POST", "/api/threads/"+th+"/messages", tokA, map[string]any{"content": "hi"})
	e.expectStatus(409, "no_server_available", code, m, "no servers")
	if msg := m["error"].(map[string]any)["message"]; msg != "Connect a server in Settings → Servers" {
		t.Fatalf("message = %q", msg)
	}
	if _, l := e.do("GET", "/api/tasks", tokA, nil); len(l["tasks"].([]any)) != 0 {
		t.Fatal("a rejected message must not leave a task behind")
	}

	busy, _ := e.readyNode(tokA, "busy", 70)
	idle, _ := e.readyNode(tokA, "idle", 5)
	pick := func(body map[string]any) (string, wire.RunData) {
		t.Helper()
		task := e.say(tokA, e.newThread(tokA, map[string]any{}), body)
		for _, n := range []*fakeNode{busy, idle} {
			if task["node_id"] == n.id {
				rf := n.expect(wire.FrameRun)
				n.ack(rf, true, "")
				return n.id, decodeData[wire.RunData](t, rf)
			}
		}
		t.Fatalf("task on unknown node: %v", task)
		return "", wire.RunData{}
	}
	// Omitted node_id and "auto" are the same: the lightest server. Each task still
	// in flight adds 30 points, so load spreads: idle 7+30 < busy 40, then idle 7+60 > 40,
	// then busy 40+30 > idle 67.
	for i, c := range []struct {
		body map[string]any
		want *fakeNode
	}{
		{map[string]any{"content": "one"}, idle},
		{map[string]any{"content": "two", "node_id": "auto"}, idle},
		{map[string]any{"content": "three"}, busy},
		{map[string]any{"content": "four"}, idle},
	} {
		if id, run := pick(c.body); id != c.want.id || run.Model.Model != "gpt-"+map[string]string{idle.id: "idle", busy.id: "busy"}[id] {
			t.Fatalf("pick %d went to %s (model %s)", i, id, run.Model.Model)
		}
	}
	// An explicit server wins whatever its load.
	if id, _ := pick(map[string]any{"content": "five", "node_id": busy.id}); id != busy.id {
		t.Fatalf("explicit pick = %s", id)
	}
	// A thread's own server is honoured for quick chats when node_id is omitted, but "auto" overrides it.
	pinned := e.newThread(tokA, map[string]any{"node_id": busy.id})
	task := e.say(tokA, pinned, map[string]any{"content": "five"})
	if task["node_id"] != busy.id {
		t.Fatalf("thread node ignored: %v", task)
	}
	busy.expect(wire.FrameRun)
}

func TestE2E_ProjectLockQueueAndPinning(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	n1, _ := e.readyNode(tokA, "n1", 40)
	n2, _ := e.readyNode(tokA, "n2", 5)
	proj := e.newProject(tokA, map[string]any{"name": "Shop"})
	pid := proj["id"].(string)
	th := e.newThread(tokA, map[string]any{"project_id": pid})

	// The first task picks the lightest server and pins the project to it.
	t1 := e.say(tokA, th, map[string]any{"content": "step one"})
	if t1["node_id"] != n2.id || t1["status"] != "running" || t1["project_id"] != pid {
		t.Fatalf("first task = %v", t1)
	}
	rf1 := n2.expect(wire.FrameRun)
	run1 := decodeData[wire.RunData](t, rf1)
	n2.ack(rf1, true, "")
	if run1.TaskID != t1["id"] || run1.Context == nil || run1.Context.Project == nil || run1.Context.Project.Slug != "shop" ||
		run1.Context.Project.ID != pid || len(run1.Context.Servers) != 2 {
		t.Fatalf("run 1 = %+v ctx=%+v", run1, run1.Context)
	}
	_, m := e.do("GET", "/api/projects", tokA, nil)
	if m["projects"].([]any)[0].(map[string]any)["node_id"] != n2.id {
		t.Fatalf("project not pinned: %v", m)
	}

	// Second message: queued behind the first, nothing sent yet - even to an explicit other server.
	t2 := e.say(tokA, th, map[string]any{"content": "step two"})
	if t2["status"] != "queued" || t2["node_id"] != n2.id {
		t.Fatalf("second task = %v", t2)
	}
	code, m := e.do("POST", "/api/threads/"+th+"/messages", tokA, map[string]any{"content": "elsewhere", "node_id": n1.id})
	e.expectStatus(409, "project_pinned", code, m, "other server for a pinned project")
	n2.quiet(250*time.Millisecond, wire.FrameRun)

	// The project cannot move while a task runs.
	code, m = e.do("PUT", "/api/projects/"+pid, tokA, map[string]any{"node_id": n1.id})
	e.expectStatus(409, "project_busy", code, m, "move while running")

	// Task list shows the running and the queued task.
	_, m = e.do("GET", "/api/tasks?status=queued", tokA, nil)
	if q := m["tasks"].([]any); len(q) != 1 || q[0].(map[string]any)["id"] != t2["id"] {
		t.Fatalf("queued = %v", m)
	}

	// Finishing the first starts the second, with its own history.
	n2.event(t1["id"].(string), "task_update", map[string]any{"status": "running"})
	n2.event(t1["id"].(string), "message", map[string]any{"id": "a1", "content": "did step one"})
	n2.event(t1["id"].(string), "task_update", map[string]any{"status": "done"})
	rf2 := n2.expect(wire.FrameRun)
	run2 := decodeData[wire.RunData](t, rf2)
	n2.ack(rf2, true, "")
	if run2.TaskID != t2["id"] {
		t.Fatalf("run 2 = %+v", run2)
	}
	var contents []string
	for _, mm := range run2.Messages {
		contents = append(contents, mm.Role+":"+mm.Content)
	}
	if strings.Join(contents, "|") != "user:step one|assistant:did step one|user:step two" {
		t.Fatalf("history = %v", contents)
	}
	_, m = e.do("GET", "/api/tasks?status=running", tokA, nil)
	if r := m["tasks"].([]any); len(r) != 1 || r[0].(map[string]any)["id"] != t2["id"] {
		t.Fatalf("running = %v", m)
	}

	// A queued task can be stopped without bothering the server; a failure of the
	// running one lets the next queued task start.
	t3 := e.say(tokA, th, map[string]any{"content": "step three"})
	t4 := e.say(tokA, th, map[string]any{"content": "step four"})
	code, m = e.do("POST", "/api/tasks/"+t3["id"].(string)+"/stop", tokA, nil)
	e.expectStatus(202, "", code, m, "stop queued")
	eventually(t, "t3 stopped", func() bool {
		_, m := e.do("GET", "/api/tasks?status=stopped", tokA, nil)
		l := m["tasks"].([]any)
		return len(l) == 1 && l[0].(map[string]any)["id"] == t3["id"]
	})
	n2.event(t2["id"].(string), "task_update", map[string]any{"status": "failed", "error": "boom"})
	rf4 := n2.expect(wire.FrameRun)
	if run4 := decodeData[wire.RunData](t, rf4); run4.TaskID != t4["id"] {
		t.Fatalf("after failure the next queued task (t4) must start, got %+v", run4)
	}
	n2.ack(rf4, true, "")
	code, m = e.do("POST", "/api/tasks/"+t3["id"].(string)+"/stop", tokA, nil)
	e.expectStatus(409, "task_finished", code, m, "stop twice")

	// Quick chats are not locked while the project is busy.
	quick := e.newThread(tokA, map[string]any{})
	qt := e.say(tokA, quick, map[string]any{"content": "quick one", "node_id": n2.id})
	if qt["project_id"] != nil {
		t.Fatalf("quick chat has a project: %v", qt)
	}
	n2.expect(wire.FrameRun)

	// When the last task finishes the project is idle and may move.
	n2.event(t4["id"].(string), "task_update", map[string]any{"status": "stopped"})
	eventually(t, "project idle", func() bool {
		code, _ := e.do("PUT", "/api/projects/"+pid, tokA, map[string]any{"node_id": n1.id})
		return code == 200
	})
	// Now the project lives on n1: new tasks go there.
	t5 := e.say(tokA, th, map[string]any{"content": "step five"})
	if t5["node_id"] != n1.id {
		t.Fatalf("after the move task is on %v, want n1", t5["node_id"])
	}
	n1.expect(wire.FrameRun)

	// Deleting a project stops tasks still waiting for it.
	t6 := e.say(tokA, th, map[string]any{"content": "step six"})
	code, _ = e.do("DELETE", "/api/projects/"+pid, tokA, nil)
	if code != 204 {
		t.Fatalf("delete project = %d", code)
	}
	eventually(t, "t6 stopped", func() bool {
		_, m := e.do("GET", "/api/tasks?status=stopped", tokA, nil)
		for _, x := range m["tasks"].([]any) {
			if x.(map[string]any)["id"] == t6["id"] {
				return true
			}
		}
		return false
	})
}

func TestE2E_ProjectOfflinePinnedServer(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	n1, _ := e.readyNode(tokA, "n1", 40)
	n2, _ := e.readyNode(tokA, "n2", 5)
	pid := e.newProject(tokA, map[string]any{"name": "P", "node_id": n1.id})["id"].(string)
	th := e.newThread(tokA, map[string]any{"project_id": pid})
	n1.cancel()
	n1.ws.CloseNow()
	eventually(t, "n1 offline", func() bool { return nodeStatusOf(e, tokA, n1.id) == "offline" })
	// The project stays on its server; it is never silently moved to n2.
	code, m := e.do("POST", "/api/threads/"+th+"/messages", tokA, map[string]any{"content": "hello", "node_id": "auto"})
	e.expectStatus(409, "no_server_ready", code, m, "pinned server offline")
	n2.quiet(150*time.Millisecond, wire.FrameRun)
	if _, l := e.do("GET", "/api/tasks", tokA, nil); len(l["tasks"].([]any)) != 0 {
		t.Fatal("a rejected message must not leave a task behind")
	}
}

func TestE2E_UnifiedMemoryInRunContext(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	n1, _ := e.readyNode(tokA, "n1", 5)
	n2, _ := e.readyNode(tokA, "n2", 50)
	uidA := userIDOf(t, e, tokA)

	// Work done on n1 in one chat: its message and its summary become memory.
	th1 := e.newThread(tokA, map[string]any{"title": "db"})
	t1 := e.say(tokA, th1, map[string]any{"content": "install pgbouncer in front of postgres", "node_id": n1.id})
	rf := n1.expect(wire.FrameRun)
	n1.ack(rf, true, "")
	n1.event(t1["id"].(string), "message", map[string]any{"id": "r1", "content": "pgbouncer installed on port 6432"})
	n1.event(t1["id"].(string), "task_summary", map[string]any{"summary": "Installed pgbouncer (port 6432) in front of postgres on n1."})
	n1.event(t1["id"].(string), "task_update", map[string]any{"status": "done"})
	eventually(t, "summary stored on the task", func() bool {
		_, m := e.do("GET", "/api/tasks?status=done", tokA, nil)
		l := m["tasks"].([]any)
		return len(l) == 1 && l[0].(map[string]any)["summary"] != nil
	})
	eventually(t, "memory indexed", func() bool {
		hits, _ := e.st.HybridSearch(context.Background(), uidA, "pgbouncer", nil, 10)
		return len(hits) >= 3
	})

	// A different chat on a DIFFERENT server sees that memory in its run context.
	th2 := e.newThread(tokA, map[string]any{"title": "later"})
	e.say(tokA, th2, map[string]any{"content": "what port does pgbouncer listen on?", "node_id": n2.id})
	run := decodeData[wire.RunData](t, n2.expect(wire.FrameRun))
	if run.Context == nil || len(run.Context.Servers) != 2 {
		t.Fatalf("context = %+v", run.Context)
	}
	var sources []string
	total := 0
	for _, mm := range run.Context.Memory {
		sources = append(sources, mm.Source)
		total += len(mm.Text)
	}
	if len(run.Context.Memory) < 2 || !strings.Contains(strings.Join(sources, ","), "task_summary") || !strings.Contains(strings.Join(sources, ","), "message") || total > 6000 {
		t.Fatalf("memory = %+v", run.Context.Memory)
	}
	if run.Context.Project != nil {
		t.Fatalf("quick chat context has a project: %+v", run.Context.Project)
	}
	// The question itself is in the messages, not duplicated as memory.
	for _, mm := range run.Context.Memory {
		if strings.Contains(mm.Text, "what port does") {
			t.Fatalf("the run's own message came back as memory: %q", mm.Text)
		}
	}

	// B never sees A's memory.
	nb, _ := e.readyNode(tokB, "nb", 5)
	e.say(tokB, e.newThread(tokB, map[string]any{}), map[string]any{"content": "what port does pgbouncer listen on?"})
	rb := decodeData[wire.RunData](t, nb.expect(wire.FrameRun))
	if len(rb.Context.Memory) != 0 || len(rb.Context.Servers) != 1 {
		t.Fatalf("B's context = %+v", rb.Context)
	}
}

func TestE2E_Delegation(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tokA := e.user("a@example.com")
	tokB := e.user("b@example.com")
	na, _ := e.readyNode(tokA, "na", 90)
	nb, _ := e.readyNode(tokA, "nb", 5)
	other, _ := e.readyNode(tokB, "other", 1)

	th := e.newThread(tokA, map[string]any{"title": "parent"})
	parent := e.say(tokA, th, map[string]any{"content": "research prices", "node_id": na.id})
	parentID := parent["id"].(string)
	rf := na.expect(wire.FrameRun)
	na.ack(rf, true, "")
	na.event(parentID, "task_update", map[string]any{"status": "running"})

	// Auto delegation: the hub answers with delegate_ack (echoing the frame id)
	// and the least loaded server gets the child run.
	na.sendID("del-1", wire.FrameDelegate, map[string]any{"task_id": parentID, "goal": "scrape the price list", "target": "auto"})
	ack := decodeData[wire.DelegateAckData](t, na.expect(wire.FrameDelegateAck))
	if !ack.OK || ack.RefID != "del-1" || ack.TaskID != parentID || ack.NodeID != nb.id || ack.ChildTaskID == "" {
		t.Fatalf("delegate_ack = %+v", ack)
	}
	crf := nb.expect(wire.FrameRun)
	crun := decodeData[wire.RunData](t, crf)
	nb.ack(crf, true, "")
	if crun.TaskID != ack.ChildTaskID || len(crun.Messages) != 1 || crun.Messages[0].Content != "scrape the price list" ||
		crun.Model.Model != "gpt-nb" || crun.Context == nil {
		t.Fatalf("child run = %+v", crun)
	}
	_, m := e.do("GET", "/api/tasks", tokA, nil)
	var child map[string]any
	for _, x := range m["tasks"].([]any) {
		if x.(map[string]any)["id"] == ack.ChildTaskID {
			child = x.(map[string]any)
		}
	}
	if child == nil || child["parent_task_id"] != parentID || child["thread_id"] != th || child["node_id"] != nb.id {
		t.Fatalf("child task in list = %v", child)
	}

	// Child output goes through events but does not pollute the parent's history.
	nb.event(ack.ChildTaskID, "task_update", map[string]any{"status": "running"})
	nb.event(ack.ChildTaskID, "delta", map[string]any{"message_id": "c1", "text": "scraping"})
	nb.event(ack.ChildTaskID, "message", map[string]any{"id": "child-msg", "content": "child chatter"})
	nb.event(ack.ChildTaskID, "task_summary", map[string]any{"summary": "Scraped 40 prices into prices.csv"})
	nb.event(ack.ChildTaskID, "task_update", map[string]any{"status": "done"})
	res := decodeData[wire.DelegateResultData](t, na.expect(wire.FrameDelegateResult))
	if res.TaskID != parentID || res.ChildTaskID != ack.ChildTaskID || res.Status != "done" || res.Summary != "Scraped 40 prices into prices.csv" {
		t.Fatalf("delegate_result = %+v", res)
	}
	_, msgs := e.do("GET", "/api/threads/"+th+"/messages", tokA, nil)
	for _, mm := range msgs["messages"].([]any) {
		if strings.Contains(mm.(map[string]any)["content"].(string), "child chatter") {
			t.Fatal("a child's message leaked into the parent's thread")
		}
	}
	nb.quiet(100*time.Millisecond, wire.FrameDelegateResult)

	// Explicit target and refusals come back as plain acks with the same ref_id.
	refuse := func(id string, d map[string]any, code string) {
		t.Helper()
		na.sendID(id, wire.FrameDelegate, d)
		r := decodeData[wire.DelegateRefusal](t, na.expect(wire.FrameAck))
		if r.RefID != id || r.OK || r.Error == "" || r.Code != code {
			t.Fatalf("refusal for %s = %+v, want code %s", id, r, code)
		}
	}
	refuse("del-2", map[string]any{"task_id": parentID, "goal": "  "}, "invalid_goal")
	refuse("del-3", map[string]any{"task_id": parentID, "goal": "x", "target": "no-such-node"}, "node_not_found")
	refuse("del-4", map[string]any{"task_id": parentID, "goal": "x", "target": other.id}, "node_not_found") // another user's server
	refuse("del-5", map[string]any{"task_id": "no-such-task", "goal": "x"}, "task_not_found")
	refuse("del-6", map[string]any{"task_id": parentID, "goal": "x", "project_slug": "ghost"}, "project_not_found")

	// Tenant isolation: another user's node cannot delegate A's task, A's node cannot
	// delegate a task that runs on a different server, and nothing ran anywhere.
	other.sendID("evil-1", wire.FrameDelegate, map[string]any{"task_id": parentID, "goal": "steal"})
	if r := decodeData[wire.DelegateRefusal](t, other.expect(wire.FrameAck)); r.RefID != "evil-1" || r.OK || r.Code != "task_not_found" {
		t.Fatalf("cross-tenant delegate = %+v", r)
	}
	nb.sendID("evil-2", wire.FrameDelegate, map[string]any{"task_id": parentID, "goal": "wrong node"})
	if r := decodeData[wire.DelegateRefusal](t, nb.expect(wire.FrameAck)); r.Code != "task_not_found" {
		t.Fatalf("wrong-node delegate = %+v", r)
	}
	other.quiet(100*time.Millisecond, wire.FrameRun)
	nb.quiet(100*time.Millisecond, wire.FrameRun)
	// Events for a task a node does not own are dropped (pre-existing rule): a summary cannot be planted.
	other.event(parentID, "task_summary", map[string]any{"summary": "planted"})
	time.Sleep(100 * time.Millisecond)
	_, m = e.do("GET", "/api/tasks?status=running", tokA, nil)
	for _, x := range m["tasks"].([]any) {
		if x.(map[string]any)["summary"] != nil {
			t.Fatalf("a foreign node planted a summary: %v", x)
		}
	}

	// A project delegation: pinned elsewhere is a conflict, on the right server it runs there.
	proj := e.newProject(tokA, map[string]any{"name": "Pinned", "node_id": nb.id})
	refuse("del-7", map[string]any{"task_id": parentID, "goal": "x", "project_slug": proj["slug"], "target": na.id}, "project_conflict")
	na.sendID("del-8", wire.FrameDelegate, map[string]any{"task_id": parentID, "goal": "build in project", "project_slug": proj["slug"]})
	ack2 := decodeData[wire.DelegateAckData](t, na.expect(wire.FrameDelegateAck))
	if !ack2.OK || ack2.NodeID != nb.id {
		t.Fatalf("project delegate_ack = %+v", ack2)
	}
	prun := decodeData[wire.RunData](t, nb.expect(wire.FrameRun))
	if prun.Context == nil || prun.Context.Project == nil || prun.Context.Project.Slug != proj["slug"] {
		t.Fatalf("project child run = %+v", prun)
	}
	refuse("del-9", map[string]any{"task_id": parentID, "goal": "again", "project_slug": proj["slug"]}, "project_busy")

	// Stopping the parent (the node confirms, then reports) stops its running children.
	stopped := na.answer(wire.FrameStop, true, "")
	code, mm := e.do("POST", "/api/tasks/"+parentID+"/stop", tokA, nil)
	e.expectStatus(202, "", code, mm, "stop parent")
	<-stopped
	na.event(parentID, "task_update", map[string]any{"status": "stopped"})
	if sf := decodeData[wire.StopData](t, nb.expect(wire.FrameStop)); sf.TaskID != ack2.ChildTaskID {
		t.Fatalf("stop frame for %s, want the project child %s", sf.TaskID, ack2.ChildTaskID)
	}
}
