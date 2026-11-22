// Package storetest holds store conformance suites shared by the SQLite and
// Postgres stores, so both are held to exactly the same behaviour.
package storetest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/synus/hub/internal/contracts"
)

// RunProjects runs the v2.1 suite (projects, threads' project link, the
// per-project lock and queue, task summaries, delegation queries, memory search)
// against st. Each subtest creates its own users, so one store can run it all.
func RunProjects(t *testing.T, st contracts.Store) {
	var seq int
	var mu sync.Mutex
	user := func(t *testing.T) string {
		t.Helper()
		mu.Lock()
		seq++
		n := seq
		mu.Unlock()
		u, err := st.CreateUser(context.Background(), fmt.Sprintf("p%d-%d@example.com", n, time.Now().UnixNano()), "N", "hash")
		if err != nil {
			t.Fatalf("CreateUser: %v", err)
		}
		return u.ID
	}
	t.Run("ProjectsCRUD", func(t *testing.T) { projectsCRUD(t, st, user(t), user(t)) })
	t.Run("ThreadProjectLink", func(t *testing.T) { threadLink(t, st, user(t)) })
	t.Run("TaskFields", func(t *testing.T) { taskFields(t, st, user(t), user(t)) })
	t.Run("ProjectLockQueue", func(t *testing.T) { lockQueue(t, st, user(t)) })
	t.Run("ProjectLockRace", func(t *testing.T) { lockRace(t, st, user(t)) })
	t.Run("ProjectParallel", func(t *testing.T) { projectParallel(t, st, user(t)) })
	t.Run("ProjectParallelRace", func(t *testing.T) { projectParallelRace(t, st, user(t)) })
	t.Run("LLMUsage", func(t *testing.T) { llmUsage(t, st, user(t), user(t)) })
	t.Run("MemorySearch", func(t *testing.T) { memory(t, st, user(t), user(t)) })
	t.Run("ReviewFixes", func(t *testing.T) { reviewFixes(t, st, user(t)) })
}

func mustProject(t *testing.T, st contracts.Store, uid, name, slug, node string) contracts.Project {
	t.Helper()
	p, err := st.CreateProject(context.Background(), contracts.Project{UserID: uid, Name: name, Slug: slug, NodeID: node})
	if err != nil {
		t.Fatalf("CreateProject(%s): %v", slug, err)
	}
	return p
}

func mustTask(t *testing.T, st contracts.Store, task contracts.Task) contracts.Task {
	t.Helper()
	out, err := st.CreateTask(context.Background(), task)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	return out
}

func setStatus(t *testing.T, st contracts.Store, uid, id, status string) {
	t.Helper()
	now := time.Now().UTC()
	p := contracts.TaskPatch{Status: &status}
	if contracts.TaskTerminal(status) {
		p.FinishedAt = &now
	}
	if _, err := st.UpdateTask(context.Background(), uid, id, p); err != nil {
		t.Fatalf("UpdateTask(%s -> %s): %v", id, status, err)
	}
}

