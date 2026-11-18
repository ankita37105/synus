package orch

import (
	"errors"
	"strings"
	"testing"

	"github.com/synus/hub/internal/contracts"
	"github.com/synus/hub/internal/linkhub"
	"github.com/synus/hub/internal/wire"
)

func TestLaunch_QuickChatIsNotLocked(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	t1 := e.chat(n, "", "first")
	t2 := e.chat(n, "", "second")
	for _, tk := range []contracts.Task{t1, t2} {
		got, err := e.o.Launch(e.ctx, tk)
		if err != nil || got.Status != contracts.TaskQueued {
			t.Fatalf("quick chat launch = %+v %v", got, err)
		}
	}
	if len(e.link.of(n.ID, wire.FrameRun)) != 2 {
		t.Fatal("both quick chats must run at once")
	}
	r := runOf(t, e.link.of(n.ID, wire.FrameRun)[0])
	if r.TaskID != t1.ID || r.Model.SecretID != "sec-a" || r.Model.Model != "model-a" || r.Mode != "fast" ||
		len(r.Messages) != 1 || r.Messages[0].Content != "first" {
		t.Fatalf("run = %+v", r)
	}
	if r.Context == nil || r.Context.Project != nil || len(r.Context.Servers) != 1 || r.Context.Servers[0].Name != "a" || r.Context.Memory == nil {
		t.Fatalf("context = %+v", r.Context)
	}
}

func TestLaunch_OfflineFailsTheTask(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	tk := e.chat(n, "", "hello")
	e.link.setOnline(n.ID, false)
	got, err := e.o.Launch(e.ctx, tk)
	if !errors.Is(err, linkhub.ErrOffline) {
		t.Fatalf("err = %v, want ErrOffline", err)
	}
	_ = got
	if cur := e.task(tk.ID); cur.Status != contracts.TaskFailed || cur.Error != "the server went offline" {
		t.Fatalf("task = %+v", cur)
	}
}

func TestProjectLock_QueuesAndStartsNext(t *testing.T) { scenarioLockQueue(t, newEnv(t)) }

func scenarioLockQueue(t *testing.T, e *env) {
	n := e.node("a", nodeOpt{})
	p := e.project("P", "p", n.ID)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t", ProjectID: p.ID})
	t1 := e.chatIn(th, n, p.ID, "step one please")
	t2 := e.chatIn(th, n, p.ID, "step two please")
	t3 := e.chatIn(th, n, p.ID, "step three please")

	g1, err := e.o.Launch(e.ctx, t1)
	if err != nil || g1.Status != contracts.TaskRunning {
		t.Fatalf("first = %+v %v (want running)", g1, err)
	}
	g2, err := e.o.Launch(e.ctx, t2)
	if err != nil || g2.Status != contracts.TaskQueued {
		t.Fatalf("second = %+v %v (want queued)", g2, err)
	}
	if g3, _ := e.o.Launch(e.ctx, t3); g3.Status != contracts.TaskQueued {
		t.Fatalf("third = %+v (want queued)", g3)
	}
	if runs := e.link.of(n.ID, wire.FrameRun); len(runs) != 1 {
		t.Fatalf("%d run frames while locked, want 1", len(runs))
	}
	first := runOf(t, e.link.of(n.ID, wire.FrameRun)[0])
	if first.TaskID != t1.ID || first.Context.Project == nil || first.Context.Project.Slug != "p" {
		t.Fatalf("first run = %+v", first)
	}

	// Completion starts the next task, FIFO, with history up to ITS message only.
	e.finish(t1.ID, contracts.TaskDone)
	eventually(t, "second run frame", func() bool { return len(e.link.of(n.ID, wire.FrameRun)) == 2 })
	second := runOf(t, e.link.of(n.ID, wire.FrameRun)[1])
	if second.TaskID != t2.ID || e.task(t2.ID).Status != contracts.TaskRunning || e.task(t3.ID).Status != contracts.TaskQueued {
		t.Fatalf("second run = %+v", second)
	}
	var texts []string
	for _, m := range second.Messages {
		texts = append(texts, m.Content)
	}
	if strings.Join(texts, "|") != "step one please|step two please" {
		t.Fatalf("history of the second run = %v (the third message must not leak in)", texts)
	}

	// Failure releases too.
	e.finish(t2.ID, contracts.TaskFailed)
	eventually(t, "third run frame", func() bool { return len(e.link.of(n.ID, wire.FrameRun)) == 3 })
	if e.task(t3.ID).Status != contracts.TaskRunning {
		t.Fatal("third task should be running")
	}
	// Stop releases as well (nothing queued: just no panic, lock free).
	e.finish(t3.ID, contracts.TaskStopped)
	e.o.Wait()
	if _, busy, _ := e.st.ActiveProjectTask(e.ctx, e.user, p.ID); busy {
		t.Fatal("project still locked")
	}
}

