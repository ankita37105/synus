package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/synus/hub/internal/contracts"
)

// reviewFixes pins the store-level behaviour behind the project/queue review
// fixes: compare-and-set task updates, uncapped active-children listing, moves
// refused while tasks are queued, atomic project delete and chunk deletion.
func reviewFixes(t *testing.T, st contracts.Store, uid string) {
	ctx := context.Background()

	t.Run("IfStatusGuard", func(t *testing.T) {
		tk := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "g", NodeID: "n1"})
		setStatus(t, st, uid, tk.ID, contracts.TaskRunning)
		stopped, queued := contracts.TaskStopped, contracts.TaskQueued
		_, err := st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &stopped, IfStatus: &queued})
		if !errors.Is(err, contracts.ErrInvalidTransition) {
			t.Fatalf("stop-if-queued on a running task = %v, want ErrInvalidTransition", err)
		}
		if cur, _ := st.GetTask(ctx, uid, tk.ID); cur.Status != contracts.TaskRunning {
			t.Fatalf("task changed to %s despite the guard", cur.Status)
		}
		running := contracts.TaskRunning
		if _, err := st.UpdateTask(ctx, uid, tk.ID, contracts.TaskPatch{Status: &stopped, IfStatus: &running}); err != nil {
			t.Fatalf("matching guard rejected: %v", err)
		}
	})

	t.Run("ActiveChildrenUncapped", func(t *testing.T) {
		parent := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "c", NodeID: "n1"})
		for i := 0; i < 501; i++ {
			_ = mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "c", NodeID: "n1", ParentTaskID: parent.ID, Status: contracts.TaskDone})
		}
		newest := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "c", NodeID: "n1", ParentTaskID: parent.ID})
		act, err := st.ListActiveChildTasks(ctx, uid, parent.ID)
		if err != nil || len(act) != 1 || act[0].ID != newest.ID {
			t.Fatalf("active children = %+v %v, want only the newest (past the 500 cap)", act, err)
		}
		if k, _ := st.ListChildTasks(ctx, uid, parent.ID); len(k) != 500 {
			t.Fatalf("ListChildTasks cap changed: %d", len(k))
		}
		if a, _ := st.ListActiveChildTasks(ctx, "someone-else", parent.ID); len(a) != 0 {
			t.Fatal("active children leaked across users")
		}
	})

	t.Run("MoveRefusedWhileQueued", func(t *testing.T) {
		p := mustProject(t, st, uid, "Mv", "mv-review", "n1")
		q := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "m", NodeID: "n1", ProjectID: p.ID})
		n2 := "n2"
		if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{NodeID: &n2}); !errors.Is(err, contracts.ErrProjectBusy) {
			t.Fatalf("move with a queued task = %v, want ErrProjectBusy", err)
		}
		same := "n1"
		name := "renamed"
		if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{NodeID: &same, Name: &name}); err != nil {
			t.Fatalf("rename without a move must work: %v", err)
		}
		setStatus(t, st, uid, q.ID, contracts.TaskStopped)
		if _, err := st.UpdateProject(ctx, uid, p.ID, contracts.ProjectPatch{NodeID: &n2}); err != nil {
			t.Fatalf("move of an idle project: %v", err)
		}
	})

	t.Run("DeleteProjectStopsQueued", func(t *testing.T) {
		p := mustProject(t, st, uid, "Del", "del-review", "n1")
		run := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "d", NodeID: "n1", ProjectID: p.ID})
		q1 := mustTask(t, st, contracts.Task{UserID: uid, ThreadID: "d", NodeID: "n1", ProjectID: p.ID})
		if g, ok, _ := st.ClaimNextProjectTask(ctx, uid, p.ID); !ok || g.ID != run.ID {
			t.Fatalf("claim = %+v ok=%v", g, ok)
		}
		if err := st.DeleteProject(ctx, uid, p.ID); err != nil {
			t.Fatal(err)
		}
		got, _ := st.GetTask(ctx, uid, q1.ID)
		if got.Status != contracts.TaskStopped || got.ProjectID != "" || got.FinishedAt.IsZero() {
			t.Fatalf("queued task after project delete = %+v, want stopped and detached", got)
		}
		if r, _ := st.GetTask(ctx, uid, run.ID); r.Status != contracts.TaskRunning || r.ProjectID != "" {
			t.Fatalf("running task = %+v, want still running, detached", r)
		}
		if err := st.DeleteProject(ctx, uid, p.ID); !errors.Is(err, contracts.ErrNotFound) {
			t.Fatalf("second delete = %v, want ErrNotFound", err)
		}
	})

	t.Run("DeleteChunk", func(t *testing.T) {
		if err := st.UpsertChunk(ctx, uid, "msg:del1", "thread-del", "user: zanzibar harbour plan", nil); err != nil {
			t.Fatal(err)
		}
		if h, _ := st.HybridSearch(ctx, uid, "zanzibar", nil, 5); len(h) != 1 {
			t.Fatalf("hits before delete = %+v", h)
		}
		if err := st.DeleteChunk(ctx, uid, "msg:del1"); err != nil {
			t.Fatal(err)
		}
		if h, _ := st.HybridSearch(ctx, uid, "zanzibar", nil, 5); len(h) != 0 {
			t.Fatalf("hits after delete = %+v", h)
		}
		if err := st.DeleteChunk(ctx, uid, "msg:del1"); err != nil {
			t.Fatalf("deleting an absent chunk must not fail: %v", err)
		}
	})
}