func projectsCRUD(t *testing.T, st contracts.Store, a, b string) {
	ctx := context.Background()
	p := mustProject(t, st, a, "Website", "website", "")
	if p.ID == "" || p.Status != contracts.ProjectActive || p.NodeID != "" {
		t.Fatalf("project = %+v", p)
	}
	if _, err := st.CreateProject(ctx, contracts.Project{UserID: a, Name: "Other", Slug: "website"}); !errors.Is(err, contracts.ErrConflict) {
		t.Fatalf("duplicate slug: %v, want ErrConflict", err)
	}
	// Another user may reuse the slug but never see A's project.
	pb := mustProject(t, st, b, "Website", "website", "")
	if _, err := st.GetProject(ctx, b, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B read A's project: %v", err)
	}
	if _, err := st.GetProjectBySlug(ctx, a, "nope"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("unknown slug: %v", err)
	}
	if got, err := st.GetProjectBySlug(ctx, b, "website"); err != nil || got.ID != pb.ID {
		t.Fatalf("B slug lookup = %+v %v", got, err)
	}
	newName, arch := "Website v2", contracts.ProjectArchived
	if _, err := st.UpdateProject(ctx, b, p.ID, contracts.ProjectPatch{Name: &newName}); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B updated A's project: %v", err)
	}
	up, err := st.UpdateProject(ctx, a, p.ID, contracts.ProjectPatch{Name: &newName, Status: &arch})
	if err != nil || up.Name != newName || up.Status != arch || up.Slug != "website" {
		t.Fatalf("update = %+v %v", up, err)
	}
	second := mustProject(t, st, a, "Blog", "blog", "")
	list, err := st.ListProjects(ctx, a)
	if err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Fatalf("list (newest first) = %+v %v", list, err)
	}
	if lb, _ := st.ListProjects(ctx, b); len(lb) != 1 {
		t.Fatalf("B sees %d projects", len(lb))
	}

	// Pinning: first writer wins; the loser reads the winner.
	pin1, err := st.PinProjectNode(ctx, a, second.ID, "node-1")
	if err != nil || pin1.NodeID != "node-1" {
		t.Fatalf("pin = %+v %v", pin1, err)
	}
	pin2, err := st.PinProjectNode(ctx, a, second.ID, "node-2")
	if err != nil || pin2.NodeID != "node-1" {
		t.Fatalf("second pin must not move the project: %+v %v", pin2, err)
	}
	// Explicit move (and unpin) while idle is allowed.
	to := "node-2"
	if mv, err := st.UpdateProject(ctx, a, second.ID, contracts.ProjectPatch{NodeID: &to}); err != nil || mv.NodeID != "node-2" {
		t.Fatalf("move = %+v %v", mv, err)
	}
	none := ""
	if mv, err := st.UpdateProject(ctx, a, second.ID, contracts.ProjectPatch{NodeID: &none}); err != nil || mv.NodeID != "" {
		t.Fatalf("unpin = %+v %v", mv, err)
	}

	if err := st.DeleteProject(ctx, b, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B deleted A's project: %v", err)
	}
	if err := st.DeleteProject(ctx, a, p.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := st.GetProject(ctx, a, p.ID); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("deleted project still readable: %v", err)
	}
	// The slug is free again after delete.
	mustProject(t, st, a, "Website", "website", "")
}

func threadLink(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()
	p := mustProject(t, st, uid, "P", "p", "")
	th, err := st.CreateThread(ctx, uid, contracts.Thread{Title: "in project", ProjectID: p.ID})
	if err != nil || th.ProjectID != p.ID {
		t.Fatalf("create = %+v %v", th, err)
	}
	quick, err := st.CreateThread(ctx, uid, contracts.Thread{Title: "quick"})
	if err != nil || quick.ProjectID != "" {
		t.Fatalf("quick = %+v %v", quick, err)
	}
	got, err := st.GetThread(ctx, uid, th.ID)
	if err != nil || got.ProjectID != p.ID {
		t.Fatalf("get = %+v %v", got, err)
	}
	byID := map[string]string{}
	list, _ := st.ListThreads(ctx, uid)
	for _, x := range list {
		byID[x.ID] = x.ProjectID
	}
	if byID[th.ID] != p.ID || byID[quick.ID] != "" || len(byID) != 2 {
		t.Fatalf("list = %v", byID)
	}
	tk := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: th.ID, NodeID: "n", ProjectID: p.ID})
	if err := st.DeleteProject(ctx, uid, p.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetThread(ctx, uid, th.ID)
	if got.ID == "" || got.ProjectID != "" {
		t.Fatalf("thread must keep history but lose the project: %+v", got)
	}
	if ft, _ := st.GetTask(ctx, uid, tk.ID); ft.ProjectID != "" {
		t.Fatalf("task kept project_id %q", ft.ProjectID)
	}
}

