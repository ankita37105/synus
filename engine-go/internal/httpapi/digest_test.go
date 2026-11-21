package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/synus/hub/internal/cloudagent"
	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/wire"
)

// TestFollowupFinishedHelper: messaging a helper of a finished task starts a
// new run on the same chat with the helper's goal/summary/files, and the
// helper's own log gets the user's line.
func TestFollowupFinishedHelper(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e
	ctx := context.Background()
	uid := userIDOf(t, e, g.tok)
	if _, err := e.st.CreateSecret(ctx, contracts.Secret{ID: "sec-fu", UserID: uid, Kind: "model", Label: "k", Meta: []byte(`{"default_model":"m"}`)}, map[string]string{g.node.id: "sealed"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.AckSecret(ctx, uid, g.node.id, "sec-fu", true, ""); err != nil {
		t.Fatal(err)
	}
	g.node.event(g.task, wire.KindAgentSpawned, map[string]any{"agent": map[string]any{"id": "sa2", "name": "Agent 2", "goal": "find keywords", "status": "running", "steps": []any{}, "output": "", "can": []string{}}})
	g.node.event(g.task, wire.KindAgentFinished, map[string]any{"agent_id": "sa2", "status": "done", "summary": "40 keywords", "files": []any{map[string]any{"path": "kw.csv", "action": "written"}}})
	eventually(t, "agent in book", func() bool {
		list, _ := e.link.Agents(g.task)
		return len(list) == 1
	})
	g.node.event(g.task, wire.KindTaskUpdate, map[string]any{"status": "done"})
	eventually(t, "task done", func() bool {
		tk, err := e.st.GetTask(ctx, uid, g.task)
		return err == nil && tk.Status == contracts.TaskDone
	})

	// Bad input and foreign callers.
	code, m := e.do("POST", g.path("/sa2/followup"), g.tok, map[string]any{"text": "  "})
	e.expectStatus(400, "invalid_text", code, m, "empty text")
	code, m = e.do("POST", g.path("/bad id!/followup"), g.tok, map[string]any{"text": "x"})
	if code != 400 && code != 404 {
		t.Fatalf("bad agent id: %d %v", code, m)
	}
	other := e.user("intruder@example.com")
	code, m = e.do("POST", g.path("/sa2/followup"), other, map[string]any{"text": "hi"})
	e.expectStatus(404, "task_not_found", code, m, "other user")

	runs := g.node.answer(wire.FrameRun, true, "")
	code, m = e.do("POST", g.path("/sa2/followup"), g.tok, map[string]any{"text": "Also check mobile"})
	e.expectStatus(202, "", code, m, "followup")
	newID, _ := m["task_id"].(string)
	if newID == "" || newID == g.task {
		t.Fatalf("followup reply = %v", m)
	}
	var f wire.Frame
	select {
	case f = <-runs:
	case <-time.After(7 * time.Second):
		t.Fatal("no run frame for the follow-up")
	}
	run := decodeData[wire.RunData](t, f)
	if run.TaskID != newID || run.ThreadID != g.thread || run.FollowUp == nil {
		t.Fatalf("run = %+v", run)
	}
	if fu := run.FollowUp; fu.AgentID != "sa2" || fu.Name != "Agent 2" || fu.Goal != "find keywords" || fu.Summary != "40 keywords" || len(fu.Files) != 1 || fu.Files[0] != "kw.csv" {
		t.Fatalf("followup block = %+v", fu)
	}
	if last := run.Messages[len(run.Messages)-1]; last.Role != "user" || last.Content != "Also check mobile" {
		t.Fatalf("last run message = %+v", last)
	}
	nt, err := e.st.GetTask(ctx, uid, newID)
	if err != nil || nt.Title != "Follow-up · Agent 2" || nt.ThreadID != g.thread || nt.NodeID != g.node.id {
		t.Fatalf("new task = %+v %v", nt, err)
	}
	eventually(t, "agent_message user line on the old task", func() bool {
		for _, ev := range e.events(g.tok) {
			if ev.Kind != wire.KindAgentMessage || ev.Payload["task_id"] != g.task || ev.Payload["agent_id"] != "sa2" {
				continue
			}
			line, _ := ev.Payload["line"].(map[string]any)
			if line["role"] == "user" && line["text"] == "Also check mobile" {
				return true
			}
		}
		return false
	})

	// Explicit fields win over the book.
	runs = g.node.answer(wire.FrameRun, true, "")
	code, m = e.do("POST", g.path("/sa2/followup"), g.tok, map[string]any{"text": "again", "name": "Scout", "summary": "s", "files": []string{"a.md", "b.md"}})
	e.expectStatus(202, "", code, m, "followup 2")
	select {
	case f = <-runs:
	case <-time.After(7 * time.Second):
		t.Fatal("no run frame for follow-up 2")
	}
	run = decodeData[wire.RunData](t, f)
	if fu := run.FollowUp; fu == nil || fu.Name != "Scout" || fu.Summary != "s" || len(fu.Files) != 2 || fu.Goal != "find keywords" {
		t.Fatalf("followup 2 block = %+v", fu)
	}
}

func TestFollowupRejects(t *testing.T) {
	g := newAgentRig(t, []string{wire.CapAgents})
	e := g.e
	ctx := context.Background()
	uid := userIDOf(t, e, g.tok)
	cases := []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"text": string(make([]byte, maxAgentText+1))}, "invalid_text"},
		{map[string]any{"text": "x", "name": "a\nb"}, "invalid_name"},
		{map[string]any{"text": "x", "files": []string{""}}, "invalid_files"},
		{map[string]any{"text": "x", "files": make([]string, maxFollowUpFiles+1)}, "invalid_files"},
	}
	for i, c := range cases {
		code, m := e.do("POST", g.path("/sa1/followup"), g.tok, c.body)
		e.expectStatus(400, c.code, code, m, fmt.Sprintf("case %d", i))
	}
	// A cloud task has no helpers.
	ct, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: g.thread, NodeID: cloudagent.NodeID, Status: contracts.TaskDone, Title: "c"})
	if err != nil {
		t.Fatal(err)
	}
	code, m := e.do("POST", "/api/tasks/"+ct.ID+"/agents/sa1/followup", g.tok, map[string]any{"text": "x"})
	e.expectStatus(409, wire.CodeNotSupported, code, m, "cloud task")
}