func TestProjectLock_NodeRefusalAndOfflineSkipToNext(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	p := e.project("P", "p", n.ID)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "t", ProjectID: p.ID})
	t1 := e.chatIn(th, n, p.ID, "one")
	t2 := e.chatIn(th, n, p.ID, "two")
	if _, err := e.o.Launch(e.ctx, t1); err != nil {
		t.Fatal(err)
	}
	e.o.Launch(e.ctx, t2)

	// The node refuses the first run: it fails, and the lock moves on.
	e.link.mu.Lock()
	done := e.link.dones[0]
	e.link.mu.Unlock()
	done(linkhub.Ack{OK: false, Error: "no disk"}, nil)
	eventually(t, "second run after refusal", func() bool { return len(e.link.of(n.ID, wire.FrameRun)) == 2 })
	if f := e.task(t1.ID); f.Status != contracts.TaskFailed || !strings.Contains(f.Error, "no disk") {
		t.Fatalf("refused task = %+v", f)
	}

	// Offline at start time: the queued task fails instead of blocking the queue.
	t3 := e.chatIn(th, n, p.ID, "three")
	t4 := e.chatIn(th, n, p.ID, "four")
	e.o.Launch(e.ctx, t3)
	e.o.Launch(e.ctx, t4)
	e.link.setOnline(n.ID, false)
	e.finish(t2.ID, contracts.TaskDone) // releases the lock; t3 and t4 cannot be started
	eventually(t, "queue drained as failed", func() bool {
		return e.task(t3.ID).Status == contracts.TaskFailed && e.task(t4.ID).Status == contracts.TaskFailed
	})
	if _, busy, _ := e.st.ActiveProjectTask(e.ctx, e.user, p.ID); busy {
		t.Fatal("lock leaked")
	}
}

func TestStopQueuedAndLaunchReturnsOfflineForOwnTask(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	p := e.project("P", "p", n.ID)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{ProjectID: p.ID})
	t1 := e.chatIn(th, n, p.ID, "one")
	t2 := e.chatIn(th, n, p.ID, "two")
	e.o.Launch(e.ctx, t1)
	e.o.Launch(e.ctx, t2)
	st, err := e.o.StopQueued(e.ctx, e.user, e.task(t2.ID))
	if err != nil || st.Status != contracts.TaskStopped {
		t.Fatalf("stop queued = %+v %v", st, err)
	}
	e.finish(t1.ID, contracts.TaskDone)
	e.o.Wait()
	if len(e.link.of(n.ID, wire.FrameRun)) != 1 {
		t.Fatal("a stopped queued task must never start")
	}

	// A launch whose own dispatch fails reports ErrOffline for that task.
	e.link.setOnline(n.ID, false)
	t3 := e.chatIn(th, n, p.ID, "three")
	if _, err := e.o.Launch(e.ctx, t3); !errors.Is(err, linkhub.ErrOffline) {
		t.Fatalf("launch err = %v", err)
	}
	if e.task(t3.ID).Status != contracts.TaskFailed {
		t.Fatal("task must be failed")
	}
}

// ---- unified memory ----

func TestBuildContext_MemoryProjectServers(t *testing.T) { scenarioBuildContext(t, newEnv(t)) }