func taskFields(t *testing.T, st contracts.Store, a, b string) {
	ctx := context.Background()
	parent := mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n1", Title: "parent", Status: contracts.TaskRunning, Mode: "fast", Model: "m",
		ProjectID: "proj", ModelSecretID: "sec-1"})
	got, err := st.GetTask(ctx, a, parent.ID)
	if err != nil || got.ProjectID != "proj" || got.ModelSecretID != "sec-1" || got.ParentTaskID != "" || got.Summary != "" {
		t.Fatalf("parent = %+v %v", got, err)
	}
	c1 := mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n2", Title: "c1", Status: contracts.TaskQueued, ParentTaskID: parent.ID, Prompt: "do the thing"})
	c2 := mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n2", Title: "c2", Status: contracts.TaskRunning, ParentTaskID: parent.ID, Prompt: "other"})
	mustTask(t, st, contracts.Task{UserID: b, ThreadID: "x", NodeID: "n9", ParentTaskID: parent.ID}) // same parent id, other user
	kids, err := st.ListChildTasks(ctx, a, parent.ID)
	if err != nil || len(kids) != 2 || kids[0].ID != c1.ID || kids[1].ID != c2.ID || kids[0].Prompt != "do the thing" || kids[0].ParentTaskID != parent.ID {
		t.Fatalf("children = %+v %v", kids, err)
	}
	if k, _ := st.ListChildTasks(ctx, b, parent.ID); len(k) != 1 {
		t.Fatalf("B's children = %d, want only B's own", len(k))
	}
	if k, _ := st.ListChildTasks(ctx, a, ""); len(k) != 0 {
		t.Fatalf("empty parent id listed %d tasks", len(k))
	}

	// Load per node: running + waiting + dispatched quick-chat (queued, no project).
	mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n1", Status: contracts.TaskWaiting})
	mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n1", Status: contracts.TaskQueued})                    // quick chat: counts
	mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n1", Status: contracts.TaskQueued, ProjectID: "proj"}) // waiting for the lock: does not
	mustTask(t, st, contracts.Task{UserID: a, ThreadID: "th", NodeID: "n1", Status: contracts.TaskDone})
	load, err := st.RunningTasksByNode(ctx, a)
	if err != nil || load["n1"] != 3 || load["n2"] != 2 {
		t.Fatalf("load = %v %v (want n1=3 n2=2: parent+waiting+quick, c1+c2)", load, err)
	}

	// Summaries are stored even after the task finished, and only for its owner.
	setStatus(t, st, a, c2.ID, contracts.TaskDone)
	s, err := st.SetTaskSummary(ctx, a, c2.ID, "built the thing")
	if err != nil || s.Summary != "built the thing" || s.Status != contracts.TaskDone {
		t.Fatalf("summary = %+v %v", s, err)
	}
	if g, _ := st.GetTask(ctx, a, c2.ID); g.Summary != "built the thing" {
		t.Fatalf("summary not persisted: %+v", g)
	}
	if _, err := st.SetTaskSummary(ctx, b, c2.ID, "hijack"); !errors.Is(err, contracts.ErrNotFound) {
		t.Fatalf("B set A's summary: %v", err)
	}
	if g, _ := st.GetTask(ctx, a, c2.ID); g.Summary != "built the thing" {
		t.Fatal("B overwrote A's summary")
	}
}