// appendTask writes a task_update event the way the hub does.
func appendTask(t *testing.T, e *e2e, uid string, tk contracts.Task) int64 {
	t.Helper()
	raw, _ := json.Marshal(wire.TaskOf(tk))
	seq, err := e.st.AppendEvent(context.Background(), uid, contracts.SyncEvent{ThreadID: tk.ThreadID, Kind: wire.KindTaskUpdate, Payload: raw, CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func appendEv(t *testing.T, e *e2e, uid, thread, kind string, p any) int64 {
	t.Helper()
	raw, _ := json.Marshal(p)
	seq, err := e.st.AppendEvent(context.Background(), uid, contracts.SyncEvent{ThreadID: thread, Kind: kind, Payload: raw, CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	return seq
}

func TestDigestSeenUnread(t *testing.T) {
	e := newE2E(t, e2eOpts{})
	tok := e.user("digest@example.com")
	other := e.user("nosy@example.com")
	uid := userIDOf(t, e, tok)
	ctx := context.Background()
	n, err := e.st.CreateNode(ctx, contracts.Node{UserID: uid, Name: "vps", Status: contracts.NodeStatusOnline, PubKey: "pk"})
	if err != nil {
		t.Fatal(err)
	}
	thread := e.newThread(tok, map[string]any{"title": "seo", "node_id": n.ID})
	thread2 := e.newThread(tok, map[string]any{"title": "other", "node_id": n.ID})
	base := "/api/threads/" + thread

	// Owner checks and bad input.
	code, m := e.do("GET", base+"/digest", other, nil)
	e.expectStatus(404, "not_found", code, m, "foreign digest")
	code, m = e.do("PUT", base+"/seen", other, map[string]any{"seq": 1})
	e.expectStatus(404, "not_found", code, m, "foreign seen")
	code, m = e.do("PUT", base+"/seen", tok, map[string]any{"seq": -1})
	e.expectStatus(400, "invalid_seq", code, m, "negative seq")
	code, m = e.do("GET", base+"/digest?since=abc", tok, nil)
	e.expectStatus(400, "invalid_since", code, m, "bad since")

	// Nothing seen yet: no counts.
	code, m = e.do("GET", "/api/unread", tok, nil)
	e.expectStatus(200, "", code, m, "unread empty")
	if len(m["threads"].(map[string]any)) != 0 {
		t.Fatalf("unread = %v", m)
	}

	mk := func(thread, title, status, summary string) contracts.Task {
		tk, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: thread, NodeID: n.ID, Status: contracts.TaskRunning, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if status != contracts.TaskRunning {
			now := time.Now().UTC()
			tk, err = e.st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &status, FinishedAt: &now})
			if err != nil {
				t.Fatal(err)
			}
		}
		if summary != "" {
			if tk, err = e.st.SetTaskSummary(ctx, uid, tk.ID, summary); err != nil {
				t.Fatal(err)
			}
		}
		return tk
	}
	old := mk(thread, "Old work", contracts.TaskDone, "old")
	mark := appendTask(t, e, uid, old)
	code, _ = e.do("PUT", base+"/seen", tok, map[string]any{"seq": mark})
	if code != 204 {
		t.Fatalf("seen: %d", code)
	}
	code, _ = e.do("PUT", "/api/threads/"+thread2+"/seen", tok, map[string]any{"seq": mark})
	if code != 204 {
		t.Fatalf("seen 2: %d", code)
	}

	a := mk(thread, "Audit pages", contracts.TaskDone, "Audited 40 pages")
	appendEv(t, e, uid, thread, wire.KindFile, map[string]any{"task_id": a.ID, "file": map[string]any{"id": "f1", "name": "audit.md"}})
	appendTask(t, e, uid, a)
	appendTask(t, e, uid, a) // a repeated final update counts once
	b := mk(thread, "Fix titles", contracts.TaskFailed, "")
	appendTask(t, e, uid, b)
	// A delegated child finishing is not an item of its own.
	child, err := e.st.CreateTask(ctx, contracts.Task{UserID: uid, ThreadID: thread, NodeID: n.ID, Status: contracts.TaskDone, ParentTaskID: a.ID, Title: "child"})
	if err != nil {
		t.Fatal(err)
	}
	appendTask(t, e, uid, child)
	// A task waiting on an approval needs the user.
	wt := mk(thread, "Deploy", contracts.TaskRunning, "")
	waiting := contracts.TaskWaiting
	if wt, err = e.st.UpdateTask(ctx, uid, wt.ID, contracts.TaskPatch{Status: &waiting}); err != nil {
		t.Fatal(err)
	}
	appendEv(t, e, uid, thread, wire.KindApproval, map[string]any{"task_id": wt.ID, "approval_id": "ap1", "summary": "Run the deploy script"})
	// Another chat's finished task.
	c := mk(thread2, "Elsewhere", contracts.TaskDone, "")
	appendTask(t, e, uid, c)
	// A blocked mission.
	if err := e.st.PutMission(ctx, contracts.Mission{ThreadID: thread, UserID: uid, NodeID: n.ID, Goal: "grow", State: contracts.MissionBlocked, Needs: []string{"Connect Gmail"}}); err != nil {
		t.Fatal(err)
	}

	code, m = e.do("GET", base+"/digest", tok, nil) // default since = seen mark
	e.expectStatus(200, "", code, m, "digest")
	if int64(m["since"].(float64)) != mark {
		t.Fatalf("since = %v want %d", m["since"], mark)
	}
	items := m["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("items = %v", items)
	}
	first, second := items[0].(map[string]any), items[1].(map[string]any)
	if first["task_id"] != b.ID || first["status"] != "failed" || second["task_id"] != a.ID || second["summary"] != "Audited 40 pages" {
		t.Fatalf("items = %v", items)
	}
	fs := second["files"].([]any)
	if len(fs) != 1 || fs[0].(map[string]any)["id"] != "f1" || fs[0].(map[string]any)["name"] != "audit.md" {
		t.Fatalf("files = %v", fs)
	}
	if second["finished_at"].(float64) <= 0 {
		t.Fatalf("finished_at = %v", second["finished_at"])
	}
	needs := m["needs_you"].([]any)
	if len(needs) != 2 {
		t.Fatalf("needs = %v", needs)
	}
	if n0 := needs[0].(map[string]any); n0["kind"] != "approval" || n0["task_id"] != wt.ID || n0["text"] != "Run the deploy script" {
		t.Fatalf("need 0 = %v", n0)
	}
	if n1 := needs[1].(map[string]any); n1["kind"] != "mission_blocked" || n1["text"] != "Connect Gmail" {
		t.Fatalf("need 1 = %v", n1)
	}
	if ms, _ := m["mission"].(map[string]any); ms == nil || ms["state"] != "blocked" {
		t.Fatalf("mission = %v", m["mission"])
	}

	// since=0 means "since the seen mark" (a reloaded page only knows 0).
	code, m = e.do("GET", base+"/digest?since=0", tok, nil)
	e.expectStatus(200, "", code, m, "digest since 0")
	if int64(m["since"].(float64)) != mark || len(m["items"].([]any)) != 2 {
		t.Fatalf("since 0: since=%v items=%v", m["since"], m["items"])
	}
	// An explicit earlier seq includes the old task too.
	if mark > 1 {
		code, m = e.do("GET", base+"/digest?since="+fmt.Sprint(mark-1), tok, nil)
		e.expectStatus(200, "", code, m, "digest all")
		if len(m["items"].([]any)) != 3 {
			t.Fatalf("all items = %v", m["items"])
		}
	}

	code, m = e.do("GET", "/api/unread", tok, nil)
	e.expectStatus(200, "", code, m, "unread")
	th := m["threads"].(map[string]any)
	if th[thread] != float64(2) || th[thread2] != float64(1) {
		t.Fatalf("unread = %v", th)
	}

	// Seen only moves forward; after catching up the count is gone.
	head := appendEv(t, e, uid, thread, wire.KindDelta, map[string]any{"task_id": wt.ID, "text": "x"})
	code, _ = e.do("PUT", base+"/seen", tok, map[string]any{"seq": head})
	if code != 204 {
		t.Fatalf("seen head: %d", code)
	}
	code, _ = e.do("PUT", base+"/seen", tok, map[string]any{"seq": 1})
	if code != 204 {
		t.Fatalf("seen back: %d", code)
	}
	code, m = e.do("GET", "/api/unread", tok, nil)
	e.expectStatus(200, "", code, m, "unread after")
	th = m["threads"].(map[string]any)
	if _, ok := th[thread]; ok || th[thread2] != float64(1) {
		t.Fatalf("unread after = %v", th)
	}
	// An empty chat digest has empty lists and no mission.
	code, m = e.do("GET", "/api/threads/"+thread2+"/digest?since="+fmt.Sprint(head), tok, nil)
	e.expectStatus(200, "", code, m, "empty digest")
	if len(m["items"].([]any)) != 0 || len(m["needs_you"].([]any)) != 0 || m["mission"] != nil {
		t.Fatalf("empty digest = %v", m)
	}
}