func scenarioBuildContext(t *testing.T, e *env) {
	a := e.node("alpha", nodeOpt{})
	e.node("beta", nodeOpt{offline: true})
	p := e.project("Shop", "shop", a.ID)

	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "old chat"})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "1", ThreadID: th.ID, Role: "user", Content: "we decided to host the checkout service on postgres with pgbouncer"})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "2", ThreadID: th.ID, Role: "assistant", Content: "bananas are yellow"})
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "3", ThreadID: th.ID, Role: "system", Content: "system messages are not memory pgbouncer"})
	e.o.IndexSummary(e.ctx, e.user, contracts.Task{ID: "tk1", ThreadID: th.ID, Title: "db setup"}, "Installed pgbouncer in front of postgres on server alpha.")

	rc := e.o.BuildContext(e.ctx, e.user, "How should the checkout use pgbouncer and postgres?", p.ID, nil)
	if rc.Project == nil || rc.Project.ID != p.ID || rc.Project.Name != "Shop" || rc.Project.Slug != "shop" {
		t.Fatalf("project = %+v", rc.Project)
	}
	if len(rc.Servers) != 2 || rc.Servers[0].Name != "alpha" || rc.Servers[0].Status != "online" {
		t.Fatalf("servers = %+v", rc.Servers)
	}
	var src []string
	for _, m := range rc.Memory {
		src = append(src, m.Source)
		if strings.Contains(m.Text, "bananas") || strings.Contains(m.Text, "system messages") {
			t.Fatalf("irrelevant or system memory returned: %q", m.Text)
		}
	}
	if len(rc.Memory) != 2 || !contains(src, "message") || !contains(src, "task_summary") {
		t.Fatalf("memory = %+v", rc.Memory)
	}

	// Chunks already in the run's own history are left out.
	rc = e.o.BuildContext(e.ctx, e.user, "pgbouncer postgres", "", map[string]bool{"msg:1": true})
	if len(rc.Memory) != 1 || rc.Memory[0].Source != "task_summary" || rc.Project != nil {
		t.Fatalf("with exclusion = %+v", rc)
	}
	// Nothing relevant (or nothing to search with) still yields empty, non-nil slices.
	for _, q := range []string{"zzzz qqqq", "", "a b"} {
		rc = e.o.BuildContext(e.ctx, e.user, q, "", nil)
		if rc.Memory == nil || len(rc.Memory) != 0 || rc.Servers == nil {
			t.Fatalf("query %q: %+v", q, rc)
		}
	}
	// Another user has none of this memory.
	other := e.newUser("o@example.com")
	if rc := e.o.BuildContext(e.ctx, other, "pgbouncer postgres", "", nil); len(rc.Memory) != 0 || len(rc.Servers) != 0 {
		t.Fatalf("memory leaked across users: %+v", rc)
	}
}

func TestBuildContext_CappedAtAbout6KB(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{})
	big := strings.Repeat("deployment pipeline notes ", 200) // ~5 KB each
	for i := 0; i < 20; i++ {
		e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: string(rune('a'+i)) + "x", ThreadID: th.ID, Role: "user", Content: big})
	}
	rc := e.o.BuildContext(e.ctx, e.user, "deployment pipeline", "", nil)
	total := 0
	for _, m := range rc.Memory {
		total += len(m.Text)
	}
	if len(rc.Memory) == 0 || total > memoryBudgetBytes {
		t.Fatalf("%d snippets, %d bytes (cap %d)", len(rc.Memory), total, memoryBudgetBytes)
	}
	// Multi-byte text is cut on a rune boundary.
	if s := cutBytes("héllo", 2); s != "h" {
		t.Fatalf("cutBytes = %q", s)
	}
}

func TestRunFrameCarriesMemory(t *testing.T) {
	e := newEnv(t)
	a := e.node("a", nodeOpt{})
	old, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{Title: "old"})
	e.o.IndexSummary(e.ctx, e.user, contracts.Task{ID: "t0", ThreadID: old.ID, Title: "earlier"}, "The staging database password rotation is done monthly.")
	tk := e.chat(a, "", "When do we rotate the staging database password?")
	if _, err := e.o.Launch(e.ctx, tk); err != nil {
		t.Fatal(err)
	}
	r := runOf(t, e.link.of(a.ID, wire.FrameRun)[0])
	if len(r.Context.Memory) != 1 || r.Context.Memory[0].Source != "task_summary" || !strings.Contains(r.Context.Memory[0].Text, "rotation") {
		t.Fatalf("memory in run = %+v", r.Context.Memory)
	}
}