func lockQueue(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()
	p := mustProject(t, st, uid, "Lock", "lock", "n1")
	other := mustProject(t, st, uid, "Other", "other", "n1")

	if _, ok, err := st.ClaimNextProjectTask(ctx, uid, p.ID); ok || err != nil {
		t.Fatalf("claim on empty queue: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := st.ClaimNextProjectTask(ctx, uid, ""); ok {
		t.Fatal("quick chats (no project) are never claimed")
	}
	t1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "a", NodeID: "n1", ProjectID: p.ID})
	t2 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "a", NodeID: "n1", ProjectID: p.ID})
	t3 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "a", NodeID: "n1", ProjectID: p.ID})
	o1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "b", NodeID: "n1", ProjectID: other.ID})

	got, ok, err := st.ClaimNextProjectTask(ctx, uid, p.ID)
	if err != nil || !ok || got.ID != t1.ID || got.Status != contracts.TaskRunning {
		t.Fatalf("first claim = %+v ok=%v err=%v (want the oldest, running)", got, ok, err)
	}
	if _, ok, _ := st.ClaimNextProjectTask(ctx, uid, p.ID); ok {
		t.Fatal("second task claimed while the project is locked")
	}
	if act, ok, err := st.ActiveProjectTask(ctx, uid, p.ID); err != nil || !ok || act.ID != t1.ID {
		t.Fatalf("active = %+v ok=%v err=%v", act, ok, err)
	}
	// Projects lock independently.
	if g, ok, _ := st.ClaimNextProjectTask(ctx, uid, other.ID); !ok || g.ID != o1.ID {
		t.Fatalf("other project blocked by this one: %+v ok=%v", g, ok)
	}
	// Another user's id never claims.
	if _, ok, _ := st.ClaimNextProjectTask(ctx, "someone-else", p.ID); ok {
		t.Fatal("claimed across users")
	}
	if q, _ := st.ListProjectTasks(ctx, uid, p.ID, contracts.TaskQueued); len(q) != 2 || q[0].ID != t2.ID || q[1].ID != t3.ID {
		t.Fatalf("queued = %+v", q)
	}
	if all, _ := st.ListProjectTasks(ctx, uid, p.ID, ""); len(all) != 3 {
		t.Fatalf("all = %d", len(all))
	}

	// A running task pins the project to its server.
	to := "n2"
	if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{NodeID: &to}); !errors.Is(err, contracts.ErrProjectBusy) {
		t.Fatalf("move while running: %v, want ErrProjectBusy", err)
	}
	name := "renamed"
	if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{Name: &name}); err != nil {
		t.Fatalf("rename while running must be fine: %v", err)
	}
	// waiting still holds the lock
	setStatus(t, st, uid, t1.ID, contracts.TaskWaiting)
	if _, ok, _ := st.ClaimNextProjectTask(ctx, uid, p.ID); ok {
		t.Fatal("a waiting task must keep the lock")
	}
	// Completion, failure and stop each release it, FIFO.
	for i, end := range []string{contracts.TaskDone, contracts.TaskFailed, contracts.TaskStopped} {
		active, ok, _ := st.ActiveProjectTask(ctx, uid, p.ID)
		if !ok {
			t.Fatalf("step %d: no active task", i)
		}
		setStatus(t, st, uid, active.ID, end)
		if _, still, _ := st.ActiveProjectTask(ctx, uid, p.ID); still {
			t.Fatalf("step %d: lock held after %s", i, end)
		}
		next, ok, err := st.ClaimNextProjectTask(ctx, uid, p.ID)
		if i < 2 {
			want := []string{t2.ID, t3.ID}[i]
			if err != nil || !ok || next.ID != want {
				t.Fatalf("step %d: next = %+v ok=%v err=%v, want %s", i, next, ok, err, want)
			}
		} else if ok {
			t.Fatalf("queue should be empty, claimed %+v", next)
		}
	}
	if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{NodeID: &to}); err != nil {
		t.Fatalf("move after the project went idle: %v", err)
	}
}

func lockRace(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()
	p := mustProject(t, st, uid, "Race", "race", "n1")
	const n = 8
	for i := 0; i < n; i++ {
		mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "r", NodeID: "n1", ProjectID: p.ID})
	}
	var wg sync.WaitGroup
	claimed := make(chan string, 4*n)
	for i := 0; i < 4*n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if tk, ok, err := st.ClaimNextProjectTask(ctx, uid, p.ID); err == nil && ok {
				claimed <- tk.ID
			}
		}()
	}
	wg.Wait()
	close(claimed)
	var ids []string
	for id := range claimed {
		ids = append(ids, id)
	}
	if len(ids) != 1 {
		t.Fatalf("%d tasks claimed concurrently, want exactly 1: %v", len(ids), ids)
	}
	if run, _ := st.ListProjectTasks(ctx, uid, p.ID, contracts.TaskRunning); len(run) != 1 {
		t.Fatalf("%d running tasks", len(run))
	}
}

