package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// agentRig is one user with one connected server that has (or lacks) the
// agents capability, plus a running task on it.
type agentRig struct {
	e      *e2e
	tok    string
	node   *fakeNode
	thread string
	task   string
}

func newAgentRig(t *testing.T, caps []string) *agentRig {
	t.Helper()
	e := newE2E(t, e2eOpts{})
	tok := e.user("agents@example.com")
	node, join := e.joinNode(tok, "vps")
	node.mustRegister(join)
	ws, _, err := node.dial(node.token)
	if err != nil {
		t.Fatal(err)
	}
	node.attach(ws)
	node.send(wire.FrameHello, map[string]any{
		"node_id": node.id, "agent_version": "1.0.0", "protocol": 2, "caps": caps,
		"resources": map[string]any{"cpu_pct": 1.0, "mem_used_mb": 1, "mem_total_mb": 2, "disk_used_gb": 1.0, "disk_total_gb": 2.0},
	})
	uid := userIDOf(t, e, tok)
	eventually(t, "node online with caps", func() bool {
		n, err := e.st.GetNode(context.Background(), uid, node.id)
		return err == nil && n.Status == contracts.NodeStatusOnline && (len(caps) == 0 || wire.HasCap(n.Caps, caps[0]))
	})
	code, m := e.do("POST", "/api/threads", tok, map[string]any{"title": "seo", "node_id": node.id})
	e.expectStatus(201, "", code, m, "thread")
	thread := m["thread"].(map[string]any)["id"].(string)
	tk, err := e.st.CreateTask(context.Background(), contracts.Task{
		UserID: uid, ThreadID: thread, NodeID: node.id, Status: contracts.TaskRunning, Title: "Do the SEO for abc.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	return &agentRig{e: e, tok: tok, node: node, thread: thread, task: tk.ID}
}

// answerAgent acks the next agent_control frame with extra ack fields.
func (g *agentRig) answerAgent(ok bool, extra map[string]any) <-chan wire.AgentControlData {
	ch := make(chan wire.AgentControlData, 1)
	n := g.node
	go func() {
		deadline := time.After(6 * time.Second)
		for {
			select {
			case f, open := <-n.frames:
				if !open {
					return
				}
				if f.Type != wire.FrameAgentControl {
					continue
				}
				d := map[string]any{"ref_id": f.ID, "ok": ok}
				for k, v := range extra {
					d[k] = v
				}
				raw, _ := json.Marshal(d)
				b, _ := json.Marshal(wire.Frame{ID: randomHex(8), Type: wire.FrameAck, Data: raw})
				_ = n.ws.Write(context.Background(), 1, b)
				var cd wire.AgentControlData
				_ = json.Unmarshal(f.Data, &cd)
				ch <- cd
				return
			case <-deadline:
				return
			}
		}
	}()
	return ch
}

func recv(t *testing.T, ch <-chan wire.AgentControlData) wire.AgentControlData {
	t.Helper()
	select {
	case d := <-ch:
		return d
	case <-time.After(7 * time.Second):
		t.Fatal("node never got agent_control")
	}
	return wire.AgentControlData{}
}

func (g *agentRig) path(p string) string { return "/api/tasks/" + g.task + "/agents" + p }

func TestAgentsListRefillsFromNodeAndEvents(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e
	// Empty book on a live task: the hub asks the node once and keeps the answer.
	ch := g.answerAgent(true, map[string]any{"agents": []any{
		map[string]any{"id": "sa1", "task_id": "other", "name": "Agent 1", "goal": "crawl", "status": "running", "can": []string{"pause", "stop"}},
	}, "all_paused": true})
	code, m := e.do("GET", g.path(""), g.tok, nil)
	e.expectStatus(200, "", code, m, "list")
	if d := recv(t, ch); d.Action != wire.AgentActList || d.TaskID != g.task {
		t.Fatalf("list frame = %+v", d)
	}
	ags := m["agents"].([]any)
	if len(ags) != 1 || m["supported"] != true || m["all_paused"] != true {
		t.Fatalf("list = %v", m)
	}
	if a := ags[0].(map[string]any); a["task_id"] != g.task || a["id"] != "sa1" {
		t.Fatalf("agent = %v", a)
	}
	// Events from the node update the book and are relayed to the sync log.
	g.node.event(g.task, wire.KindAgentSpawned, map[string]any{"agent": map[string]any{"id": "sa2", "name": "Agent 2", "goal": "keywords", "status": "queued", "steps": []any{}, "output": "", "can": []string{}}})
	g.node.event(g.task, wire.KindAgentUpdated, map[string]any{"agent_id": "sa2", "patch": map[string]any{"status": "waiting", "pending_approval": "ap-7"}})
	g.node.event(g.task, wire.KindAgentFinished, map[string]any{"agent_id": "sa1", "status": "done", "summary": "ok", "ended_at": 5, "tokens_in": 1, "tokens_out": 2, "files": []any{}})
	eventually(t, "agent events relayed", func() bool {
		n := 0
		for _, ev := range e.events(g.tok) {
			if strings.HasPrefix(ev.Kind, "agent_") && ev.Payload["task_id"] == g.task {
				n++
			}
		}
		return n == 3
	})
	code, m = e.do("GET", g.path(""), g.tok, nil)
	e.expectStatus(200, "", code, m, "list again")
	ags = m["agents"].([]any)
	if len(ags) != 2 {
		t.Fatalf("agents = %v", ags)
	}
	a1, a2 := ags[0].(map[string]any), ags[1].(map[string]any)
	if a1["status"] != "done" || a2["status"] != "waiting" || a2["pending_approval"] != "ap-7" {
		t.Fatalf("agents = %v / %v", a1, a2)
	}
	// Another user cannot see the task.
	other := e.user("other@example.com")
	code, m = e.do("GET", g.path(""), other, nil)
	e.expectStatus(404, "task_not_found", code, m, "foreign list")
	code, m = e.do("POST", g.path("/sa2/stop"), other, map[string]any{})
	e.expectStatus(404, "task_not_found", code, m, "foreign stop")

	// A finished task shows its open agents as stopped with no controls, and refuses controls.
	stopped := contracts.TaskStopped
	if _, err := e.st.UpdateTask(context.Background(), userIDOf(t, e, g.tok), g.task, contracts.TaskPatch{Status: &stopped}); err != nil {
		t.Fatal(err)
	}
	code, m = e.do("GET", g.path(""), g.tok, nil)
	e.expectStatus(200, "", code, m, "list finished")
	a2 = m["agents"].([]any)[1].(map[string]any)
	if a2["status"] != "stopped" || len(a2["can"].([]any)) != 0 || m["all_paused"] != false {
		t.Fatalf("finished list = %v", m)
	}
	code, m = e.do("POST", g.path(""), g.tok, map[string]any{"goal": "more"})
	e.expectStatus(409, "task_finished", code, m, "spawn on finished")
}

func TestAgentsControlsForwarded(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e

	// spawn
	ch := g.answerAgent(true, map[string]any{"agent": map[string]any{"id": "sa9", "name": "Schema", "goal": "schema markup", "status": "queued", "user_spawned": true}})
	code, m := e.do("POST", g.path(""), g.tok, map[string]any{"goal": "  schema markup ", "name": "Schema", "role": "leaf", "model": "openai/gpt-5.1", "context": "site abc.com"})
	e.expectStatus(202, "", code, m, "spawn")
	d := recv(t, ch)
	if d.Action != wire.AgentActSpawn || d.Goal != "schema markup" || d.Name != "Schema" || d.Role != "leaf" || d.Model != "openai/gpt-5.1" || d.Context != "site abc.com" || d.TaskID != g.task {
		t.Fatalf("spawn frame %+v", d)
	}
	if a := m["agent"].(map[string]any); a["id"] != "sa9" || a["task_id"] != g.task {
		t.Fatalf("spawn reply %v", m)
	}
	if l, ok := e.link.Agents(g.task); !ok || len(l) != 1 {
		t.Fatalf("spawned agent not in book: %v", l)
	}

	// message
	ch = g.answerAgent(true, map[string]any{"status": "queued"})
	code, m = e.do("POST", g.path("/sa9/message"), g.tok, map[string]any{"text": "focus on product pages"})
	e.expectStatus(202, "", code, m, "message")
	if d := recv(t, ch); d.Action != wire.AgentActMessage || d.AgentID != "sa9" || d.Text != "focus on product pages" {
		t.Fatalf("message frame %+v", d)
	}
	if m["status"] != "queued" {
		t.Fatalf("message reply %v", m)
	}

	// pause / resume / stop with and without a body
	for _, act := range []string{"pause", "resume", "stop"} {
		ch = g.answerAgent(true, nil)
		code, m = e.do("POST", g.path("/sa9/"+act), g.tok, nil)
		e.expectStatus(202, "", code, m, act)
		if d := recv(t, ch); d.Action != act || d.AgentID != "sa9" {
			t.Fatalf("%s frame %+v", act, d)
		}
	}

	// retry with an edited goal
	ch = g.answerAgent(true, map[string]any{"agent": map[string]any{"id": "sa10", "goal": "schema v2", "status": "queued", "retry_of": "sa9", "attempt": 2}})
	code, m = e.do("POST", g.path("/sa9/retry"), g.tok, map[string]any{"goal": "schema v2", "model": "deepseek-chat"})
	e.expectStatus(202, "", code, m, "retry")
	if d := recv(t, ch); d.Action != wire.AgentActRetry || d.AgentID != "sa9" || d.Goal != "schema v2" || d.Model != "deepseek-chat" {
		t.Fatalf("retry frame %+v", d)
	}
	if m["agent"].(map[string]any)["id"] != "sa10" {
		t.Fatalf("retry reply %v", m)
	}

	// pause-all / resume-all / stop-all
	for _, c := range []struct{ path, action string }{{"/pause-all", wire.AgentActPauseAll}, {"/resume-all", wire.AgentActResumeAll}, {"/stop-all", wire.AgentActStopAll}} {
		ch = g.answerAgent(true, nil)
		code, m = e.do("POST", g.path(c.path), g.tok, map[string]any{})
		e.expectStatus(202, "", code, m, c.path)
		if d := recv(t, ch); d.Action != c.action || d.AgentID != "" {
			t.Fatalf("%s frame %+v", c.path, d)
		}
		if c.action == wire.AgentActPauseAll && !e.link.AgentsPaused(g.task) {
			t.Fatal("pause-all not recorded")
		}
	}
	if e.link.AgentsPaused(g.task) {
		t.Fatal("resume-all not recorded")
	}

	// ack codes map to the contract errors
	for _, c := range []struct {
		code   string
		status int
		want   string
	}{
		{wire.CodeAgentNotFound, 404, wire.CodeAgentNotFound},
		{wire.CodeAgentFinished, 409, wire.CodeAgentFinished},
		{wire.CodeAgentRunning, 409, wire.CodeAgentRunning},
		{wire.CodeLimit, 409, wire.CodeLimit},
		{wire.CodeNotSupported, 409, wire.CodeNotSupported},
		{wire.CodeNotRunning, 409, "task_finished"},
		{"", 502, "node_error"},
	} {
		ch = g.answerAgent(false, map[string]any{"code": c.code, "error": strings.Repeat("x", 300)})
		code, m = e.do("POST", g.path("/sa9/pause"), g.tok, map[string]any{})
		recv(t, ch)
		e.expectStatus(c.status, c.want, code, m, "ack code "+c.code)
		if msg := m["error"].(map[string]any)["message"].(string); len(msg) > 200 {
			t.Fatalf("error message not clipped: %d", len(msg))
		}
	}
}

func TestAgentsValidation(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e
	long := func(n int) string { return strings.Repeat("a", n) }
	cases := []struct {
		path string
		body any
		want string
	}{
		{"", map[string]any{"goal": "  "}, "invalid_goal"},
		{"", map[string]any{"goal": long(8001)}, "invalid_goal"},
		{"", map[string]any{"goal": "g", "name": long(61)}, "invalid_name"},
		{"", map[string]any{"goal": "g", "role": long(41)}, "invalid_role"},
		{"", map[string]any{"goal": "g", "model": "bad model"}, "invalid_model"},
		{"", map[string]any{"goal": "g", "context": long(8001)}, "invalid_context"},
		{"", map[string]any{"goal": "g", "extra": 1}, "invalid_json"},
		{"/sa1/message", map[string]any{"text": ""}, "invalid_text"},
		{"/sa1/message", map[string]any{"text": long(16385)}, "invalid_text"},
		{"/bad%20id/pause", map[string]any{}, "invalid_agent_id"},
		{"/" + long(129) + "/stop", map[string]any{}, "invalid_agent_id"},
		{"/sa1/retry", map[string]any{"goal": long(8001)}, "invalid_goal"},
	}
	for _, c := range cases {
		code, m := e.do("POST", g.path(c.path), g.tok, c.body)
		e.expectStatus(400, c.want, code, m, fmt.Sprintf("validate %s %v", c.path, c.want))
	}
	code, m := e.do("POST", "/api/tasks/nope/agents/sa1/stop", g.tok, map[string]any{})
	e.expectStatus(404, "task_not_found", code, m, "unknown task")

	// rate limit: 30 control calls per task per minute
	for i := 0; i < agentControlsPerMin; i++ {
		ch := g.answerAgent(true, nil)
		code, m = e.do("POST", g.path("/sa1/pause"), g.tok, map[string]any{})
		e.expectStatus(202, "", code, m, "within limit")
		recv(t, ch)
	}
	code, m = e.do("POST", g.path("/sa1/pause"), g.tok, map[string]any{})
	e.expectStatus(429, "rate_limited", code, m, "over limit")
}

func TestAgentsUnsupportedAndOffline(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapSteer}) // an older link without the agents capability
	e := g.e
	code, m := e.do("GET", g.path(""), g.tok, nil)
	e.expectStatus(200, "", code, m, "list old link")
	if m["supported"] != false || len(m["agents"].([]any)) != 0 {
		t.Fatalf("old link list = %v", m)
	}
	code, m = e.do("POST", g.path("/pause-all"), g.tok, map[string]any{})
	e.expectStatus(409, wire.CodeNotSupported, code, m, "old link control")

	// cloud task
	uid := userIDOf(t, e, g.tok)
	ct, err := e.st.CreateTask(context.Background(), contracts.Task{UserID: uid, ThreadID: g.thread, NodeID: cloudagent.NodeID, Status: contracts.TaskRunning, Title: "cloud"})
	if err != nil {
		t.Fatal(err)
	}
	code, m = e.do("GET", "/api/tasks/"+ct.ID+"/agents", g.tok, nil)
	e.expectStatus(200, "", code, m, "cloud list")
	if m["supported"] != false || m["all_paused"] != false || len(m["agents"].([]any)) != 0 {
		t.Fatalf("cloud list = %v", m)
	}
	code, m = e.do("POST", "/api/tasks/"+ct.ID+"/agents", g.tok, map[string]any{"goal": "x"})
	e.expectStatus(409, wire.CodeNotSupported, code, m, "cloud spawn")

	// offline server with the capability
	g2 := newAgentRig(t, []string{wire.CapAgents})
	g2.node.ws.CloseNow()
	eventually(t, "offline", func() bool { return !g2.e.link.IsOnline(g2.node.id) })
	code, m = g2.e.do("POST", g2.path("/sa1/stop"), g2.tok, map[string]any{})
	g2.e.expectStatus(503, "node_offline", code, m, "offline stop")
	code, m = g2.e.do("GET", g2.path(""), g2.tok, nil)
	g2.e.expectStatus(200, "", code, m, "offline list")
	if m["supported"] != true || len(m["agents"].([]any)) != 0 {
		t.Fatalf("offline list = %v", m)
	}
}