func TestIndexingIsIdempotentAndIgnoresEmpty(t *testing.T) {
	e := newEnv(t)
	th, _ := e.st.CreateThread(e.ctx, e.user, contracts.Thread{})
	m := contracts.Message{ID: "x", ThreadID: th.ID, Role: "assistant", Content: "unique zebra phrase"}
	e.o.IndexMessage(e.ctx, e.user, m)
	m.Content = "unique zebra phrase edited"
	e.o.IndexMessage(e.ctx, e.user, m)
	e.o.IndexMessage(e.ctx, e.user, contracts.Message{ID: "e", ThreadID: th.ID, Role: "user", Content: "   "})
	e.o.IndexSummary(e.ctx, e.user, contracts.Task{ID: "t"}, "  ")
	hits, err := e.st.HybridSearch(e.ctx, e.user, "zebra", nil, 10)
	if err != nil || len(hits) != 1 || !strings.Contains(hits[0].Body, "edited") {
		t.Fatalf("hits = %+v %v", hits, err)
	}
	// Summaries are capped at 2 KB.
	long := strings.Repeat("w", 5000)
	e.o.IndexSummary(e.ctx, e.user, contracts.Task{ID: "t2"}, "sumword "+long)
	hits, _ = e.st.HybridSearch(e.ctx, e.user, "sumword", nil, 10)
	if len(hits) != 1 || len(hits[0].Body) > MaxSummaryChars+100 {
		t.Fatalf("summary hit = %d bytes", len(hits[0].Body))
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// A quick chat (no project) is still "queued" when its run frame goes out. Its server's ack must move
// it to running at once: the agent's first model call through the hub LLM proxy arrives right after
// the run is admitted, and the proxy refuses tasks that are not running (403 seen on a real VPS).
func TestQuickChatRunningOnAck(t *testing.T) {
	e := newEnv(t)
	n := e.node("a", nodeOpt{})
	t1 := e.chat(n, "", "hello")
	if _, err := e.o.Launch(e.ctx, t1); err != nil {
		t.Fatal(err)
	}
	if st := e.task(t1.ID).Status; st != contracts.TaskQueued {
		t.Fatalf("before the ack: %s, want queued", st)
	}
	e.link.mu.Lock()
	done := e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	done(linkhub.Ack{OK: true}, nil)
	if st := e.task(t1.ID).Status; st != contracts.TaskRunning {
		t.Fatalf("after the ack: %s, want running", st)
	}
	// A late ack never moves a finished task back.
	e.finish(t1.ID, contracts.TaskDone)
	done(linkhub.Ack{OK: true}, nil)
	if st := e.task(t1.ID).Status; st != contracts.TaskDone {
		t.Fatalf("after a late ack: %s, want done", st)
	}

	// A not-OK ack fails the task; it never becomes running.
	t2 := e.chat(n, "", "second")
	if _, err := e.o.Launch(e.ctx, t2); err != nil {
		t.Fatal(err)
	}
	e.link.mu.Lock()
	done2 := e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	done2(linkhub.Ack{OK: false, Error: "boom"}, nil)
	if st := e.task(t2.ID).Status; st != contracts.TaskFailed {
		t.Fatalf("after a not-OK ack: %s, want failed", st)
	}

	// An ack arriving after the node already moved the task to waiting leaves it waiting.
	t3 := e.chat(n, "", "third")
	if _, err := e.o.Launch(e.ctx, t3); err != nil {
		t.Fatal(err)
	}
	e.link.mu.Lock()
	done3 := e.link.dones[len(e.link.dones)-1]
	e.link.mu.Unlock()
	waiting := contracts.TaskWaiting
	if _, err := e.st.UpdateTask(e.ctx, e.user, t3.ID, contracts.TaskPatch{Status: &waiting}); err != nil {
		t.Fatal(err)
	}
	done3(linkhub.Ack{OK: true}, nil)
	if st := e.task(t3.ID).Status; st != contracts.TaskWaiting {
		t.Fatalf("ack on a waiting task: %s, want waiting", st)
	}
}