func memory(t *testing.T, st contracts.Store, a, b string) {
	ctx := context.Background()
	for id, body := range map[string]string{
		"msg:1": "user: please configure the nginx reverse proxy for the staging cluster",
		"msg:2": "assistant: bananas are yellow and grow in bunches",
		"sum:3": "task summary (deploy): rolled out the kubernetes manifests to staging",
	} {
		if err := st.UpsertChunk(ctx, a, id, "thread-1", body, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertChunk(ctx, b, "msg:1", "thread-b", "user: B's private nginx secret plan", nil); err != nil {
		t.Fatal(err)
	}
	// A long natural-language query still finds ANY matching chunk (OR semantics),
	// with no vectors at all.
	hits, err := st.HybridSearch(ctx, a, "please update nginx configuration, then verify staging rollout?", nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, h := range hits {
		found[h.ID] = true
	}
	if !found["msg:1"] || !found["sum:3"] || found["msg:2"] {
		t.Fatalf("hits = %v", found)
	}
	for _, h := range hits {
		if h.Body == "user: B's private nginx secret plan" {
			t.Fatal("memory leaked across users")
		}
	}
	// Idempotent upsert.
	if err := st.UpsertChunk(ctx, a, "msg:2", "thread-1", "assistant: now about nginx", nil); err != nil {
		t.Fatal(err)
	}
	hits, _ = st.HybridSearch(ctx, a, "nginx", nil, 10)
	if len(hits) != 2 {
		t.Fatalf("after upsert: %d hits for nginx, want 2", len(hits))
	}
	// Punctuation / operators never break a query.
	if _, err := st.HybridSearch(ctx, a, `"(nginx OR -staging & !`, nil, 5); err != nil {
		t.Fatalf("operator soup: %v", err)
	}
	if none, err := st.HybridSearch(ctx, a, "   ", nil, 5); err != nil || len(none) != 0 {
		t.Fatalf("blank query = %v %v", none, err)
	}
}

// projectParallel: tasks in different threads of one project run together up
// to max_parallel; the same thread stays one-at-a-time (contract 6.2).
func projectParallel(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()
	p := mustProject(t, st, uid, "Par", "par", "n1")
	if p.MaxParallel != contracts.ProjectMaxParallelDefault {
		t.Fatalf("new project max_parallel = %d, want %d", p.MaxParallel, contracts.ProjectMaxParallelDefault)
	}
	if g, _ := st.GetProject(ctx, uid, p.ID); g.MaxParallel != contracts.ProjectMaxParallelDefault {
		t.Fatalf("stored max_parallel = %d", g.MaxParallel)
	}
	two := 2
	up, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{MaxParallel: &two})
	if err != nil || up.MaxParallel != 2 {
		t.Fatalf("patch max_parallel = %+v %v", up, err)
	}
	for _, c := range []struct{ in, want int }{{0, contracts.ProjectMaxParallelDefault}, {-5, 1}, {99, 32}, {32, 32}} {
		v := c.in
		if got, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{MaxParallel: &v}); err != nil || got.MaxParallel != c.want {
			t.Fatalf("patch %d = %d %v, want %d", c.in, got.MaxParallel, err, c.want)
		}
	}
	if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{MaxParallel: &two}); err != nil {
		t.Fatal(err)
	}

	a1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "ta", NodeID: "n1", ProjectID: p.ID})
	a2 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "ta", NodeID: "n1", ProjectID: p.ID})
	b1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "tb", NodeID: "n1", ProjectID: p.ID})
	c1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "tc", NodeID: "n1", ProjectID: p.ID})

	claim := func(want string) {
		t.Helper()
		g, ok, err := st.ClaimNextProjectTask(ctx, uid, p.ID)
		if want == "" {
			if ok || err != nil {
				t.Fatalf("claimed %+v (err %v), want nothing", g, err)
			}
			return
		}
		if err != nil || !ok || g.ID != want || g.Status != contracts.TaskRunning {
			t.Fatalf("claim = %+v ok=%v err=%v, want %s", g, ok, err, want)
		}
	}
	claim(a1.ID) // thread ta
	claim(b1.ID) // a2 is skipped: same thread as the running a1
	claim("")    // max_parallel 2 reached (c1 waits)
	setStatus(t, st, uid, b1.ID, contracts.TaskDone)
	claim(c1.ID) // a free slot; a2 still blocked by its thread
	claim("")
	setStatus(t, st, uid, a1.ID, contracts.TaskWaiting) // waiting keeps its thread and slot
	claim("")
	setStatus(t, st, uid, a1.ID, contracts.TaskDone)
	claim(a2.ID) // thread free again, FIFO
	claim("")

	// Another user's project id never claims, whatever its parallelism.
	other := mustProject(t, st, uid, "Par2", "par2", "n1")
	mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "x", NodeID: "n1", ProjectID: other.ID})
	if _, ok, _ := st.ClaimNextProjectTask(ctx, "someone-else", other.ID); ok {
		t.Fatal("claimed across users")
	}
}

