package orch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

type refusal struct {
	RefID string `json:"ref_id"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Code  string `json:"code"`
}

// reply is what the hub answered a delegate frame with.
type reply struct {
	ok  bool
	ack wire.DelegateAckData // when ok
	ref refusal              // when refused
}

func (e *env) running(n contracts.Node, project string) contracts.Task {
	e.t.Helper()
	tk := e.chat(n, project, "parent work")
	running := contracts.TaskRunning
	tk, err := e.st.UpdateTask(e.ctx, e.user, tk.ID, contracts.TaskPatch{Status: &running})
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

// delegate sends a delegate frame from `from` (as the link would, with the
// connection's user) and returns the hub's single answer.
func (e *env) delegateAs(user string, from contracts.Node, d wire.DelegateData) reply {
	e.t.Helper()
	beforeAck := len(e.link.of(from.ID, wire.FrameDelegateAck))
	beforeRef := len(e.link.of(from.ID, wire.FrameAck))
	raw, _ := json.Marshal(d)
	e.o.Delegate(e.ctx, user, from.ID, "frame-"+d.Goal, raw)
	e.o.Wait()
	acks := e.link.of(from.ID, wire.FrameDelegateAck)
	refs := e.link.of(from.ID, wire.FrameAck)
	var r reply
	switch {
	case len(acks) == beforeAck+1 && len(refs) == beforeRef:
		_ = json.Unmarshal(acks[len(acks)-1], &r.ack)
		r.ok = true
	case len(refs) == beforeRef+1 && len(acks) == beforeAck:
		_ = json.Unmarshal(refs[len(refs)-1], &r.ref)
	default:
		e.t.Fatalf("hub sent %d acks and %d refusals to one delegate frame", len(acks)-beforeAck, len(refs)-beforeRef)
	}
	return r
}

func (e *env) delegate(from contracts.Node, d wire.DelegateData) reply {
	return e.delegateAs(e.user, from, d)
}

func wantRefused(t *testing.T, r reply, code string) {
	t.Helper()
	if r.ok || r.ref.OK || r.ref.Code != code || r.ref.Error == "" || r.ref.RefID == "" {
		t.Fatalf("reply = %+v, want a refusal with code %q", r, code)
	}
}

func TestDelegate_AutoCreatesChildAndAcks(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 90})
	b := e.node("b", nodeOpt{cpu: 1})
	parent := e.running(a, "")

	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "scrape the prices"})
	if !r.ok || r.ack.RefID != "frame-scrape the prices" || r.ack.TaskID != parent.ID || r.ack.NodeID != b.ID || r.ack.ChildTaskID == "" || !r.ack.OK {
		t.Fatalf("ack = %+v", r)
	}
	child := e.task(r.ack.ChildTaskID)
	if child.ParentTaskID != parent.ID || child.NodeID != b.ID || child.ThreadID != parent.ThreadID || child.Prompt != "scrape the prices" ||
		child.Title != "scrape the prices" || child.ProjectID != "" || child.Mode != parent.Mode {
		t.Fatalf("child = %+v", child)
	}
	// The child's run goes to b with just the goal, b's own key and model, and the memory context.
	runs := e.link.of(b.ID, wire.FrameRun)
	if len(runs) != 1 {
		t.Fatalf("%d run frames on b", len(runs))
	}
	run := runOf(t, runs[0])
	if run.TaskID != child.ID || run.Model.SecretID != "sec-b" || run.Model.Model != "model-b" ||
		len(run.Messages) != 1 || run.Messages[0].Role != "user" || run.Messages[0].Content != "scrape the prices" || run.Context == nil || run.Context.Project != nil {
		t.Fatalf("child run = %+v", run)
	}
	if len(e.link.of(a.ID, wire.FrameRun)) != 0 {
		t.Fatal("the parent's node must not receive the child run")
	}
}

func TestDelegate_TargetsAndKeyChoice(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")

	// Explicit target, including the parent's own server.
	for i, target := range []string{b.ID, a.ID} {
		r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "g" + string(rune('0'+i)), Target: target})
		if !r.ok || r.ack.NodeID != target {
			t.Fatalf("target %s: %+v", target, r)
		}
	}
	// The parent's own key is reused where it is installed (same model name), else the node's default.
	onB := e.task(e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "gk", Target: b.ID}).ack.ChildTaskID)
	if onB.ModelSecretID != "sec-b" || onB.Model != "model-b" {
		t.Fatalf("child on b = %+v", onB)
	}
	onA := e.task(e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "gk2", Target: a.ID}).ack.ChildTaskID)
	if onA.ModelSecretID != "sec-a" || onA.Model != parent.Model {
		t.Fatalf("child on a = %+v", onA)
	}

	other := e.newUser("o@example.com")
	theirs := e.node("theirs", nodeOpt{user: other})
	off := e.node("off", nodeOpt{offline: true})
	nokey := e.node("nokey", nodeOpt{noKey: true})
	nodef := e.node("nodef", nodeOpt{noDefModel: true})
	pend, _ := e.st.CreateNode(e.ctx, contracts.Node{UserID: e.user, Name: "pending", Status: contracts.NodeStatusInstalling})
	for _, c := range []struct{ target, code string }{
		{"no-such-node", "node_not_found"},
		{theirs.ID, "node_not_found"}, // another user's server is not ours to use
		{off.ID, "node_offline"},
		{nokey.ID, "no_model"},
		{pend.ID, "node_not_ready"},
		{nodef.ID, "model_required"},
		{strings.Repeat("x", 300), "invalid_request"},
	} {
		wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "to " + c.code, Target: c.target}), c.code)
	}
	if n := len(e.link.of(theirs.ID, wire.FrameRun)); n != 0 {
		t.Fatalf("another user's server received %d runs", n)
	}
}

func TestDelegate_NoServerAvailable(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	e.node("off", nodeOpt{offline: true})
	// Only the parent's own healthy server is online: auto may use it.
	if r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "own"}); !r.ok || r.ack.NodeID != a.ID {
		t.Fatalf("own server: %+v", r)
	}
	// A server without capacity is skipped; with none left the hub says so.
	e2 := newEnv(t)
	b := e2.node("b", nodeOpt{memPct: 99})
	p2 := e2.running(b, "")
	wantRefused(t, e2.delegate(b, wire.DelegateData{TaskID: p2.ID, Goal: "x"}), "no_server_available")
}

func TestDelegate_TenantIsolation(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")

	other := e.newUser("o@example.com")
	mine := e.node("mine", nodeOpt{user: other})
	// Another user's node cannot delegate on behalf of my task (user comes from its connection).
	wantRefused(t, e.delegateAs(other, mine, wire.DelegateData{TaskID: parent.ID, Goal: "steal"}), "task_not_found")
	// Even the right user cannot delegate a task that runs on a different node.
	wantRefused(t, e.delegate(b, wire.DelegateData{TaskID: parent.ID, Goal: "wrong node"}), "task_not_found")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: "no-such-task", Goal: "ghost"}), "task_not_found")
	if len(e.link.of(b.ID, wire.FrameRun))+len(e.link.of(mine.ID, wire.FrameRun)) != 0 {
		t.Fatal("a refused delegation started a run")
	}
	kids, _ := e.st.ListChildTasks(e.ctx, e.user, parent.ID)
	if len(kids) != 0 {
		t.Fatalf("%d children created by refused delegations", len(kids))
	}
}

func TestDelegate_Validation(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	e.node("b", nodeOpt{})
	parent := e.running(a, "")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "   "}), "invalid_goal")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: strings.Repeat("g", MaxGoalChars+1)}), "invalid_goal")
	if r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: strings.Repeat("g", MaxGoalChars)}); !r.ok {
		t.Fatalf("max-size goal refused: %+v", r)
	}
	// Garbage frame data is refused, not crashed on.
	e.o.Delegate(e.ctx, e.user, a.ID, "bad", json.RawMessage(`{"goal":`))
	e.o.Wait()
	refs := e.link.of(a.ID, wire.FrameAck)
	var rf refusal
	_ = json.Unmarshal(refs[len(refs)-1], &rf)
	if rf.RefID != "bad" || rf.OK || rf.Code != "invalid_request" {
		t.Fatalf("malformed frame answer = %+v", rf)
	}
	// A finished parent cannot delegate any more.
	e.finish(parent.ID, contracts.TaskDone)
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "late"}), "task_finished")
}

func TestDelegate_DepthLimit(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	level := []contracts.Task{e.running(a, "")}
	for d := 1; d <= MaxDelegationDepth; d++ {
		r := e.delegate(a, wire.DelegateData{TaskID: level[d-1].ID, Goal: "level " + string(rune('0'+d)), Target: a.ID})
		if !r.ok {
			t.Fatalf("depth %d must be allowed: %+v", d, r)
		}
		level = append(level, e.task(r.ack.ChildTaskID))
	}
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: level[MaxDelegationDepth].ID, Goal: "level 4", Target: a.ID}), "delegation_depth")
	// Siblings at the allowed depth are still fine.
	if r := e.delegate(a, wire.DelegateData{TaskID: level[MaxDelegationDepth-1].ID, Goal: "sibling", Target: a.ID}); !r.ok {
		t.Fatalf("sibling at depth 3: %+v", r)
	}
}

func TestDelegate_MaxEightActiveChildren(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	var kids []contracts.Task
	for i := 0; i < MaxActiveChildren; i++ {
		r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "child " + string(rune('a'+i)), Target: a.ID})
		if !r.ok {
			t.Fatalf("child %d refused: %+v", i, r)
		}
		kids = append(kids, e.task(r.ack.ChildTaskID))
	}
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "one too many", Target: a.ID}), "too_many_children")
	// A finished child frees a slot.
	e.finish(kids[0].ID, contracts.TaskDone)
	e.o.Wait()
	if r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "now fits", Target: a.ID}); !r.ok {
		t.Fatalf("after a child finished: %+v", r)
	}
}

func TestDelegate_ConcurrentRequestsRespectChildLimit(t *testing.T) { scenarioChildLimit(t, newEnv(t)) }

func scenarioChildLimit(t *testing.T, e *env) {
	a := e.node("a", nodeOpt{})
	parent := e.running(a, "")
	n := MaxActiveChildren + 12
	for i := 0; i < n; i++ {
		raw, _ := json.Marshal(wire.DelegateData{TaskID: parent.ID, Goal: "c", Target: a.ID})
		e.o.Delegate(e.ctx, e.user, a.ID, "f", raw)
	}
	e.o.Wait()
	kids, _ := e.st.ListChildTasks(e.ctx, e.user, parent.ID)
	if len(kids) != MaxActiveChildren {
		t.Fatalf("%d children after %d concurrent delegations, want %d", len(kids), n, MaxActiveChildren)
	}
}

func TestDelegate_ProjectRules(t *testing.T) { scenarioProjectRules(t, newEnv(t)) }

func scenarioProjectRules(t *testing.T, e *env) {
	a := e.node("a", nodeOpt{cpu: 1})
	b := e.node("b", nodeOpt{cpu: 50})
	parent := e.running(a, "")

	if r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "x", ProjectSlug: "nope"}); true {
		wantRefused(t, r, "project_not_found")
	}
	e.project("Loose", "loose", "")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "y", ProjectSlug: "loose"}), "project_unpinned")
	pb := e.project("OnB", "on-b", b.ID)
	// Delegation never moves a project: another explicit server is a conflict.
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "z", ProjectSlug: "on-b", Target: a.ID}), "project_conflict")

	// auto + slug goes to the project's server, takes the project lock and runs there.
	r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "work in the project", ProjectSlug: "on-b"})
	if !r.ok || r.ack.NodeID != b.ID {
		t.Fatalf("project delegation = %+v", r)
	}
	child := e.task(r.ack.ChildTaskID)
	if child.ProjectID != pb.ID || child.Status != contracts.TaskRunning {
		t.Fatalf("child = %+v (want running with the project lock)", child)
	}
	run := runOf(t, e.link.of(b.ID, wire.FrameRun)[0])
	if run.Context.Project == nil || run.Context.Project.Slug != "on-b" {
		t.Fatalf("run context = %+v", run.Context)
	}
	// While the child holds the lock, another delegation into the project is refused (never queued).
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "second", ProjectSlug: "on-b", Target: b.ID}), "project_busy")
	if q, _ := e.st.ListProjectTasks(e.ctx, e.user, pb.ID, contracts.TaskQueued); len(q) != 0 {
		t.Fatalf("a refused delegation left %d queued tasks", len(q))
	}

	// A parent that itself holds the project lock cannot delegate into that project (deadlock).
	e.finish(child.ID, contracts.TaskDone)
	e.o.Wait()
	inProj := e.running(b, pb.ID)
	if _, ok, _ := e.st.ActiveProjectTask(e.ctx, e.user, pb.ID); !ok {
		t.Fatal("setup: project should be locked")
	}
	wantRefused(t, e.delegate(b, wire.DelegateData{TaskID: inProj.ID, Goal: "same project", ProjectSlug: "on-b"}), "project_busy")
	// ...but it can delegate scratch work elsewhere.
	if r := e.delegate(b, wire.DelegateData{TaskID: inProj.ID, Goal: "scratch", Target: a.ID}); !r.ok || e.task(r.ack.ChildTaskID).ProjectID != "" {
		t.Fatalf("scratch delegation = %+v", r)
	}
	// Queued work of the same chat in the project also blocks (FIFO is not jumped).
	e.finish(inProj.ID, contracts.TaskDone)
	e.o.Wait()
	e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: b.ID, ProjectID: pb.ID, Status: contracts.TaskQueued})
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "behind queue", ProjectSlug: "on-b"}), "project_busy")
}

// Project max_parallel: tasks of other chats share the project up to its limit;
// a delegation that would exceed it is refused (never queued).
func TestDelegate_ProjectMaxParallel(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{cpu: 1})
	b := e.node("b", nodeOpt{cpu: 50})
	parent := e.running(a, "")
	pb := e.project("OnB", "on-b", b.ID)
	limit := projectParallel(pb)
	for i := 0; i < limit-1; i++ {
		if _, err := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: "other-" + string(rune('a'+i)), NodeID: b.ID,
			ProjectID: pb.ID, Status: contracts.TaskRunning, Prompt: "busy"}); err != nil {
			t.Fatal(err)
		}
	}
	// One slot left: the delegation takes it.
	if r := e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "last slot", ProjectSlug: "on-b"}); !r.ok {
		t.Fatalf("delegation with a free slot: %+v", r)
	}
	// Full now (and the chat has a task there): refused.
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: parent.ID, Goal: "over", ProjectSlug: "on-b"}), "project_busy")
	// A full project refuses another chat's parent too.
	other := e.running(a, "")
	wantRefused(t, e.delegate(a, wire.DelegateData{TaskID: other.ID, Goal: "over", ProjectSlug: "on-b"}), "project_busy")
}

func TestProjectParallelDefaults(t *testing.T) {
	for _, c := range []struct{ in, want int }{{0, 4}, {-1, 1}, {1, 1}, {10, 10}, {99, 32}} {
		if got := projectParallel(contracts.Project{MaxParallel: c.in}); got != c.want {
			t.Fatalf("projectParallel(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestLimitEnvOverride(t *testing.T) {
	t.Setenv("SYNUS_TEST_LIMIT", "200")
	if got := envLimit("SYNUS_TEST_LIMIT", 64, 1, 128); got != 128 {
		t.Fatalf("clamped = %d", got)
	}
	t.Setenv("SYNUS_TEST_LIMIT", "x")
	if got := envLimit("SYNUS_TEST_LIMIT", 64, 1, 128); got != 64 {
		t.Fatalf("invalid = %d", got)
	}
	t.Setenv("SYNUS_TEST_LIMIT", "12")
	if got := envLimit("SYNUS_TEST_LIMIT", 64, 1, 128); got != 12 {
		t.Fatalf("set = %d", got)
	}
}

// ---- results ----

func resultsFor(e *env, node contracts.Node) []wire.DelegateResultData {
	var out []wire.DelegateResultData
	for _, raw := range e.link.of(node.ID, wire.FrameDelegateResult) {
		var d wire.DelegateResultData
		_ = json.Unmarshal(raw, &d)
		out = append(out, d)
	}
	return out
}

func newChild(t *testing.T, e *env, from contracts.Node, parent contracts.Task, target contracts.Node) contracts.Task {
	t.Helper()
	r := e.delegate(from, wire.DelegateData{TaskID: parent.ID, Goal: "child goal " + target.Name + time.Now().Format("150405.000000"), Target: target.ID})
	if !r.ok {
		t.Fatalf("delegate: %+v", r)
	}
	return e.task(r.ack.ChildTaskID)
}

func TestDelegateResult_RelayedOnceWithSummary(t *testing.T) { scenarioResultRelay(t, newEnv(t)) }

func scenarioResultRelay(t *testing.T, e *env) {
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")

	// Summary first (what synus-link does), then the final update.
	c1 := newChild(t, e, a, parent, b)
	c1s, _ := e.st.SetTaskSummary(e.ctx, e.user, c1.ID, "found 12 prices")
	e.o.TaskSummary(e.ctx, e.user, c1s)
	e.finish(c1.ID, contracts.TaskDone)
	eventually(t, "result 1", func() bool { return len(resultsFor(e, a)) == 1 })
	got := resultsFor(e, a)[0]
	if got.TaskID != parent.ID || got.ChildTaskID != c1.ID || got.Status != "done" || got.Summary != "found 12 prices" {
		t.Fatalf("result = %+v", got)
	}
	if len(e.link.of(b.ID, wire.FrameDelegateResult)) != 0 {
		t.Fatal("the result must go to the PARENT's node only")
	}
	// A repeated final update does not produce a second result.
	e.o.TaskFinished(e.ctx, e.user, e.task(c1.ID))
	e.o.Wait()
	if len(resultsFor(e, a)) != 1 {
		t.Fatalf("%d results for one child", len(resultsFor(e, a)))
	}

	// Summary arriving shortly AFTER the final update still makes it into the (single) result.
	c2 := newChild(t, e, a, parent, b)
	e.finish(c2.ID, contracts.TaskDone)
	time.Sleep(10 * time.Millisecond)
	c2s, _ := e.st.SetTaskSummary(e.ctx, e.user, c2.ID, "late summary")
	e.o.TaskSummary(e.ctx, e.user, c2s)
	eventually(t, "result 2", func() bool { return len(resultsFor(e, a)) == 2 })
	e.o.Wait()
	if rs := resultsFor(e, a); len(rs) != 2 || rs[1].ChildTaskID != c2.ID || rs[1].Summary != "late summary" {
		t.Fatalf("results = %+v", rs)
	}

	// No summary at all: the result still arrives after the grace period.
	c3 := newChild(t, e, a, parent, b)
	e.finish(c3.ID, contracts.TaskStopped)
	eventually(t, "result 3", func() bool { return len(resultsFor(e, a)) == 3 })
	if rs := resultsFor(e, a); rs[2].Status != "stopped" || rs[2].Summary == "" {
		t.Fatalf("result without summary = %+v", rs[2])
	}
}

func TestDelegateResult_FailedChildAndSummaryCap(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")
	c := newChild(t, e, a, parent, b)
	// The server refuses the run: the child fails and the parent is told.
	e.link.mu.Lock()
	done := e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	done(ackRefusal("out of memory"))
	eventually(t, "failed result", func() bool { return len(resultsFor(e, a)) == 1 })
	got := resultsFor(e, a)[0]
	if got.ChildTaskID != c.ID || got.Status != "failed" || !strings.Contains(got.Summary, "out of memory") {
		t.Fatalf("result = %+v", got)
	}
	// Oversized summaries are cut to 2 KB on the way out.
	c2 := newChild(t, e, a, parent, b)
	c2s, _ := e.st.SetTaskSummary(e.ctx, e.user, c2.ID, strings.Repeat("s", 5000))
	e.finish(c2.ID, contracts.TaskDone)
	e.o.TaskSummary(e.ctx, e.user, c2s)
	eventually(t, "capped result", func() bool { return len(resultsFor(e, a)) == 2 })
	if n := len(resultsFor(e, a)[1].Summary); n != MaxSummaryChars {
		t.Fatalf("summary length %d, want %d", n, MaxSummaryChars)
	}
}

func TestDelegateResult_NotSentToFinishedParent(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	parent := e.running(a, "")
	c := newChild(t, e, a, parent, b)
	e.finish(parent.ID, contracts.TaskDone) // parent ended normally; the child keeps running
	e.o.Wait()
	if len(e.link.of(b.ID, wire.FrameStop)) != 0 {
		t.Fatal("a parent that finished normally must not stop its background children")
	}
	e.finish(c.ID, contracts.TaskDone)
	e.o.Wait()
	if len(resultsFor(e, a)) != 0 {
		t.Fatal("nobody is waiting for the result any more")
	}
}

func TestStoppedParentStopsChildren(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	b := e.node("b", nodeOpt{})
	pb := e.project("P", "p", b.ID)
	parent := e.running(a, "")
	live := newChild(t, e, a, parent, b)
	// A child waiting for a project lock is stopped hub-side.
	holder := e.running(b, pb.ID)
	queued, _ := e.st.CreateTask(e.ctx, contracts.Task{UserID: e.user, ThreadID: parent.ThreadID, NodeID: b.ID, ProjectID: pb.ID,
		ParentTaskID: parent.ID, Status: contracts.TaskQueued})
	_ = holder

	e.finish(parent.ID, contracts.TaskStopped)
	eventually(t, "stop frame to the live child", func() bool {
		for _, raw := range e.link.of(b.ID, wire.FrameStop) {
			var s wire.StopData
			_ = json.Unmarshal(raw, &s)
			if s.TaskID == live.ID {
				return true
			}
		}
		return false
	})
	eventually(t, "queued child stopped", func() bool { return e.task(queued.ID).Status == contracts.TaskStopped })
}

// ackRefusal is a node's refusal of a run frame, shaped for linkhub's callback.
func ackRefusal(msg string) (linkhub.Ack, error) { return linkhub.Ack{OK: false, Error: msg}, nil }