// projectParallelRace: concurrent claims never exceed max_parallel nor run two
// tasks of one thread.
func projectParallelRace(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()
	p := mustProject(t, st, uid, "PRace", "prace", "n1")
	three := 3
	if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{MaxParallel: &three}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		mustTask(t, st, contracts.Task{UserID: uid, ThreadID: fmt.Sprintf("t%d", i%5), NodeID: "n1", ProjectID: p.ID})
	}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _ = st.ClaimNextProjectTask(ctx, uid, p.ID)
		}()
	}
	wg.Wait()
	run, _ := st.ListProjectTasks(ctx, uid, p.ID, contracts.TaskRunning)
	if len(run) != 3 {
		t.Fatalf("%d running tasks, want 3", len(run))
	}
	seen := map[string]bool{}
	for _, r := range run {
		if seen[r.ThreadID] {
			t.Fatalf("two running tasks in thread %s", r.ThreadID)
		}
		seen[r.ThreadID] = true
	}
}

// llmUsage: the persisted LLM proxy counter adds up per user and day.
func llmUsage(t *testing.T, st contracts.Store, a, b string) {
	ctx := context.Background()
	us, ok := st.(contracts.LLMUsageStore)
	if !ok {
		t.Fatal("store does not implement contracts.LLMUsageStore")
	}
	for i, want := range []int64{1, 2, 3} {
		if n, err := us.IncrLLMUsage(ctx, a, "2026-11-21", 1); err != nil || n != want {
			t.Fatalf("incr %d = %d %v, want %d", i, n, err, want)
		}
	}
	if n, err := us.IncrLLMUsage(ctx, a, "2026-11-21", 10); err != nil || n != 13 {
		t.Fatalf("incr by 10 = %d %v", n, err)
	}
	if n, _ := us.IncrLLMUsage(ctx, a, "2026-11-22", 1); n != 1 {
		t.Fatalf("new day = %d, want 1", n)
	}
	if n, _ := us.IncrLLMUsage(ctx, b, "2026-11-21", 1); n != 1 {
		t.Fatalf("other user = %d, want 1", n)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = us.IncrLLMUsage(ctx, b, "2026-11-23", 1) }()
	}
	wg.Wait()
	if n, _ := us.IncrLLMUsage(ctx, b, "2026-11-23", 0); n != 20 {
		t.Fatalf("concurrent incr total = %d, want 20", n)
	}
}
